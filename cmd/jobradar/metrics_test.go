package main

import (
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/LESdylan/automate/internal/config"
	"github.com/LESdylan/automate/internal/runtime"
)

func freeAddress(t *testing.T) string {
	t.Helper()
	var lc net.ListenConfig
	l, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := l.Addr().String()
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	return address
}

func get(t *testing.T, url string) (int, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(body)
}

func TestMetricsListenerServesOnlyMetrics(t *testing.T) {
	c := config.Default()
	c.Metrics.Enabled = true
	c.Metrics.Listen = freeAddress(t)
	r, err := runtime.New(t.Context(), c, slog.New(slog.DiscardHandler), runtime.WithVersion("test-build"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	stop, err := startMetrics(t.Context(), c, r, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	base := "http://" + c.Metrics.Listen
	status, body := get(t, base+"/metrics")
	if status != http.StatusOK || !strings.Contains(body, "jobradar_metrics_overflow_total") {
		t.Fatalf("scrape: %d %s", status, body)
	}
	for _, path := range []string{"/healthz", "/readyz", "/", "/v1/health"} {
		if status, _ := get(t, base+path); status != http.StatusNotFound {
			t.Errorf("%s on the metrics listener: %d, want 404", path, status)
		}
	}
	stop()
	dialer := &net.Dialer{Timeout: time.Second}
	if conn, err := dialer.DialContext(t.Context(), "tcp", c.Metrics.Listen); err == nil {
		_ = conn.Close()
		t.Fatal("the metrics listener survived its stop function")
	}
}

func TestMetricsListenerDisabled(t *testing.T) {
	c := config.Default()
	c.Metrics.Listen = freeAddress(t)
	r, err := runtime.New(t.Context(), c, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	stop, err := startMetrics(t.Context(), c, r, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	if stop != nil {
		defer stop()
		t.Fatal("a disabled registry must not return a stop function")
	}
	dialer := &net.Dialer{Timeout: time.Second}
	conn, err := dialer.DialContext(t.Context(), "tcp", c.Metrics.Listen)
	if err == nil {
		_ = conn.Close()
		t.Fatal("a disabled registry must not open a listener")
	}
}

func TestMetricsListenerIsSeparateFromTheAPI(t *testing.T) {
	c := apiConfig(t)
	c.Metrics.Enabled = true
	c.Metrics.Listen = freeAddress(t)
	c.HTTP.Listen = freeAddress(t)
	r, err := runtime.New(t.Context(), c, slog.New(slog.DiscardHandler), runtime.WithVersion("test-build"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	api, err := buildAPI(r, c)
	if err != nil {
		t.Fatal(err)
	}
	h := health(r)
	h.Handle("/", api.Handler())
	var lc net.ListenConfig
	l, err := lc.Listen(t.Context(), "tcp", c.HTTP.Listen)
	if err != nil {
		t.Fatal(err)
	}
	stopAPI, err := serveListener(t, l, h)
	if err != nil {
		t.Fatal(err)
	}
	defer stopAPI()
	stopMetrics, err := startMetrics(t.Context(), c, r, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	defer stopMetrics()
	if status, _ := get(t, "http://"+c.HTTP.Listen+"/metrics"); status != http.StatusUnauthorized {
		t.Errorf("the automation API answers /metrics without a token: %d", status)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+c.HTTP.Listen+"/metrics", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+c.HTTP.Token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("the automation API serves /metrics: %d", resp.StatusCode)
	}
	if status, _ := get(t, "http://"+c.Metrics.Listen+"/v1/health"); status != http.StatusNotFound {
		t.Errorf("the metrics listener serves the API: %d", status)
	}
	req, err = http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+c.Metrics.Listen+"/metrics", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer wrong-token")
	scrape, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = scrape.Body.Close() }()
	if scrape.StatusCode != http.StatusOK {
		t.Fatalf("the scrape must not require authentication: %d", scrape.StatusCode)
	}
}

func serveListener(t *testing.T, l net.Listener, h http.Handler) (func(), error) {
	t.Helper()
	srv := &http.Server{Handler: h, ReadHeaderTimeout: time.Second}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = srv.Serve(l)
	}()
	return func() {
		_ = srv.Close()
		<-done
	}, nil
}
