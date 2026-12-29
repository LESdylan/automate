package httpapi

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/univers42/jobRadar42/internal/application/automation"
)

type Service interface {
	Health(ctx context.Context) (automation.Health, error)
	Events(ctx context.Context, after string, limit int) (automation.EventPage, error)
	Acknowledge(ctx context.Context, key string, req automation.AckRequest) (automation.AckResult, error)
	Matches(ctx context.Context, userID, after string, limit int) (automation.MatchPage, error)
	Applications(ctx context.Context, q automation.ApplicationQuery) (automation.ApplicationPage, error)
	RecordApplicationStatus(ctx context.Context, key string, req automation.ApplicationStatusRequest) (automation.ApplicationStatusResult, error)
	IngestJobs(ctx context.Context, key string, req automation.IngestRequest) (automation.IngestResult, error)
	ProposeSourceCandidates(ctx context.Context, key string, req automation.SourceCandidatesRequest) (automation.SourceCandidatesResult, error)
	Status(ctx context.Context) (automation.StatusReport, error)
	SubmitEnrichment(ctx context.Context, key string, req automation.EnrichmentRequest) (automation.EnrichmentResult, error)
	RequestRun(ctx context.Context, key string, req automation.RunRequest) (automation.RunResult, error)
}

type Config struct {
	Token             string
	MaxBodyBytes      int64
	MaxQueryBytes     int
	MaxHeaderBytes    int
	MaxInFlight       int
	AuthRateLimit     int
	RetryAfterSeconds int
	ReadTimeout       time.Duration
	WriteTimeout      time.Duration
	IdleTimeout       time.Duration
	ReadHeaderTimeout time.Duration
}

func (c Config) withDefaults() Config {
	if c.MaxBodyBytes <= 0 {
		c.MaxBodyBytes = 256 * 1024
	}
	if c.MaxQueryBytes <= 0 {
		c.MaxQueryBytes = 8 * 1024
	}
	if c.MaxHeaderBytes <= 0 {
		c.MaxHeaderBytes = 8 * 1024
	}
	if c.MaxInFlight <= 0 {
		c.MaxInFlight = 8
	}
	if c.AuthRateLimit <= 0 {
		c.AuthRateLimit = 5
	}
	if c.RetryAfterSeconds <= 0 {
		c.RetryAfterSeconds = 30
	}
	if c.ReadTimeout <= 0 {
		c.ReadTimeout = 10 * time.Second
	}
	if c.WriteTimeout <= 0 {
		c.WriteTimeout = 15 * time.Second
	}
	if c.IdleTimeout <= 0 {
		c.IdleTimeout = 60 * time.Second
	}
	if c.ReadHeaderTimeout <= 0 {
		c.ReadHeaderTimeout = 10 * time.Second
	}
	return c
}

type API struct {
	svc     Service
	cfg     Config
	mux     *http.ServeMux
	slots   chan struct{}
	limiter *rateLimiter
}

func New(cfg Config, svc Service) (*API, error) {
	if cfg.Token == "" {
		return nil, errors.New("httpapi: a bearer token is required")
	}
	if svc == nil {
		return nil, errors.New("httpapi: a service is required")
	}
	cfg = cfg.withDefaults()
	a := &API{
		svc:     svc,
		cfg:     cfg,
		slots:   make(chan struct{}, cfg.MaxInFlight),
		limiter: newRateLimiter(cfg.AuthRateLimit, time.Minute, time.Now),
	}
	a.mux = a.buildMux()
	return a, nil
}

func (a *API) Apply(srv *http.Server) {
	srv.ReadTimeout = a.cfg.ReadTimeout
	srv.WriteTimeout = a.cfg.WriteTimeout
	srv.IdleTimeout = a.cfg.IdleTimeout
	srv.ReadHeaderTimeout = a.cfg.ReadHeaderTimeout
	srv.MaxHeaderBytes = 2 * a.cfg.MaxHeaderBytes
}

func (a *API) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case a.slots <- struct{}{}:
			defer func() { <-a.slots }()
		default:
			a.writeRateLimited(w)
			return
		}
		if headerBytes(r) > a.cfg.MaxHeaderBytes || len(r.URL.RawQuery) > a.cfg.MaxQueryBytes {
			writeError(w, http.StatusRequestEntityTooLarge, automation.CodePayloadTooLarge, "request exceeds the stated size limit", nil)
			return
		}
		address := remoteAddr(r)
		if a.limiter.blocked(address) {
			a.writeRateLimited(w)
			return
		}
		if !a.authorized(r) {
			a.limiter.fail(address)
			writeError(w, http.StatusUnauthorized, automation.CodeUnauthorized, "bearer token required", nil)
			return
		}
		a.mux.ServeHTTP(w, r)
	})
}

func (a *API) writeRateLimited(w http.ResponseWriter) {
	w.Header().Set("Retry-After", strconv.Itoa(a.cfg.RetryAfterSeconds))
	writeError(w, http.StatusTooManyRequests, automation.CodeRateLimited, "too many requests", nil)
}

func remoteAddr(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func headerBytes(r *http.Request) int {
	total := len(r.Method) + len(r.URL.RequestURI()) + len(r.Proto) + 8
	for name, values := range r.Header {
		for _, value := range values {
			total += len(name) + len(value) + 4
		}
	}
	return total
}
