package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/LESdylan/automate/internal/config"
	"github.com/LESdylan/automate/internal/runtime"
)

func TestCommands(t *testing.T) {
	t.Setenv("JOBRADAR_CONFIG", "")
	for _, tc := range []struct {
		args string
		ok   bool
	}{{"tick", true}, {"tick -config missing", false}, {"tick extra", false}, {"workshop -once", true}, {"version", true}, {"admin pause", false}, {"admin pause -reason maintenance -config ../../configs/jobradar.example.json", true}} {
		var out, logs bytes.Buffer
		if code := run(t.Context(), strings.Fields(tc.args), &out, &logs); (code == 0) != tc.ok {
			t.Fatal(tc, code, logs.String())
		}
		if tc.args == "tick" && strings.Count(logs.String(), "correlation_id") != 1 {
			t.Fatal(logs.String())
		}
	}
}

func TestUnknownCommandIsAUsageError(t *testing.T) {
	t.Setenv("JOBRADAR_CONFIG", "")
	var logs bytes.Buffer
	code := run(t.Context(), []string{"bogus"}, io.Discard, &logs)
	if code != 2 || !strings.Contains(logs.String(), "unknown command") || strings.Contains(logs.String(), "command failed") {
		t.Fatal(code, logs.String())
	}
}

func TestTickFailure(t *testing.T) {
	t.Setenv("JOBRADAR_CONFIG", "")
	t.Setenv("JOBRADAR_GOVERNOR_REQUIRE_SNAPSHOT", "true")
	t.Setenv("JOBRADAR_TELEGRAM_TOKEN", "hidden-value")
	t.Setenv("JOBRADAR_LOG_LEVEL", "debug")
	var logs bytes.Buffer
	if run(t.Context(), []string{"tick"}, io.Discard, &logs) == 0 || strings.Contains(logs.String(), "hidden-value") || !strings.Contains(logs.String(), `"outcome":"failed"`) {
		t.Fatal(logs.String())
	}
}

func TestAdmin(t *testing.T) {
	r, err := runtime.New(t.Context(), config.Default(), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		action, reason string
		paused         bool
	}{{"pause", "maintenance", true}, {"status", "", true}, {"resume", "", false}, {"status", "", false}, {"usage", "", false}} {
		var out bytes.Buffer
		err := admin(t.Context(), r, tc.action, tc.reason, "", &out)
		var v struct {
			Paused bool
			Mode   string
		}
		if err != nil || json.Unmarshal(out.Bytes(), &v) != nil || v.Paused != tc.paused || v.Mode == "" {
			t.Fatal(tc, out.String(), err)
		}
	}
}

type listener struct {
	net.Listener
	closed  chan struct{}
	started chan struct{}
}

func (l listener) Accept() (net.Conn, error) { close(l.started); <-l.closed; return nil, net.ErrClosed }

func (l listener) Close() error { close(l.closed); return nil }

func (l listener) Addr() net.Addr { return &net.TCPAddr{} }

func TestServe(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r, err := runtime.New(t.Context(), config.Default(), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = r.Run(ctx); err != nil {
		t.Fatal(err)
	}
	h := health(r)
	for _, path := range []string{"/healthz", "/readyz"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequestWithContext(ctx, "GET", path, nil))
		if w.Code != 200 || !json.Valid(w.Body.Bytes()) || path == "/readyz" && !strings.Contains(w.Body.String(), "last_tick_age") {
			t.Fatal(w)
		}
	}
	l := listener{closed: make(chan struct{}), started: make(chan struct{})}
	done := make(chan error, 1)
	go func() { done <- serve(ctx, l, h, r.Serve, slog.New(slog.NewJSONHandler(io.Discard, nil))) }()
	select {
	case <-l.started:
	case <-time.After(time.Second):
		t.Fatal("server did not start")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("shutdown blocked")
	}
}

func TestHealthCommand(t *testing.T) {
	t.Setenv("JOBRADAR_CONFIG", "")
	var lc net.ListenConfig
	l, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	unused := l.Addr().String()
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		status int
		listen string
		driver string
		want   int
	}{
		{"ready", http.StatusOK, "", "", 0},
		{"unready", http.StatusServiceUnavailable, "", "", 1},
		{"missing", http.StatusNotFound, "", "", 1},
		{"unreachable", 0, unused, "", 1},
		{"storage untouched", http.StatusOK, "", "sqlite", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			address := tc.listen
			if address == "" {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(tc.status) }))
				defer srv.Close()
				address = strings.TrimPrefix(srv.URL, "http://")
			}
			t.Setenv("JOBRADAR_HTTP_LISTEN", address)
			if tc.driver != "" {
				t.Setenv("JOBRADAR_STORAGE_DRIVER", tc.driver)
				t.Setenv("JOBRADAR_STORAGE_PATH", filepath.Join(t.TempDir(), "absent", "jobradar.db"))
			}
			var out, logs bytes.Buffer
			if code := run(t.Context(), []string{"health"}, &out, &logs); code != tc.want {
				t.Fatal(tc, code, logs.String())
			}
		})
	}
}

func TestMockHealth(t *testing.T) {
	r, err := runtime.New(t.Context(), config.Default(), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	h := mockHandler(r)
	for _, path := range []string{"/healthz", "/readyz", "/v1/boards/orbit/jobs?content=true"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "GET", path, nil))
		if w.Code != http.StatusOK || !json.Valid(w.Body.Bytes()) {
			t.Fatal(path, w.Code, w.Body.String())
		}
	}
}
