package telegram

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	webhookHeader         = "X-Telegram-Bot-Api-Secret-Token"
	maxWebhookBodyBytes   = 1 << 20
	maxWebhookHeaderBytes = 16 << 10
	maxWebhookInFlight    = 8
	webhookReadTimeout    = 10 * time.Second
	webhookWriteTimeout   = 15 * time.Second
	webhookIdleTimeout    = time.Minute
	failuresPerWindow     = 5
	failureWindow         = time.Minute
	maxTrackedAddresses   = 1024
)

type WebhookConfig struct {
	Path           string
	Secret         string
	AllowedUserIDs []int64
	Log            *slog.Logger
}

type Webhook struct {
	cfg     WebhookConfig
	inbox   *Inbox
	slots   chan struct{}
	limiter *failureLimiter
}

func NewWebhook(cfg WebhookConfig, inbox *Inbox) (*Webhook, error) {
	if cfg.Secret == "" {
		return nil, errors.New("telegram webhook: empty secret")
	}
	if !strings.HasPrefix(cfg.Path, "/") {
		return nil, errors.New("telegram webhook: path must start with a slash")
	}
	cfg.AllowedUserIDs = slices.Clone(cfg.AllowedUserIDs)
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.DiscardHandler)
	}
	return &Webhook{cfg: cfg, inbox: inbox, slots: make(chan struct{}, maxWebhookInFlight), limiter: newFailureLimiter(time.Now)}, nil
}

func (h *Webhook) Apply(srv *http.Server) {
	srv.ReadTimeout = webhookReadTimeout
	srv.ReadHeaderTimeout = webhookReadTimeout
	srv.WriteTimeout = webhookWriteTimeout
	srv.IdleTimeout = webhookIdleTimeout
	srv.MaxHeaderBytes = maxWebhookHeaderBytes
	srv.ErrorLog = slog.NewLogLogger(slog.DiscardHandler, slog.LevelError)
}

func (h *Webhook) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != h.cfg.Path {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if !secretEqual(r.Header.Get(webhookHeader), h.cfg.Secret) {
		if h.limiter.exceeded(remoteHost(r)) {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	select {
	case h.slots <- struct{}{}:
		defer func() { <-h.slots }()
	default:
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(h.receive(w, r))
}

func (h *Webhook) receive(w http.ResponseWriter, r *http.Request) int {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxWebhookBodyBytes))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return http.StatusRequestEntityTooLarge
		}
		return http.StatusBadRequest
	}
	var decoded apiUpdate
	if err := json.Unmarshal(raw, &decoded); err != nil || decoded.UpdateID <= 0 {
		return http.StatusBadRequest
	}
	update := decoded.mapping()
	if !slices.Contains(h.cfg.AllowedUserIDs, update.UserID) {
		h.cfg.Log.DebugContext(r.Context(), "telegram webhook update dropped", "update_id", update.ID)
		return http.StatusOK
	}
	if !h.inbox.Add(update) {
		h.cfg.Log.WarnContext(r.Context(), "telegram webhook inbox full", "update_id", update.ID)
		return http.StatusServiceUnavailable
	}
	h.cfg.Log.DebugContext(r.Context(), "telegram webhook update queued", "update_id", update.ID)
	return http.StatusOK
}

func secretEqual(got, want string) bool {
	a, b := sha256.Sum256([]byte(got)), sha256.Sum256([]byte(want))
	return subtle.ConstantTimeCompare(a[:], b[:]) == 1
}

func remoteHost(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

type failureLimiter struct {
	mu      sync.Mutex
	counts  map[string]int
	started time.Time
	clock   func() time.Time
}

func newFailureLimiter(clock func() time.Time) *failureLimiter {
	return &failureLimiter{counts: make(map[string]int), started: clock(), clock: clock}
}

func (l *failureLimiter) exceeded(address string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if now := l.clock(); now.Sub(l.started) >= failureWindow {
		clear(l.counts)
		l.started = now
	}
	count, tracked := l.counts[address]
	if !tracked && len(l.counts) >= maxTrackedAddresses || count >= failuresPerWindow {
		return true
	}
	l.counts[address] = count + 1
	return false
}
