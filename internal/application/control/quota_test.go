package control_test

import (
	"context"
	"errors"
	"testing"
	"time"

	app "github.com/univers42/jobRadar42/internal/application"
	"github.com/univers42/jobRadar42/internal/application/control"
	"github.com/univers42/jobRadar42/internal/domain/events"
	"github.com/univers42/jobRadar42/internal/domain/events/schematest"
	"github.com/univers42/jobRadar42/internal/infrastructure/memory"
	rg "github.com/univers42/jobRadar42/pkg/resourcegovernor"
	"github.com/univers42/jobRadar42/pkg/resourcegovernor/memstore"
)

type movingClock struct{ at time.Time }

func (c *movingClock) Now() time.Time { return c.at }

type countingEvents struct {
	app.EventStore
	appends int
	err     error
}

func (c *countingEvents) AppendEvent(ctx context.Context, e events.Envelope) error {
	c.appends++
	if c.err != nil {
		return c.err
	}
	return c.EventStore.AppendEvent(ctx, e)
}

type quotaFixture struct {
	clock    *movingClock
	store    *memory.Store
	events   *countingEvents
	governor *rg.Governor
	control  *control.Control
}

func newQuotaFixture(t *testing.T) *quotaFixture {
	t.Helper()
	f := &quotaFixture{clock: &movingClock{at: time.Date(2026, 1, 10, 12, 0, 0, 0, time.UTC)}}
	f.store = memory.New(f.clock)
	f.events = &countingEvents{EventStore: f.store}
	g, err := rg.New(memstore.New(), f.clock.Now, rg.Policy{ReservationTTL: 72 * time.Hour, Limits: []rg.Limit{
		{Resource: "http_requests", Period: "day", Limit: 100},
		{Resource: "inference_operations", Period: "month", Limit: 1000},
	}})
	if err != nil {
		t.Fatal(err)
	}
	f.governor = g
	f.restart()
	return f
}

func (f *quotaFixture) restart() {
	f.control = control.New(control.Deps{Governor: f.governor, Store: f.store, Notifier: &memory.Notifier{}, Usage: f.governor, Events: f.events, Clock: f.clock})
}

func (f *quotaFixture) hold(t *testing.T, id string, cost rg.ResourceCost) {
	t.Helper()
	if _, err := f.governor.Reserve(t.Context(), id, cost); err != nil {
		t.Fatal(err)
	}
}

func (f *quotaFixture) watch(t *testing.T) {
	t.Helper()
	at := f.clock.Now()
	_, usage, err := f.control.Observe(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := f.control.ReportQuota(t.Context(), usage, at); err != nil {
		t.Fatal(err)
	}
}

func (f *quotaFixture) keys(t *testing.T) []string {
	t.Helper()
	page, err := f.store.ListEvents(t.Context(), "", 100, "")
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range page.Items {
		schematest.Check(t, e)
		if e.ID != events.NewID(e.OccurredAt, e.IdempotencyKey) || e.CorrelationID != e.IdempotencyKey || e.UserID != nil {
			t.Errorf("identity: %+v", e)
		}
		out = append(out, e.IdempotencyKey)
	}
	return out
}

func assertKeys(t *testing.T, got []string, want ...string) {
	t.Helper()
	seen := map[string]int{}
	for _, key := range got {
		seen[key]++
	}
	if len(got) != len(want) {
		t.Fatalf("keys = %v, want %v", got, want)
	}
	for _, key := range want {
		if seen[key] != 1 {
			t.Fatalf("keys = %v, want %v", got, want)
		}
	}
}

func TestQuotaLevels(t *testing.T) {
	for _, tc := range []struct {
		held int64
		want []string
	}{
		{49, nil},
		{50, []string{"quota.warning/http_requests/D#2026-01-10"}},
		{69, []string{"quota.warning/http_requests/D#2026-01-10"}},
		{70, []string{"quota.critical/http_requests/D#2026-01-10"}},
		{80, []string{"quota.critical/http_requests/D#2026-01-10"}},
		{90, []string{"quota.critical/http_requests/D#2026-01-10"}},
	} {
		f := newQuotaFixture(t)
		f.hold(t, "load", rg.ResourceCost{"http_requests": tc.held})
		f.watch(t)
		assertKeys(t, f.keys(t), tc.want...)
	}
}

func TestQuotaOncePerResourcePeriodAndLevel(t *testing.T) {
	f := newQuotaFixture(t)
	f.watch(t)
	if f.events.appends != 0 {
		t.Fatalf("an idle tick attempted %d writes", f.events.appends)
	}
	f.hold(t, "a", rg.ResourceCost{"http_requests": 55, "inference_operations": 550})
	f.watch(t)
	f.watch(t)
	want := []string{"quota.warning/http_requests/D#2026-01-10", "quota.warning/inference_operations/M#2026-01"}
	assertKeys(t, f.keys(t), want...)
	if f.events.appends != 2 {
		t.Fatalf("writes = %d, want one per resource", f.events.appends)
	}
	f.hold(t, "b", rg.ResourceCost{"http_requests": 20})
	f.watch(t)
	want = append(want, "quota.critical/http_requests/D#2026-01-10")
	assertKeys(t, f.keys(t), want...)
	f.clock.at = f.clock.at.Add(24 * time.Hour)
	f.hold(t, "c", rg.ResourceCost{"http_requests": 55})
	f.watch(t)
	want = append(want, "quota.warning/http_requests/D#2026-01-11")
	assertKeys(t, f.keys(t), want...)
}

func TestQuotaRestartAppendsNothingNew(t *testing.T) {
	f := newQuotaFixture(t)
	f.hold(t, "a", rg.ResourceCost{"http_requests": 55})
	f.watch(t)
	f.restart()
	f.clock.at = f.clock.at.Add(time.Minute)
	for range 5 {
		f.watch(t)
	}
	assertKeys(t, f.keys(t), "quota.warning/http_requests/D#2026-01-10")
	if f.events.appends != 3 {
		t.Fatalf("writes = %d, want the first and two refused repeats", f.events.appends)
	}
}

func TestQuotaFailedAppendIsRetried(t *testing.T) {
	f := newQuotaFixture(t)
	f.hold(t, "a", rg.ResourceCost{"http_requests": 55, "inference_operations": 550})
	f.events.err = errors.New("offline")
	_, usage, err := f.control.Observe(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := f.control.ReportQuota(t.Context(), usage, f.clock.Now()); !errors.Is(err, f.events.err) || f.events.appends != 2 {
		t.Fatalf("err = %v, writes = %d", err, f.events.appends)
	}
	f.events.err = nil
	f.watch(t)
	assertKeys(t, f.keys(t), "quota.warning/http_requests/D#2026-01-10", "quota.warning/inference_operations/M#2026-01")
}

func TestQuotaSkipsAReadThatCrossedThePeriod(t *testing.T) {
	f := newQuotaFixture(t)
	f.hold(t, "a", rg.ResourceCost{"http_requests": 55, "inference_operations": 550})
	_, usage, err := f.control.Observe(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	at := f.clock.Now()
	f.clock.at = at.Add(24 * time.Hour)
	if err := f.control.ReportQuota(t.Context(), usage, at); err != nil {
		t.Fatal(err)
	}
	assertKeys(t, f.keys(t), "quota.warning/inference_operations/M#2026-01")
}

func TestManualPauseIsNotAQuotaEvent(t *testing.T) {
	f := newQuotaFixture(t)
	if err := f.governor.Pause(t.Context(), "maintenance", "operator"); err != nil {
		t.Fatal(err)
	}
	status, _, err := f.control.Observe(t.Context())
	if err != nil || !status.Paused || status.Mode != rg.Paused {
		t.Fatal(status, err)
	}
	f.watch(t)
	assertKeys(t, f.keys(t))
}
