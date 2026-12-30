package metrics

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func assertHandlerMethodResponse(t *testing.T, method string, wantStatus int, wantAllow string) {
	t.Helper()
	r := NewRegistry()
	rec := httptest.NewRecorder()
	r.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), method, "/metrics", nil))
	if rec.Code != wantStatus {
		t.Fatalf("status %d, want %d", rec.Code, wantStatus)
	}
	if got := rec.Header().Get("Allow"); got != wantAllow {
		t.Fatalf("Allow %q, want %q", got, wantAllow)
	}
	if wantStatus != http.StatusOK {
		return
	}
	if got := rec.Header().Get("Content-Type"); got != "text/plain; version=0.0.4; charset=utf-8" {
		t.Fatalf("Content-Type %q", got)
	}
	if rec.Body.String() != exposition(t, r) {
		t.Fatalf("body differs from WriteTo:\n%s", rec.Body.String())
	}
}

func TestHandlerMethod(t *testing.T) {
	for _, c := range []struct {
		method     string
		wantStatus int
		wantAllow  string
	}{
		{method: http.MethodGet, wantStatus: http.StatusOK},
		{method: http.MethodHead, wantStatus: http.StatusMethodNotAllowed, wantAllow: http.MethodGet},
		{method: http.MethodPost, wantStatus: http.StatusMethodNotAllowed, wantAllow: http.MethodGet},
		{method: http.MethodPut, wantStatus: http.StatusMethodNotAllowed, wantAllow: http.MethodGet},
		{method: http.MethodDelete, wantStatus: http.StatusMethodNotAllowed, wantAllow: http.MethodGet},
		{method: http.MethodPatch, wantStatus: http.StatusMethodNotAllowed, wantAllow: http.MethodGet},
		{method: http.MethodOptions, wantStatus: http.StatusMethodNotAllowed, wantAllow: http.MethodGet},
	} {
		t.Run(c.method, func(t *testing.T) {
			assertHandlerMethodResponse(t, c.method, c.wantStatus, c.wantAllow)
		})
	}
}

func TestHandlerBody(t *testing.T) {
	r := NewRegistry()
	h, err := r.Counter("jobradar_ticks_total", "Ticks.", "outcome")
	if err != nil {
		t.Fatalf("register counter: %v", err)
	}
	h.With("ok").Add(2)
	rec := httptest.NewRecorder()
	r.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	want := overflowBlock +
		"# HELP jobradar_ticks_total Ticks.\n" +
		"# TYPE jobradar_ticks_total counter\n" +
		"jobradar_ticks_total{outcome=\"ok\"} 2\n"
	if rec.Body.String() != want {
		t.Fatalf("body mismatch\ngot:\n%s\nwant:\n%s", rec.Body.String(), want)
	}
}

func TestHandlerScrapeTimeout(t *testing.T) {
	release := make(chan struct{})
	done := make(chan struct{})
	r := NewRegistry(ScrapeTimeout(10 * time.Millisecond))
	r.Collect(func() {
		<-release
		close(done)
	})
	rec := httptest.NewRecorder()
	start := time.Now()
	r.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/metrics", nil))
	elapsed := time.Since(start)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status %d, want 503", rec.Code)
	}
	if elapsed > time.Second {
		t.Fatalf("handler took %s, the response time is not bounded", elapsed)
	}
	close(release)
	<-done
}

func TestCollectRefreshesBeforeScrape(t *testing.T) {
	r := NewRegistry()
	depth, err := r.Gauge("jobradar_outbox_depth", "Outbox depth.")
	if err != nil {
		t.Fatalf("register gauge: %v", err)
	}
	depth.With().Set(1)
	calls := 0
	r.Collect(func() {
		calls++
		depth.With().Set(float64(calls * 10))
	})
	if got := exposition(t, r); !strings.Contains(got, "jobradar_outbox_depth 10\n") {
		t.Fatalf("first scrape did not refresh the gauge:\n%s", got)
	}
	if got := exposition(t, r); !strings.Contains(got, "jobradar_outbox_depth 20\n") {
		t.Fatalf("second scrape did not refresh the gauge:\n%s", got)
	}
	if calls != 2 {
		t.Fatalf("collect called %d times, want 2", calls)
	}
}

func TestCollectTimeout(t *testing.T) {
	release := make(chan struct{})
	done := make(chan struct{})
	r := NewRegistry(CollectTimeout(5 * time.Millisecond))
	depth, err := r.Gauge("jobradar_outbox_depth", "Outbox depth.")
	if err != nil {
		t.Fatalf("register gauge: %v", err)
	}
	depth.With().Set(1)
	var once sync.Once
	r.Collect(func() {
		<-release
		depth.With().Set(2)
		once.Do(func() { close(done) })
	})
	start := time.Now()
	out := exposition(t, r)
	elapsed := time.Since(start)
	if elapsed > time.Second {
		t.Fatalf("scrape took %s, the collect hook is not bounded", elapsed)
	}
	if !strings.Contains(out, "jobradar_outbox_depth 1\n") {
		t.Fatalf("scrape did not use the last known value:\n%s", out)
	}
	close(release)
	<-done
	if got := exposition(t, r); !strings.Contains(got, "jobradar_outbox_depth 2\n") {
		t.Fatalf("gauge not refreshed after the hook completed:\n%s", got)
	}
}

func TestCollectReplacesPreviousHook(t *testing.T) {
	r := NewRegistry()
	depth, err := r.Gauge("jobradar_outbox_depth", "Outbox depth.")
	if err != nil {
		t.Fatalf("register gauge: %v", err)
	}
	r.Collect(func() { depth.With().Set(1) })
	r.Collect(func() { depth.With().Set(2) })
	if got := exposition(t, r); !strings.Contains(got, "jobradar_outbox_depth 2\n") {
		t.Fatalf("last hook did not win:\n%s", got)
	}
	r.Collect(nil)
	depth.With().Set(3)
	if got := exposition(t, r); !strings.Contains(got, "jobradar_outbox_depth 3\n") {
		t.Fatalf("nil hook did not disable collection:\n%s", got)
	}
}

func TestWriteToPropagatesWriterError(t *testing.T) {
	r := NewRegistry()
	if _, err := r.WriteTo(failingWriter{}); err == nil {
		t.Fatal("WriteTo succeeded with a failing writer")
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("write failed") }
