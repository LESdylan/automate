package providertest

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/LESdylan/automate/internal/infrastructure/httpfetch"
)

func Serve(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return srv
}

func Client(t *testing.T, rawURL string, tune func(*httpfetch.Config)) *httpfetch.Client {
	t.Helper()
	target, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("parse server URL: %v", err)
	}
	cfg := httpfetch.Config{
		AllowedHosts:         []string{target.Hostname()},
		AllowPrivateNetworks: true,
		RequestTimeout:       5 * time.Second,
		PerHostRate:          1000,
		PerHostBurst:         1000,
	}
	if tune != nil {
		tune(&cfg)
	}
	cl, err := httpfetch.New(cfg, nil,
		func(ctx context.Context, _ time.Duration) error { return ctx.Err() },
		func(time.Duration) time.Duration { return 0 })
	if err != nil {
		t.Fatalf("httpfetch.New: %v", err)
	}
	return cl
}
