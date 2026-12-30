package httpfetch

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func requestLineBytes(t *testing.T, rawURL string, headers map[string]string) int64 {
	t.Helper()
	target, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("parse %q: %v", rawURL, err)
	}
	size := int64(len("GET "+target.RequestURI()+" HTTP/1.1\r\n") + len("Host: "+target.Host+"\r\n") + len("\r\n"))
	for name, value := range headers {
		size += int64(len(name + ": " + value + "\r\n"))
	}
	return size
}

type failureAccountingCase struct {
	name         string
	status       int
	body         string
	retryAfter   string
	wantKind     Kind
	wantAttempts int
}

func TestFailureAccounting(t *testing.T) {
	for _, c := range []failureAccountingCase{
		{
			name:         "server error exhausts the retry budget",
			status:       http.StatusInternalServerError,
			body:         "boom",
			wantKind:     Transient,
			wantAttempts: 3,
		},
		{
			name:         "rate limited with a body",
			status:       http.StatusTooManyRequests,
			body:         "slow down",
			retryAfter:   "9",
			wantKind:     RateLimited,
			wantAttempts: 1,
		},
		{
			name:         "not found with a body",
			status:       http.StatusNotFound,
			body:         "gone",
			wantKind:     NotFound,
			wantAttempts: 1,
		},
		{
			name:         "empty failure body",
			status:       http.StatusForbidden,
			wantKind:     Forbidden,
			wantAttempts: 1,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			runFailureAccountingCase(t, c)
		})
	}
}

func runFailureAccountingCase(t *testing.T, c failureAccountingCase) {
	t.Helper()
	var hits atomic.Int64
	srv := newServer(t, func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		if c.retryAfter != "" {
			w.Header().Set("Retry-After", c.retryAfter)
		}
		w.WriteHeader(c.status)
		_, _ = io.WriteString(w, c.body)
	})
	cl := newTestClient(t, serverConfig(t, srv.URL), newRecorder())
	rawURL := srv.URL + "/"
	got, err := cl.Get(context.Background(), Request{URL: rawURL})
	if errorOf(t, err).Kind != c.wantKind {
		t.Errorf("kind = %v, want %v", errorOf(t, err).Kind, c.wantKind)
	}
	if int(hits.Load()) != c.wantAttempts {
		t.Errorf("server hits = %d, want %d", hits.Load(), c.wantAttempts)
	}
	if got.Attempts != c.wantAttempts {
		t.Errorf("Attempts = %d, want %d", got.Attempts, c.wantAttempts)
	}
	if want := int64(len(c.body)) * int64(c.wantAttempts); got.Bytes != want {
		t.Errorf("Bytes = %d, want %d", got.Bytes, want)
	}
	if want := int64(c.wantAttempts) * requestLineBytes(t, rawURL, nil); got.Sent != want {
		t.Errorf("Sent = %d, want %d", got.Sent, want)
	}
	if got.Body != nil || got.Status != 0 {
		t.Errorf("failure response carries a body or status: %+v", got)
	}
}

func TestTooLargeAccounting(t *testing.T) {
	for _, c := range []struct {
		name      string
		handler   http.HandlerFunc
		wantBytes int64
	}{
		{
			name: "streamed body is counted up to the cap",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, strings.Repeat("x", 32))
				w.(http.Flusher).Flush()
				_, _ = io.WriteString(w, strings.Repeat("x", 4064))
			},
			wantBytes: 17,
		},
		{
			name: "declared length above the cap is refused unread",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Length", "4096")
				_, _ = io.WriteString(w, strings.Repeat("x", 4096))
			},
			wantBytes: 0,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv := newServer(t, c.handler)
			cfg := serverConfig(t, srv.URL)
			cfg.MaxBodyBytes = 16
			cl := newTestClient(t, cfg, newRecorder())
			rawURL := srv.URL + "/"
			got, err := cl.Get(context.Background(), Request{URL: rawURL})
			if errorOf(t, err).Kind != TooLarge {
				t.Errorf("kind = %v, want too_large", errorOf(t, err).Kind)
			}
			if got.Attempts != 1 {
				t.Errorf("Attempts = %d, want 1", got.Attempts)
			}
			if got.Bytes != c.wantBytes {
				t.Errorf("Bytes = %d, want %d", got.Bytes, c.wantBytes)
			}
			if want := requestLineBytes(t, rawURL, nil); got.Sent != want {
				t.Errorf("Sent = %d, want %d", got.Sent, want)
			}
		})
	}
}

func TestTimeoutMidBodyAccounting(t *testing.T) {
	var hits atomic.Int64
	srv := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Length", "4096")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "partial")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	cfg := serverConfig(t, srv.URL)
	cfg.RequestTimeout = 50 * time.Millisecond
	cfg.MaxRetries = 1
	cl := newTestClient(t, cfg, newRecorder())
	rawURL := srv.URL + "/"
	got, err := cl.Get(context.Background(), Request{URL: rawURL})
	if errorOf(t, err).Kind != Transient {
		t.Errorf("kind = %v, want transient", errorOf(t, err).Kind)
	}
	if hits.Load() != 2 || got.Attempts != 2 {
		t.Errorf("hits = %d, Attempts = %d, want 2 and 2", hits.Load(), got.Attempts)
	}
	if got.Bytes != 14 {
		t.Errorf("Bytes = %d, want the seven bytes read on each of two attempts", got.Bytes)
	}
	if want := 2 * requestLineBytes(t, rawURL, nil); got.Sent != want {
		t.Errorf("Sent = %d, want %d", got.Sent, want)
	}
}

func TestRefusedRequestAccounting(t *testing.T) {
	var hits atomic.Int64
	srv := newServer(t, func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
	})
	for _, c := range []struct {
		name         string
		rawURL       string
		allowedHosts []string
		cancel       bool
		wantKind     Kind
	}{
		{
			name:         "host outside the allowlist",
			rawURL:       srv.URL + "/",
			allowedHosts: []string{"boards.example.test"},
			wantKind:     Blocked,
		},
		{
			name:         "unsupported scheme",
			rawURL:       "ftp://127.0.0.1/jobs",
			allowedHosts: []string{"127.0.0.1"},
			wantKind:     Blocked,
		},
		{
			name:         "invalid url",
			rawURL:       "://nope",
			allowedHosts: []string{"127.0.0.1"},
			wantKind:     Malformed,
		},
		{
			name:         "context already done",
			rawURL:       srv.URL + "/",
			allowedHosts: []string{"127.0.0.1"},
			cancel:       true,
			wantKind:     Canceled,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			cfg := serverConfig(t, srv.URL)
			cfg.AllowedHosts = c.allowedHosts
			cl := newTestClient(t, cfg, newRecorder())
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if c.cancel {
				cancel()
			}
			got, err := cl.Get(ctx, Request{URL: c.rawURL})
			if errorOf(t, err).Kind != c.wantKind {
				t.Errorf("kind = %v, want %v", errorOf(t, err).Kind, c.wantKind)
			}
			if !reflect.DeepEqual(got, Response{}) {
				t.Errorf("response = %+v, want zero work reported", got)
			}
		})
	}
	if hits.Load() != 0 {
		t.Errorf("server hits = %d, want 0", hits.Load())
	}
}

func TestCooldownRefusalAccounting(t *testing.T) {
	var hits atomic.Int64
	srv := newServer(t, func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.Header().Set("Retry-After", "9")
		w.WriteHeader(http.StatusTooManyRequests)
	})
	cl := newTestClient(t, serverConfig(t, srv.URL), newRecorder())
	req := Request{URL: srv.URL + "/"}

	first, err := cl.Get(context.Background(), req)
	if errorOf(t, err).Kind != RateLimited {
		t.Fatalf("first kind = %v, want rate_limited", errorOf(t, err).Kind)
	}
	if first.Attempts != 1 || first.Sent <= 0 {
		t.Fatalf("first response = %+v, want one measured attempt", first)
	}

	second, err := cl.Get(context.Background(), req)
	if errorOf(t, err).Kind != RateLimited {
		t.Errorf("second kind = %v, want rate_limited", errorOf(t, err).Kind)
	}
	if !reflect.DeepEqual(second, Response{}) {
		t.Errorf("second response = %+v, want zero work reported", second)
	}
	if hits.Load() != 1 {
		t.Errorf("server hits = %d, want 1", hits.Load())
	}
}

func TestSentEstimate(t *testing.T) {
	srv := newServer(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "ok")
	})
	cfg := serverConfig(t, srv.URL)
	cfg.UserAgent = "jobradar42/1.0"
	cl := newTestClient(t, cfg, newRecorder())
	rawURL := srv.URL + "/jobs?mode=json"
	agent := map[string]string{"User-Agent": "jobradar42/1.0"}

	got, err := cl.Get(context.Background(), Request{URL: rawURL})
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if want := requestLineBytes(t, rawURL, agent); got.Sent != want {
		t.Errorf("Sent = %d, want %d", got.Sent, want)
	}

	conditional := map[string]string{
		"User-Agent":        "jobradar42/1.0",
		"If-None-Match":     `"v1"`,
		"If-Modified-Since": "Wed, 31 Dec 2025 23:59:59 GMT",
	}
	got, err = cl.Get(context.Background(), Request{URL: rawURL, ETag: `"v1"`, LastModified: "Wed, 31 Dec 2025 23:59:59 GMT"})
	if err != nil {
		t.Fatalf("conditional Get: %v", err)
	}
	if want := requestLineBytes(t, rawURL, conditional); got.Sent != want {
		t.Errorf("conditional Sent = %d, want %d", got.Sent, want)
	}
}

func TestSentGrowsWithRetries(t *testing.T) {
	var hits atomic.Int64
	srv := newServer(t, func(w http.ResponseWriter, _ *http.Request) {
		if hits.Add(1) < 3 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = io.WriteString(w, "ok")
	})
	cl := newTestClient(t, serverConfig(t, srv.URL), newRecorder())
	rawURL := srv.URL + "/"
	got, err := cl.Get(context.Background(), Request{URL: rawURL})
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Attempts != 3 {
		t.Fatalf("Attempts = %d, want 3", got.Attempts)
	}
	if want := 3 * requestLineBytes(t, rawURL, nil); got.Sent != want {
		t.Errorf("Sent = %d, want %d", got.Sent, want)
	}
}

func TestSuccessAccountingAfterFailedAttempt(t *testing.T) {
	var hits atomic.Int64
	srv := newServer(t, func(w http.ResponseWriter, _ *http.Request) {
		if hits.Add(1) == 1 {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = io.WriteString(w, "retry later")
			return
		}
		_, _ = io.WriteString(w, "ok")
	})
	cl := newTestClient(t, serverConfig(t, srv.URL), newRecorder())
	rawURL := srv.URL + "/"
	got, err := cl.Get(context.Background(), Request{URL: rawURL})
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Attempts != 2 {
		t.Errorf("Attempts = %d, want 2", got.Attempts)
	}
	if want := int64(len("retry later") + len("ok")); got.Bytes != want {
		t.Errorf("Bytes = %d, want %d", got.Bytes, want)
	}
	if want := 2 * requestLineBytes(t, rawURL, nil); got.Sent != want {
		t.Errorf("Sent = %d, want %d", got.Sent, want)
	}
}
