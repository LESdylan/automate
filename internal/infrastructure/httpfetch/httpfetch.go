package httpfetch

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	defaultRequestTimeout = 10 * time.Second
	defaultMaxBodyBytes   = 8 << 20
	defaultMaxRedirects   = 3
	defaultMaxRetries     = 2
	defaultPerHostRate    = 2.0
	defaultPerHostBurst   = 4
	defaultMaxConcurrency = 8
	retryBaseDelay        = 500 * time.Millisecond
	idleConnTimeout       = 90 * time.Second
)

type Config struct {
	AllowedHosts         []string
	AllowPrivateNetworks bool
	RequestTimeout       time.Duration
	MaxBodyBytes         int64
	MaxRedirects         int
	MaxRetries           int
	PerHostRate          float64
	PerHostBurst         int
	MaxConcurrency       int
	UserAgent            string
}

func (c Config) validate() error {
	if c.RequestTimeout < 0 || c.MaxBodyBytes < 0 || c.MaxRedirects < 0 ||
		c.MaxRetries < 0 || c.PerHostBurst < 0 || c.MaxConcurrency < 0 {
		return errors.New("negative limit")
	}
	if c.PerHostRate < 0 || math.IsNaN(c.PerHostRate) || math.IsInf(c.PerHostRate, 0) {
		return errors.New("invalid per-host rate")
	}
	for _, host := range c.AllowedHosts {
		if strings.TrimSpace(host) == "" {
			return errors.New("empty allowed host")
		}
	}
	return nil
}

func (c Config) withDefaults() Config {
	if c.RequestTimeout == 0 {
		c.RequestTimeout = defaultRequestTimeout
	}
	if c.MaxBodyBytes == 0 {
		c.MaxBodyBytes = defaultMaxBodyBytes
	}
	if c.MaxRedirects == 0 {
		c.MaxRedirects = defaultMaxRedirects
	}
	if c.MaxRetries == 0 {
		c.MaxRetries = defaultMaxRetries
	}
	if c.PerHostRate == 0 {
		c.PerHostRate = defaultPerHostRate
	}
	if c.PerHostBurst == 0 {
		c.PerHostBurst = defaultPerHostBurst
	}
	if c.MaxConcurrency == 0 {
		c.MaxConcurrency = defaultMaxConcurrency
	}
	return c
}

type Request struct {
	URL          string
	ETag         string
	LastModified string
}

type Response struct {
	Status       int
	Body         []byte
	ETag         string
	LastModified string
	NotModified  bool
	Bytes        int64
	Attempts     int
	Sent         int64
}

type usage struct {
	attempts int
	bytes    int64
	sent     int64
}

func (u usage) report(resp Response) Response {
	resp.Attempts = u.attempts
	resp.Bytes = u.bytes
	resp.Sent = u.sent
	return resp
}

type Client struct {
	cfg        Config
	clock      func() time.Time
	sleep      func(context.Context, time.Duration) error
	jitter     func(time.Duration) time.Duration
	transport  *http.Transport
	httpClient *http.Client
	allowed    map[string]struct{}
	sem        chan struct{}
	mu         sync.Mutex
	buckets    map[string]*tokenBucket
	cooldowns  map[string]time.Time
}

func New(cfg Config, clock func() time.Time, sleep func(context.Context, time.Duration) error, jitter func(time.Duration) time.Duration) (*Client, error) {
	if err := cfg.validate(); err != nil {
		return nil, fmt.Errorf("httpfetch config: %w", err)
	}
	cfg = cfg.withDefaults()
	if clock == nil {
		clock = time.Now
	}
	if sleep == nil {
		sleep = sleepContext
	}
	if jitter == nil {
		jitter = randomJitter
	}
	allowed := make(map[string]struct{}, len(cfg.AllowedHosts))
	for _, host := range cfg.AllowedHosts {
		allowed[hostKey(host)] = struct{}{}
	}
	dialer := &net.Dialer{Timeout: cfg.RequestTimeout}
	if !cfg.AllowPrivateNetworks {
		dialer.Control = guardControl
	}
	transport := &http.Transport{
		DialContext:         dialer.DialContext,
		ForceAttemptHTTP2:   true,
		MaxIdleConns:        cfg.MaxConcurrency,
		MaxIdleConnsPerHost: cfg.MaxConcurrency,
		IdleConnTimeout:     idleConnTimeout,
		TLSHandshakeTimeout: cfg.RequestTimeout,
	}
	c := &Client{
		cfg:       cfg,
		clock:     clock,
		sleep:     sleep,
		jitter:    jitter,
		transport: transport,
		allowed:   allowed,
		sem:       make(chan struct{}, cfg.MaxConcurrency),
		buckets:   make(map[string]*tokenBucket),
		cooldowns: make(map[string]time.Time),
	}
	c.httpClient = &http.Client{Transport: transport, CheckRedirect: c.checkRedirect}
	return c, nil
}

func (c *Client) Get(ctx context.Context, req Request) (Response, error) {
	target, err := c.parseTarget(req.URL)
	if err != nil {
		return Response{}, err
	}
	host := hostKey(target.Hostname())
	var spent usage
	for attempt := 1; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return spent.report(Response{}), Error{Kind: Canceled, Err: err}
		}
		if failure, cooling := c.cooldownError(host); cooling {
			return spent.report(Response{}), failure
		}
		resp, err := c.attempt(ctx, target, host, req, &spent)
		if err == nil {
			return spent.report(resp), nil
		}
		if retryErr := c.waitRetry(ctx, host, attempt, err); retryErr != nil {
			return spent.report(Response{}), retryErr
		}
	}
}

func (c *Client) waitRetry(ctx context.Context, host string, attempt int, err error) error {
	var failure Error
	if !errors.As(err, &failure) {
		return err
	}
	if failure.Kind != Transient || attempt > c.cfg.MaxRetries {
		return failure
	}
	if blocked, ok := c.cooldownError(host); ok {
		return blocked
	}
	if delay := c.jitter(backoffDelay(attempt - 1)); delay > 0 {
		if err := c.sleep(ctx, delay); err != nil {
			return Error{Kind: Canceled, Err: err}
		}
	}
	return nil
}

func (c *Client) attempt(ctx context.Context, target *url.URL, host string, req Request, spent *usage) (Response, error) {
	if err := c.acquire(ctx); err != nil {
		return Response{}, Error{Kind: Canceled, Err: err}
	}
	defer c.release()
	if err := c.waitToken(ctx, host); err != nil {
		return Response{}, Error{Kind: Canceled, Err: err}
	}

	attemptCtx, cancel := context.WithTimeout(ctx, c.cfg.RequestTimeout)
	defer cancel()
	httpReq := c.buildRequest(attemptCtx, target, req)

	spent.attempts++
	spent.sent += requestSize(httpReq)
	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		return Response{}, classifyTransport(ctx, err)
	}
	defer func() { _ = resp.Body.Close() }()

	return c.readResponse(ctx, host, req, resp, spent)
}

func (c *Client) buildRequest(ctx context.Context, target *url.URL, req Request) *http.Request {
	address := *target
	httpReq := (&http.Request{
		Method: http.MethodGet,
		URL:    &address,
		Header: make(http.Header),
	}).WithContext(ctx)
	if c.cfg.UserAgent != "" {
		httpReq.Header.Set("User-Agent", c.cfg.UserAgent)
	}
	if req.ETag != "" {
		httpReq.Header.Set("If-None-Match", req.ETag)
	}
	if req.LastModified != "" {
		httpReq.Header.Set("If-Modified-Since", req.LastModified)
	}
	return httpReq
}

func (c *Client) readResponse(ctx context.Context, host string, req Request, resp *http.Response, spent *usage) (Response, error) {
	if resp.StatusCode == http.StatusNotModified {
		return Response{
			Status:       resp.StatusCode,
			NotModified:  true,
			ETag:         firstSet(resp.Header.Get("ETag"), req.ETag),
			LastModified: firstSet(resp.Header.Get("Last-Modified"), req.LastModified),
		}, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		drained, _ := io.Copy(io.Discard, io.LimitReader(resp.Body, c.cfg.MaxBodyBytes))
		spent.bytes += drained
		return Response{}, c.statusError(host, resp.StatusCode, resp.Header)
	}
	if resp.ContentLength > c.cfg.MaxBodyBytes {
		return Response{}, Error{Kind: TooLarge, Status: resp.StatusCode}
	}
	body, err := readCapped(resp.Body, c.cfg.MaxBodyBytes)
	spent.bytes += int64(len(body))
	if err != nil {
		if ctx.Err() != nil {
			return Response{}, Error{Kind: Canceled, Status: resp.StatusCode, Err: err}
		}
		return Response{}, Error{Kind: Transient, Status: resp.StatusCode, Err: err}
	}
	if int64(len(body)) > c.cfg.MaxBodyBytes {
		return Response{}, Error{Kind: TooLarge, Status: resp.StatusCode}
	}
	return Response{
		Status:       resp.StatusCode,
		Body:         body,
		ETag:         resp.Header.Get("ETag"),
		LastModified: resp.Header.Get("Last-Modified"),
	}, nil
}

func requestSize(req *http.Request) int64 {
	size := int64(len(req.Method) + len(" ") + len(req.URL.RequestURI()) + len(" HTTP/1.1\r\n"))
	size += int64(len("Host: ") + len(req.URL.Host) + len("\r\n"))
	for name, values := range req.Header {
		for _, value := range values {
			size += int64(len(name) + len(": ") + len(value) + len("\r\n"))
		}
	}
	return size + int64(len("\r\n"))
}

func (c *Client) statusError(host string, status int, header http.Header) error {
	failure := Error{Kind: statusKind(status), Status: status}
	if status != http.StatusTooManyRequests && status != http.StatusServiceUnavailable {
		return failure
	}
	now := c.clock()
	if delay, ok := parseRetryAfter(header.Get("Retry-After"), now); ok && delay > 0 {
		failure.RetryAfter = delay
		c.setCooldown(host, now.Add(delay))
	}
	return failure
}

func firstSet(value, fallback string) string {
	if value != "" {
		return value
	}
	return fallback
}

func readCapped(r io.Reader, limit int64) ([]byte, error) {
	n := limit
	if n < math.MaxInt64 {
		n++
	}
	return io.ReadAll(io.LimitReader(r, n))
}

func backoffDelay(retries int) time.Duration {
	delay := retryBaseDelay
	for range retries {
		if delay >= math.MaxInt64/2 {
			return math.MaxInt64 / 2
		}
		delay *= 2
	}
	return delay
}

func sleepContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func randomJitter(limit time.Duration) time.Duration {
	if limit <= 0 {
		return 0
	}
	n, err := rand.Int(rand.Reader, big.NewInt(int64(limit)+1))
	if err != nil {
		return limit
	}
	return time.Duration(n.Int64())
}
