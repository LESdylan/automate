package runtime

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	app "github.com/univers42/jobRadar42/internal/application"
	"github.com/univers42/jobRadar42/internal/application/tick"
	"github.com/univers42/jobRadar42/internal/config"
	"github.com/univers42/jobRadar42/internal/domain/sources"
	"github.com/univers42/jobRadar42/internal/infrastructure/mock"
	rg "github.com/univers42/jobRadar42/pkg/resourcegovernor"
)

func metricsConfig(t *testing.T) config.Config {
	t.Helper()
	c := config.Default()
	c.Metrics.Enabled = true
	return c
}

func newWiredRuntime(t *testing.T, c config.Config) *Runtime {
	t.Helper()
	r, err := New(t.Context(), c, slog.New(slog.DiscardHandler), WithVersion("test-build"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	return r
}

func scrape(t *testing.T, r *Runtime) string {
	t.Helper()
	h := r.MetricsHandler()
	if h == nil {
		t.Fatal("metrics handler is nil while metrics are enabled")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("scrape status %d: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); got != "text/plain; version=0.0.4; charset=utf-8" {
		t.Fatalf("content type %q", got)
	}
	return rec.Body.String()
}

func serveTicks(t *testing.T, r *Runtime, n int32) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	original := r.execute
	defer func() { r.execute = original }()
	r.interval = time.Millisecond
	var count atomic.Int32
	r.execute = func(ctx context.Context, id string, now time.Time) (tick.Report, error) {
		report, err := original(ctx, id, now)
		if count.Add(1) >= n {
			cancel()
		}
		return report, err
	}
	if err := r.Serve(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestMetricsScrapeAfterTwoTicks(t *testing.T) {
	r := newWiredRuntime(t, metricsConfig(t))
	serveTicks(t, r, 2)
	body := scrape(t, r)
	for _, want := range []string{
		`jobradar_ticks_total{outcome="completed"} 2`,
		"jobradar_tick_duration_seconds_count 2",
		`jobradar_step_duration_seconds_count{step="control"} 2`,
		`jobradar_step_duration_seconds_count{step="discovery"} 2`,
		`jobradar_step_duration_seconds_count{step="heartbeat"} 2`,
		`jobradar_operating_mode{mode="NORMAL"} 1`,
		`jobradar_operating_mode{mode="PAUSED"} 0`,
		`jobradar_governor_limit{resource="scheduler_invocations",period="month"} 1.4e+07`,
		`jobradar_governor_used{resource="scheduler_invocations",period="month"} 2`,
		`jobradar_governor_claimed{resource="scheduler_invocations",period="month"} 2`,
		`jobradar_build_info{version="test-build"} 1`,
		"jobradar_outbox_depth 0",
		"jobradar_metrics_overflow_total 0",
	} {
		if !strings.Contains(body, want+"\n") {
			t.Errorf("scrape missing %s\n%s", want, body)
		}
	}
}

func TestMetricsDisabled(t *testing.T) {
	r := newWiredRuntime(t, config.Default())
	if h := r.MetricsHandler(); h != nil {
		t.Fatal("a disabled registry must not expose a handler")
	}
	if report, err := r.Run(t.Context()); err != nil || report.Outcome != "completed" {
		t.Fatal(report, err)
	}
	serveTicks(t, r, 1)
	if h := r.MetricsHandler(); h != nil {
		t.Fatal("serve must not enable a disabled registry")
	}
}

func TestMetricsRecordNothingOutsideServe(t *testing.T) {
	r := newWiredRuntime(t, metricsConfig(t))
	for range 2 {
		if report, err := r.Run(t.Context()); err != nil || report.Outcome != "completed" {
			t.Fatal(report, err)
		}
	}
	body := scrape(t, r)
	for _, want := range []string{
		"jobradar_ticks_total{outcome=\"completed\"} 0\n",
		"jobradar_tick_duration_seconds_count 0\n",
		"jobradar_governor_limit{resource=\"scheduler_invocations\",period=\"month\"} 0\n",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("one-shot ticks were recorded, missing %s:\n%s", want, body)
		}
	}
	serveTicks(t, r, 1)
	body = scrape(t, r)
	for _, want := range []string{
		"jobradar_ticks_total{outcome=\"completed\"} 1\n",
		"jobradar_governor_limit{resource=\"scheduler_invocations\",period=\"month\"} 1.4e+07\n",
		"jobradar_build_info{version=\"test-build\"} 1\n",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("serve did not record, missing %s:\n%s", want, body)
		}
	}
}

func TestMetricsFoldsUnknownLabelValues(t *testing.T) {
	r := newWiredRuntime(t, metricsConfig(t))
	m := r.metrics
	m.active.Store(true)
	steps := []tick.StepReport{{Name: "surprise", Duration: time.Millisecond}}
	m.tick("surprise", time.Millisecond, steps, rg.Normal)
	m.fetch(sources.Greenhouse, "surprise", app.FetchStats{})
	body := scrape(t, r)
	for _, want := range []string{
		`jobradar_ticks_total{outcome="other"} 1`,
		`jobradar_step_duration_seconds_count{step="other"} 1`,
		`jobradar_fetches_total{provider="greenhouse",outcome="other"} 1`,
		"jobradar_metrics_overflow_total 0",
	} {
		if !strings.Contains(body, want+"\n") {
			t.Errorf("scrape missing %s\n%s", want, body)
		}
	}
	if strings.Contains(body, `outcome="surprise"`) || strings.Contains(body, `step="surprise"`) {
		t.Fatalf("an undeclared label value reached a series:\n%s", body)
	}
}

func TestMetricsHotPathAllocations(t *testing.T) {
	r := newWiredRuntime(t, metricsConfig(t))
	m := r.metrics
	m.active.Store(true)
	steps := []tick.StepReport{{Name: "control", Duration: time.Millisecond}, {Name: "discovery", Duration: time.Millisecond}}
	stats := app.FetchStats{Requests: 1, BytesIn: 64, BytesOut: 32}
	allocs := testing.AllocsPerRun(100, func() {
		m.tick("completed", time.Millisecond, steps, rg.Normal)
		m.fetch(sources.Greenhouse, "ok", stats)
		m.notifications(1, 0)
	})
	if allocs != 0 {
		t.Fatalf("hot path allocated %.1f objects per run", allocs)
	}
}

func TestMetricsRecordsFetchesAndNotifications(t *testing.T) {
	srv := httptest.NewServer(mock.New())
	defer srv.Close()
	c := telegramConfig(t, srv.URL)
	c.Metrics.Enabled = true
	r := newWiredRuntime(t, c)
	serveTicks(t, r, 1)
	publishMockJob(t, srv.URL, "greenhouse", "orbit", "3")
	redueSource(t, r, "greenhouse:orbit")
	serveTicks(t, r, 1)
	body := scrape(t, r)
	for _, want := range []string{
		`jobradar_fetches_total{provider="greenhouse",outcome="ok"}`,
		`jobradar_fetch_bytes_total{provider="greenhouse",direction="in"}`,
		`jobradar_notifications_total{outcome="sent"} 1`,
		`jobradar_step_duration_seconds_count{step="notify"} 2`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("scrape missing %s\n%s", want, body)
		}
	}
}

func TestMetricsHandlerServesOnlyMetrics(t *testing.T) {
	r := newWiredRuntime(t, metricsConfig(t))
	h := r.MetricsHandler()
	for _, tc := range []struct {
		method, path string
		want         int
	}{
		{http.MethodGet, "/metrics", http.StatusOK},
		{http.MethodPost, "/metrics", http.StatusMethodNotAllowed},
		{http.MethodGet, "/healthz", http.StatusNotFound},
		{http.MethodGet, "/", http.StatusNotFound},
		{http.MethodGet, "/v1/health", http.StatusNotFound},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), tc.method, tc.path, nil))
		if rec.Code != tc.want {
			t.Errorf("%s %s: status %d, want %d", tc.method, tc.path, rec.Code, tc.want)
		}
	}
}
