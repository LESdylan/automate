package runtime

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"sync/atomic"
	"time"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/application/tick"
	"github.com/LESdylan/automate/internal/config"
	"github.com/LESdylan/automate/internal/domain/jobs"
	"github.com/LESdylan/automate/internal/domain/sources"
	"github.com/LESdylan/automate/internal/infrastructure/metrics"
	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
)

const (
	foldedLabel          = "other"
	metricsPageSize      = 100
	metricsMaxPages      = 100
	metricsCollectBudget = 2 * time.Second
)

func tickOutcomes() []string {
	return []string{"completed", "failed", "deadline_exceeded", "skipped_overlap", "skipped_paused", "skipped_quota", "skipped_duplicate", foldedLabel}
}

func stepNames() []string {
	return []string{"control", "usage", "telegram", "discovery", "ai", "notify", "workshop", "heartbeat", foldedLabel}
}

func fetchOutcomes() []string {
	return []string{"ok", "not_modified", "timeout", "error", foldedLabel}
}

func operatingModes() []string {
	return []string{string(rg.Normal), string(rg.Optimized), string(rg.Restricted), string(rg.Critical), string(rg.Paused)}
}

type resourceKey struct{ resource, period string }
type fetchKey struct {
	provider sources.Provider
	outcome  string
}

type recorder struct {
	registry *metrics.Registry
	active   atomic.Bool
	version  string
	build    metrics.Gauge
	ticks    map[string]metrics.CounterSeries
	steps    map[string]metrics.HistogramSeries
	duration metrics.HistogramSeries
	modes    map[string]metrics.GaugeSeries
	used     map[resourceKey]metrics.GaugeSeries
	claimed  map[resourceKey]metrics.GaugeSeries
	limits   map[resourceKey]metrics.GaugeSeries
	fetches  map[fetchKey]metrics.CounterSeries
	bytesIn  map[sources.Provider]metrics.CounterSeries
	bytesOut map[sources.Provider]metrics.CounterSeries
	notices  map[string]metrics.CounterSeries
	outbox   metrics.GaugeSeries
	governor *rg.Governor
	store    app.OutboxStore
	policy   []config.Limit
	log      *slog.Logger
}

func newRecorder(ctx context.Context, c config.Config, g *rg.Governor, outbox app.OutboxStore, log *slog.Logger, version string) (*recorder, error) {
	registry := metrics.NewRegistry()
	families, err := metrics.Standard(registry)
	if err != nil {
		return nil, fmt.Errorf("metrics families: %w", err)
	}
	m := &recorder{
		registry: registry,
		version:  version,
		build:    families.BuildInfo,
		ticks:    make(map[string]metrics.CounterSeries),
		steps:    make(map[string]metrics.HistogramSeries),
		modes:    make(map[string]metrics.GaugeSeries),
		used:     make(map[resourceKey]metrics.GaugeSeries),
		claimed:  make(map[resourceKey]metrics.GaugeSeries),
		limits:   make(map[resourceKey]metrics.GaugeSeries),
		fetches:  make(map[fetchKey]metrics.CounterSeries),
		bytesIn:  make(map[sources.Provider]metrics.CounterSeries),
		bytesOut: make(map[sources.Provider]metrics.CounterSeries),
		notices:  make(map[string]metrics.CounterSeries),
		governor: g,
		store:    outbox,
		policy:   slices.Clone(c.Governor.Limits),
		log:      log,
	}
	for _, outcome := range tickOutcomes() {
		m.ticks[outcome] = families.Ticks.With(outcome)
	}
	for _, step := range stepNames() {
		m.steps[step] = families.StepDuration.With(step)
	}
	m.duration = families.TickDuration.With()
	for _, mode := range operatingModes() {
		m.modes[mode] = families.OperatingMode.With(mode)
	}
	for _, l := range c.Governor.Limits {
		key := resourceKey{resource: l.Resource, period: l.Period}
		m.used[key] = families.GovernorUsed.With(l.Resource, l.Period)
		m.claimed[key] = families.GovernorClaimed.With(l.Resource, l.Period)
		m.limits[key] = families.GovernorLimit.With(l.Resource, l.Period)
	}
	for _, provider := range []sources.Provider{sources.Greenhouse, sources.Lever, sources.Ashby, sources.Workable, sources.Himalayas, sources.RSS} {
		for _, outcome := range fetchOutcomes() {
			m.fetches[fetchKey{provider: provider, outcome: outcome}] = families.Fetches.With(string(provider), outcome)
		}
		m.bytesIn[provider] = families.FetchBytes.With(string(provider), "in")
		m.bytesOut[provider] = families.FetchBytes.With(string(provider), "out")
	}
	m.notices["sent"] = families.Notifications.With("sent")
	m.notices["failed"] = families.Notifications.With("failed")
	m.outbox = families.OutboxDepth.With()
	registry.Collect(func() { m.collect(ctx) })
	return m, nil
}

func (m *recorder) begin() {
	if m.active.CompareAndSwap(false, true) {
		m.build.With(m.version).Set(1)
		for _, l := range m.policy {
			m.limits[resourceKey{resource: l.Resource, period: l.Period}].Set(float64(l.Limit))
		}
	}
}

func (m *recorder) handler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/metrics", m.registry.Handler())
	return mux
}

func folded[T any](series map[string]T, key string) T {
	if found, ok := series[key]; ok {
		return found
	}
	return series[foldedLabel]
}

func (m *recorder) tick(outcome string, elapsed time.Duration, steps []tick.StepReport, mode rg.OperatingMode) {
	if !m.active.Load() {
		return
	}
	folded(m.ticks, outcome).Inc()
	m.duration.Observe(elapsed.Seconds())
	for _, step := range steps {
		folded(m.steps, step.Name).Observe(step.Duration.Seconds())
	}
	m.setMode(mode)
}

func (m *recorder) setMode(mode rg.OperatingMode) {
	for name, series := range m.modes {
		if name == string(mode) {
			series.Set(1)
		} else {
			series.Set(0)
		}
	}
}

func (m *recorder) notifications(sent, failed int64) {
	if !m.active.Load() {
		return
	}
	if sent > 0 {
		m.notices["sent"].Add(float64(sent))
	}
	if failed > 0 {
		m.notices["failed"].Add(float64(failed))
	}
}

func (m *recorder) fetch(provider sources.Provider, outcome string, stats app.FetchStats) {
	if !m.active.Load() {
		return
	}
	if series, ok := m.fetches[fetchKey{provider: provider, outcome: outcome}]; ok {
		series.Inc()
	} else {
		m.fetches[fetchKey{provider: provider, outcome: foldedLabel}].Inc()
	}
	if stats.BytesIn > 0 {
		m.bytesIn[provider].Add(float64(stats.BytesIn))
	}
	if stats.BytesOut > 0 {
		m.bytesOut[provider].Add(float64(stats.BytesOut))
	}
}

func (m *recorder) collect(parent context.Context) {
	if !m.active.Load() {
		return
	}
	ctx, cancel := context.WithTimeout(parent, metricsCollectBudget)
	defer cancel()
	usage, err := m.governor.GetUsage(ctx)
	if err != nil {
		m.log.WarnContext(ctx, "metrics governor collect", "error", err)
	} else {
		m.setMode(usage.Mode)
		for _, l := range m.policy {
			key := resourceKey{resource: l.Resource, period: l.Period}
			m.used[key].Set(float64(usage.Effective[l.Resource]))
			m.claimed[key].Set(float64(usage.Claimed[l.Resource]))
			m.limits[key].Set(float64(usage.Limits[l.Resource]))
		}
	}
	depth, err := m.outboxDepth(ctx)
	if err != nil {
		m.log.WarnContext(ctx, "metrics outbox collect", "error", err)
		return
	}
	m.outbox.Set(float64(depth))
}

func (m *recorder) outboxDepth(ctx context.Context) (int64, error) {
	now := time.Now().UTC()
	var total int64
	cursor := ""
	for range metricsMaxPages {
		page, err := m.store.ListDue(ctx, now, metricsPageSize, cursor)
		if err != nil {
			return 0, fmt.Errorf("list due notifications: %w", err)
		}
		total += int64(len(page.Items))
		if page.Cursor == "" {
			break
		}
		cursor = page.Cursor
	}
	return total, nil
}

func fetchOutcome(err error, notModified bool) string {
	switch {
	case err == nil && notModified:
		return "not_modified"
	case err == nil:
		return "ok"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	default:
		return "error"
	}
}

type instrumentedProvider struct {
	provider sources.Provider
	inner    app.Provider
	rec      *recorder
}

func (p instrumentedProvider) Fetch(ctx context.Context, source sources.Source, cache sources.CacheState) ([]jobs.Posting, sources.CacheState, bool, app.FetchStats, error) {
	postings, next, notModified, stats, err := p.inner.Fetch(ctx, source, cache)
	if p.rec != nil {
		p.rec.fetch(p.provider, fetchOutcome(err, notModified), stats)
	}
	return postings, next, notModified, stats, err
}

func (r *Runtime) MetricsHandler() http.Handler {
	if r.metrics == nil {
		return nil
	}
	return r.metrics.handler()
}
