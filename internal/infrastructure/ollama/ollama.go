package ollama

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
	"time"

	"github.com/univers42/jobRadar42/internal/application/enrichment"
)

const (
	defaultTimeout          = 10 * time.Second
	defaultMaxResponseBytes = 1 << 20
	defaultMaxPromptBytes   = 8 << 10
	idleConnTimeout         = 90 * time.Second
	generatePath            = "/api/generate"
)

var errBlockedAddress = errors.New("ollama: address blocked")

type Config struct {
	BaseURL          string
	Model            string
	Timeout          time.Duration
	MaxResponseBytes int64
	MaxPromptBytes   int64
	AllowRemote      bool
	HTTPClient       *http.Client
}

type Client struct {
	cfg        Config
	httpClient *http.Client
}

var _ enrichment.Analyzer = (*Client)(nil)

func New(cfg Config) (*Client, error) {
	if cfg.Model == "" || strings.ContainsAny(cfg.Model, " \t\r\n") {
		return nil, errors.New("ollama: invalid model name")
	}
	if cfg.Timeout < 0 || cfg.MaxResponseBytes < 0 || cfg.MaxPromptBytes < 0 {
		return nil, errors.New("ollama: negative limit")
	}
	base, err := parseBase(cfg.BaseURL, cfg.AllowRemote)
	if err != nil {
		return nil, err
	}
	cfg.BaseURL = strings.TrimRight(base.String(), "/")
	if cfg.Timeout == 0 {
		cfg.Timeout = defaultTimeout
	}
	if cfg.MaxResponseBytes == 0 {
		cfg.MaxResponseBytes = defaultMaxResponseBytes
	}
	if cfg.MaxPromptBytes == 0 {
		cfg.MaxPromptBytes = defaultMaxPromptBytes
	}
	client := &Client{cfg: cfg}
	client.httpClient = &http.Client{Transport: &http.Transport{
		DialContext:           (&net.Dialer{Timeout: cfg.Timeout, Control: client.guardAddress}).DialContext,
		ForceAttemptHTTP2:     true,
		TLSHandshakeTimeout:   cfg.Timeout,
		ResponseHeaderTimeout: cfg.Timeout,
		IdleConnTimeout:       idleConnTimeout,
	}}
	if cfg.HTTPClient != nil {
		override := *cfg.HTTPClient
		client.httpClient = &override
	}
	client.httpClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return client, nil
}

func (c *Client) Analyze(ctx context.Context, req enrichment.Request) (enrichment.Result, error) {
	prompt := buildPrompt(req)
	if int64(len(prompt)) > c.cfg.MaxPromptBytes {
		return enrichment.Result{}, Error{Kind: TooLarge, Err: fmt.Errorf("prompt of %d bytes exceeds the %d byte cap", len(prompt), c.cfg.MaxPromptBytes)}
	}
	payload, err := json.Marshal(map[string]any{
		"model":   c.cfg.Model,
		"prompt":  prompt,
		"stream":  false,
		"format":  schema(),
		"options": map[string]any{"temperature": 0},
	})
	if err != nil {
		return enrichment.Result{}, Error{Kind: InvalidAnswer, Err: fmt.Errorf("encode request: %w", err)}
	}
	call, cancel := context.WithTimeout(ctx, c.cfg.Timeout)
	defer cancel()
	request, err := http.NewRequestWithContext(call, http.MethodPost, c.cfg.BaseURL+generatePath, bytes.NewReader(payload))
	if err != nil {
		return enrichment.Result{}, Error{Kind: Unavailable, Err: fmt.Errorf("build request: %w", err)}
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := c.httpClient.Do(request)
	if err != nil {
		return enrichment.Result{}, Error{Kind: Unavailable, Err: fmt.Errorf("generate: %w", err)}
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return enrichment.Result{}, Error{Kind: Unavailable, Status: response.StatusCode, Err: fmt.Errorf("unexpected status %d", response.StatusCode)}
	}
	limit := c.cfg.MaxResponseBytes
	if limit < math.MaxInt64 {
		limit++
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, limit))
	if err != nil {
		return enrichment.Result{}, Error{Kind: Unavailable, Status: response.StatusCode, Err: fmt.Errorf("read response: %w", err)}
	}
	if int64(len(raw)) > c.cfg.MaxResponseBytes {
		return enrichment.Result{}, Error{Kind: TooLarge, Status: response.StatusCode, Err: fmt.Errorf("response exceeds the %d byte cap", c.cfg.MaxResponseBytes)}
	}
	var envelope struct {
		Response string `json:"response"`
		Done     *bool  `json:"done"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return enrichment.Result{}, Error{Kind: InvalidAnswer, Status: response.StatusCode, Err: fmt.Errorf("decode envelope: %w", err)}
	}
	if envelope.Done != nil && !*envelope.Done {
		return enrichment.Result{}, Error{Kind: InvalidAnswer, Status: response.StatusCode, Err: errors.New("generation is not complete")}
	}
	return parseAnswer(envelope.Response, req, c.cfg.Model)
}

func parseBase(raw string, allowRemote bool) (*url.URL, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, errors.New("ollama: base URL is required")
	}
	base, err := url.Parse(raw)
	if err != nil || !base.IsAbs() || base.Host == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" ||
		base.Path != "" && base.Path != "/" {
		return nil, fmt.Errorf("ollama: invalid base URL %q", raw)
	}
	if base.Scheme != "http" && base.Scheme != "https" {
		return nil, fmt.Errorf("ollama: base URL scheme %q is not http or https", base.Scheme)
	}
	if !allowRemote && !localHost(base.Hostname()) {
		return nil, fmt.Errorf("ollama: base URL %q is not loopback or private", raw)
	}
	return base, nil
}

func localHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && (ip.IsLoopback() || ip.IsPrivate())
}

func (c *Client) guardAddress(_, address string, _ syscall.RawConn) error {
	if c.cfg.AllowRemote {
		return nil
	}
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		host = address
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() && !ip.IsPrivate() {
		return fmt.Errorf("%w: %s", errBlockedAddress, address)
	}
	return nil
}
