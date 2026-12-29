package main

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/univers42/jobRadar42/internal/config"
	"github.com/univers42/jobRadar42/internal/runtime"
)

func apiConfig(t *testing.T) config.Config {
	t.Helper()
	c := config.Default()
	c.HTTP.Enabled = true
	c.HTTP.Token = "test-token"
	c.Governor.Limits = append(c.Governor.Limits,
		config.Limit{Resource: "http_requests", Period: "month", Class: "application", Limit: 3214080, CutoffBasisPoints: 9000},
		config.Limit{Resource: "dynamodb_read_units", Period: "month", Class: "application", Limit: 26784000, CutoffBasisPoints: 9000},
		config.Limit{Resource: "dynamodb_write_units", Period: "month", Class: "application", Limit: 40176000, CutoffBasisPoints: 9000},
	)
	return c
}

func TestServeAutomationAPI(t *testing.T) {
	c := apiConfig(t)
	r, err := runtime.New(t.Context(), c, slog.New(slog.DiscardHandler))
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
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	for _, tc := range []struct {
		name, path, token string
		want              int
	}{
		{"liveness needs no token", "/healthz", "", 200},
		{"readiness needs no token", "/readyz", "", 200},
		{"api needs a token", "/v1/health", "", 401},
		{"api with token", "/v1/health", "test-token", 200},
		{"unknown path", "/v1/absent", "test-token", 404},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req, err := http.NewRequestWithContext(t.Context(), "GET", srv.URL+tc.path, nil)
			if err != nil {
				t.Fatal(err)
			}
			if tc.token != "" {
				req.Header.Set("Authorization", "Bearer "+tc.token)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = resp.Body.Close() }()
			if resp.StatusCode != tc.want {
				t.Fatalf("%s: status %d, want %d", tc.name, resp.StatusCode, tc.want)
			}
		})
	}
}

func TestBuildAPIRequiresToken(t *testing.T) {
	c := apiConfig(t)
	r, err := runtime.New(t.Context(), c, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	c.HTTP.Token = ""
	if _, err := buildAPI(r, c); err == nil {
		t.Fatal("buildAPI must refuse an empty token")
	}
}
