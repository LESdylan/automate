package httpapi

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/univers42/jobRadar42/internal/application/automation"
)

func TestConstantTimeEqual(t *testing.T) {
	for _, tc := range []struct {
		name, a, b string
		want       bool
	}{
		{"equal", "secret-token", "secret-token", true},
		{"different", "secret-token", "secret-tokeX", false},
		{"shorter", "secret-token", "secret", false},
		{"longer", "secret-token", "secret-token-extra", false},
		{"empty", "", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := constantTimeEqual(tc.a, tc.b); got != tc.want {
				t.Fatalf("constantTimeEqual(%q,%q)=%v", tc.a, tc.b, got)
			}
		})
	}
}

func TestAuthentication(t *testing.T) {
	f := newHTTPFixture(t)
	for _, tc := range []struct {
		name, header string
		want         int
	}{
		{"missing", "", 401},
		{"wrong", "Bearer wrong-token", 401},
		{"wrong scheme", "Basic dXNlcjpwYXNz", 401},
		{"empty bearer", "Bearer ", 401},
		{"valid", "Bearer " + testToken, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := newRequest(t, "GET", "/v1/health", "")
			if tc.header != "" {
				req.Header.Set("Authorization", tc.header)
			}
			rec := serve(f.api, req)
			if rec.Code != tc.want {
				t.Fatalf("%s: status %d, want %d: %s", tc.name, rec.Code, tc.want, rec.Body.String())
			}
			if tc.want == 401 {
				assertErrorShape(t, rec.Body.Bytes())
				if strings.Contains(rec.Body.String(), testToken) {
					t.Fatal("401 leaked the token")
				}
			}
		})
	}
}

func TestAuthRateLimit(t *testing.T) {
	f := newHTTPFixture(t)
	cfg := testConfig()
	cfg.AuthRateLimit = 3
	api, err := New(cfg, f.svc)
	if err != nil {
		t.Fatal(err)
	}
	last := 0
	for range 6 {
		req := newRequest(t, "GET", "/v1/health", "")
		req.Header.Set("Authorization", "Bearer wrong")
		req.RemoteAddr = "10.0.0.1:1234"
		rec := serve(api, req)
		last = rec.Code
	}
	if last != 429 {
		t.Fatalf("after repeated failures status %d, want 429", last)
	}
	req := newRequest(t, "GET", "/v1/health", "")
	req.Header.Set("Authorization", "Bearer "+testToken)
	req.RemoteAddr = "10.0.0.2:1234"
	if rec := serve(api, req); rec.Code != 200 {
		t.Fatalf("a different address must not be blocked: %d", rec.Code)
	}
}

func TestBodyCap(t *testing.T) {
	f := newHTTPFixture(t)
	rec := f.do(t, "POST", "/v1/jobs", strings.Repeat("x", 256*1024+1), true)
	if rec.Code != 413 {
		t.Fatalf("oversized body status %d, want 413: %s", rec.Code, rec.Body.String())
	}
	assertErrorShape(t, rec.Body.Bytes())
}

func TestQueryCap(t *testing.T) {
	f := newHTTPFixture(t)
	rec := f.do(t, "GET", "/v1/events?after="+strings.Repeat("x", 8*1024+1), "", true)
	if rec.Code != 413 {
		t.Fatalf("oversized query status %d, want 413", rec.Code)
	}
}

func TestHeaderCap(t *testing.T) {
	f := newHTTPFixture(t)
	req := newRequest(t, "GET", "/v1/health", "")
	req.Header.Set("Authorization", "Bearer "+testToken)
	req.Header.Set("X-Large", strings.Repeat("x", 8*1024+1))
	rec := serve(f.api, req)
	if rec.Code != 413 {
		t.Fatalf("oversized headers status %d, want 413", rec.Code)
	}
}

type blockingService struct {
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (s *blockingService) Health(context.Context) (automation.Health, error) {
	s.once.Do(func() { close(s.entered) })
	<-s.release
	return automation.Health{Status: "ok", Mode: "NORMAL"}, nil
}
func (s *blockingService) Events(context.Context, string, int) (automation.EventPage, error) {
	return automation.EventPage{}, nil
}
func (s *blockingService) Acknowledge(context.Context, string, automation.AckRequest) (automation.AckResult, error) {
	return automation.AckResult{}, nil
}
func (s *blockingService) Matches(context.Context, string, string, int) (automation.MatchPage, error) {
	return automation.MatchPage{}, nil
}
func (s *blockingService) Applications(context.Context, automation.ApplicationQuery) (automation.ApplicationPage, error) {
	return automation.ApplicationPage{}, nil
}
func (s *blockingService) RecordApplicationStatus(context.Context, string, automation.ApplicationStatusRequest) (automation.ApplicationStatusResult, error) {
	return automation.ApplicationStatusResult{}, nil
}
func (s *blockingService) IngestJobs(context.Context, string, automation.IngestRequest) (automation.IngestResult, error) {
	return automation.IngestResult{}, nil
}
func (s *blockingService) ProposeSourceCandidates(context.Context, string, automation.SourceCandidatesRequest) (automation.SourceCandidatesResult, error) {
	return automation.SourceCandidatesResult{}, nil
}
func (s *blockingService) Status(context.Context) (automation.StatusReport, error) {
	return automation.StatusReport{}, nil
}
func (s *blockingService) SubmitEnrichment(context.Context, string, automation.EnrichmentRequest) (automation.EnrichmentResult, error) {
	return automation.EnrichmentResult{}, nil
}
func (s *blockingService) RequestRun(context.Context, string, automation.RunRequest) (automation.RunResult, error) {
	return automation.RunResult{}, nil
}

func TestInFlightCap(t *testing.T) {
	svc := &blockingService{entered: make(chan struct{}), release: make(chan struct{})}
	cfg := testConfig()
	cfg.MaxInFlight = 1
	api, err := New(cfg, svc)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan int, 1)
	go func() {
		req := newRequest(t, "GET", "/v1/health", "")
		req.Header.Set("Authorization", "Bearer "+testToken)
		done <- serve(api, req).Code
	}()
	select {
	case <-svc.entered:
	case <-time.After(time.Second):
		t.Fatal("first request never entered the handler")
	}
	req := newRequest(t, "GET", "/v1/health", "")
	req.Header.Set("Authorization", "Bearer "+testToken)
	rec := serve(api, req)
	if rec.Code != 429 || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("in-flight cap status %d, want 429 with Retry-After", rec.Code)
	}
	close(svc.release)
	if code := <-done; code != 200 {
		t.Fatalf("first request status %d", code)
	}
}

func TestUnknownPathAndWrongMethod(t *testing.T) {
	f := newHTTPFixture(t)
	if rec := f.do(t, "GET", "/v1/does-not-exist", "", true); rec.Code != 404 {
		t.Fatalf("unknown path status %d, want 404", rec.Code)
	}
	if rec := f.do(t, "POST", "/v1/health", "{}", true); rec.Code != 405 {
		t.Fatalf("wrong method status %d, want 405", rec.Code)
	}
	if rec := f.do(t, "GET", "/v1/jobs", "", true); rec.Code != 405 {
		t.Fatalf("wrong method on jobs status %d, want 405", rec.Code)
	}
}

func TestApplyTimeouts(t *testing.T) {
	f := newHTTPFixture(t)
	srv := &http.Server{ReadHeaderTimeout: time.Second}
	f.api.Apply(srv)
	cfg := testConfig()
	if srv.ReadTimeout != cfg.ReadTimeout || srv.WriteTimeout != cfg.WriteTimeout || srv.IdleTimeout != cfg.IdleTimeout || srv.ReadHeaderTimeout != cfg.ReadHeaderTimeout {
		t.Fatalf("timeouts not applied: %+v", srv)
	}
	if srv.MaxHeaderBytes == 0 {
		t.Fatal("header cap not applied")
	}
}

func TestReadTimeout(t *testing.T) {
	f := newHTTPFixture(t)
	cfg := testConfig()
	cfg.ReadTimeout = 20 * time.Millisecond
	cfg.ReadHeaderTimeout = 20 * time.Millisecond
	api, err := New(cfg, f.svc)
	if err != nil {
		t.Fatal(err)
	}
	lc := net.ListenConfig{}
	l, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: api.Handler(), ReadHeaderTimeout: 20 * time.Millisecond}
	api.Apply(srv)
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })
	conn, err := (&net.Dialer{}).DialContext(t.Context(), "tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	body := strings.Repeat("x", 100)
	if _, err := fmt.Fprintf(conn, "POST /v1/jobs HTTP/1.1\r\nHost: x\r\nAuthorization: Bearer %s\r\nContent-Length: %d\r\n", testToken, len(body)); err != nil {
		t.Fatal(err)
	}
	time.Sleep(40 * time.Millisecond)
	_ = conn.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
	line, err := bufio.NewReader(conn).ReadString('\n')
	if err == nil && !strings.Contains(line, "408") {
		t.Fatalf("expected the server to time out reading headers, got %q", line)
	}
}

func TestNewRequiresToken(t *testing.T) {
	f := newHTTPFixture(t)
	cfg := testConfig()
	cfg.Token = ""
	if _, err := New(cfg, f.svc); err == nil {
		t.Fatal("New must refuse an empty token")
	}
}
