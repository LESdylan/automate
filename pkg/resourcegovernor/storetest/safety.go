package storetest

import (
	"fmt"
	"maps"
	"slices"
	"testing"
	"time"

	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
)

type safetyCase struct {
	name         string
	started      bool
	delay        time.Duration
	actual, want rg.ResourceCost
}

func runSafetyCommitCase(t *testing.T, newStore func(*testing.T) rg.Store, tc safetyCase) {
	ctx, s := t.Context(), newStore(t)
	now := time.Date(2026, 1, 31, 23, 0, 0, 0, time.UTC)
	g, err := rg.New(s, func() time.Time { return now }, rg.Policy{Limits: []rg.Limit{{Resource: "a", Period: "month", Limit: 100}, {Resource: "b", Period: "day", Limit: 100}, {Resource: "c", Period: "month", Limit: 100}}})
	expect(t, err, nil)
	r, err := g.Reserve(ctx, "id", rg.ResourceCost{"a": 3, "b": 6})
	expect(t, err, nil)
	if tc.started {
		expect(t, g.MarkStarted(ctx, r.ID), nil)
	}
	now = now.Add(tc.delay)
	if tc.name == "swept overrun" {
		expect(t, g.SettleExpired(ctx, r.ValidUntil), nil)
	}
	original := maps.Clone(tc.actual)
	var wantErr error
	wantState := rg.Committed
	if tc.delay > 0 {
		wantErr = rg.ErrConflict
		wantState = rg.Settled
	}
	for range 2 {
		expect(t, g.Commit(ctx, r.ID, tc.actual), wantErr)
	}
	result, err := s.Get(ctx, r.ID)
	expect(t, err, nil)
	if !maps.Equal(original, tc.actual) || !maps.Equal(result.Actual, tc.want) || result.State != wantState {
		t.Fatalf("input %v, stored %+v", tc.actual, result)
	}
	l, err := s.LoadCounters(ctx, r.Periods, now, now.Add(-24*time.Hour))
	expect(t, err, nil)
	for _, key := range r.Periods {
		c := l.Periods[key]
		if !maps.Equal(c.Used, tc.want) {
			t.Fatalf("%s: %+v", key, c)
		}
	}
	if tc.delay > 0 && !maps.Equal(l.Recent, tc.want) {
		t.Fatal(l)
	}
	p, err := g.PauseState(ctx)
	expect(t, err, nil)
	if tc.delay > 0 && (!p.Manual || !p.Paused || p.Actor != "governor") {
		t.Fatal(p)
	}
}

func runSafetyRollover(t *testing.T, newStore func(*testing.T) rg.Store, day int) {
	ctx, s := t.Context(), newStore(t)
	now := time.Date(2026, 1, day, 23, 59, 0, 0, time.UTC)
	g, err := rg.New(s, func() time.Time { return now }, rg.Policy{Limits: []rg.Limit{{Resource: "a", Period: "day", Limit: 100}}})
	expect(t, err, nil)
	r, err := g.Reserve(ctx, "before", rg.ResourceCost{"a": 3})
	expect(t, err, nil)
	now = now.Add(time.Minute)
	expect(t, g.MarkStarted(ctx, r.ID), rg.ErrConflict)
	got, err := s.Get(ctx, r.ID)
	expect(t, err, nil)
	if got.StartedAt != nil || got.State != rg.Open {
		t.Fatal(got)
	}
	state, err := s.LoadState(ctx)
	expect(t, err, nil)
	now = now.Add(time.Second)
	expect(t, g.MarkStarted(ctx, r.ID), rg.ErrConflict)
	again, err := s.LoadState(ctx)
	expect(t, err, nil)
	if again.Version != state.Version {
		t.Fatal("repeated rejection wrote state")
	}
	now = now.Add(-2 * time.Second)
	expect(t, g.MarkStarted(ctx, r.ID), rg.ErrConflict)
	expect(t, g.ResetClock(ctx, now, "operator", "repair"), nil)
	expect(t, g.Resume(ctx, "operator"), rg.ErrPaused)
	expect(t, g.MarkStarted(ctx, r.ID), rg.ErrConflict)
	expect(t, g.SettleExpired(ctx, r.ValidUntil), nil)
	l, err := s.LoadCounters(ctx, r.Periods, r.ValidUntil, r.ValidUntil.Add(-24*time.Hour))
	expect(t, err, nil)
	for _, key := range r.Periods {
		if l.Periods[key].Used["a"] != 3 {
			t.Fatal(l)
		}
	}
}

func runSafetyClockOp(t *testing.T, newStore func(*testing.T) rg.Store, operation string) {
	ctx, s := t.Context(), newStore(t)
	now := time.Date(2026, 2, 1, 0, 0, 30, 0, time.UTC)
	policy := rg.Policy{Limits: []rg.Limit{{Resource: "a", Period: "day", Limit: 100}}}
	clock := func() time.Time { return now }
	g, err := rg.New(s, clock, policy)
	expect(t, err, nil)
	cost := rg.ResourceCost{"a": 1}
	r, err := g.Reserve(ctx, "first", cost)
	expect(t, err, nil)
	if operation == "settlement" || operation == "read" {
		now = now.Add(2 * time.Minute)
		if operation == "settlement" {
			expect(t, g.Commit(ctx, r.ID, cost), nil)
		} else {
			_, err = g.GetUsage(ctx)
			expect(t, err, nil)
		}
	}
	g, err = rg.New(s, clock, policy)
	expect(t, err, nil)
	now = now.Add(-time.Minute - time.Nanosecond)
	switch operation {
	case "one minute":
		now = now.Add(time.Nanosecond)
		next, err := g.Reserve(ctx, "second", cost)
		expect(t, err, nil)
		if !slices.Equal(next.Periods, r.Periods) {
			t.Fatal(next)
		}
		expect(t, g.MarkStarted(ctx, r.ID), nil)
		return
	case "read":
		d, e := g.Evaluate(ctx, cost)
		expect(t, e, nil)
		if !d.Allowed {
			t.Fatal(d)
		}
		return
	case "evaluate", "settlement":
		d, e := g.Evaluate(ctx, cost)
		if d.Allowed {
			t.Fatal(d)
		}
		err = e
	case "reserve":
		_, err = g.Reserve(ctx, "second", cost)
	case "emergency":
		_, err = g.ReserveEmergency(ctx, "second", cost)
	case "start":
		err = g.MarkStarted(ctx, r.ID)
	}
	expect(t, err, rg.ErrUnreliable)
}

func runSafetyClockReplay(t *testing.T, newStore func(*testing.T) rg.Store, action string) {
	ctx, s := t.Context(), newStore(t)
	start := time.Now().UTC().Truncate(24 * time.Hour)
	now := start
	policy := rg.Policy{Limits: []rg.Limit{{Resource: "a", Period: "day", Limit: 100}}}
	clock := func() time.Time { return now }
	g, err := rg.New(s, clock, policy)
	expect(t, err, nil)
	cost := rg.ResourceCost{"a": 1}
	r, err := g.Reserve(ctx, "hold", cost)
	expect(t, err, nil)
	for _, at := range []time.Time{start, start.Add(2 * time.Minute)} {
		now = at
		switch action {
		case "commit":
			expect(t, g.Commit(ctx, r.ID, cost), nil)
		case "release":
			expect(t, g.Release(ctx, r.ID), nil)
		case "pause":
			expect(t, g.Pause(ctx, "maintenance", "operator"), nil)
		}
	}
	state, err := s.LoadState(ctx)
	expect(t, err, nil)
	if !state.LastActedAt.Equal(start) {
		t.Fatal(state)
	}
	now = start.Add(-time.Minute - time.Nanosecond)
	g, err = rg.New(s, clock, policy)
	expect(t, err, nil)
	_, err = g.ReserveEmergency(ctx, "rollback", cost)
	expect(t, err, rg.ErrUnreliable)
}

func safetyProviderLag(t *testing.T, newStore func(*testing.T) rg.Store) {
	ctx, s := t.Context(), newStore(t)
	end := time.Date(2026, 1, 31, 23, 45, 0, 0, time.UTC)
	now := end.Add(-96 * time.Hour).Truncate(time.Hour)
	g, err := rg.New(s, func() time.Time { return now }, rg.Policy{Limits: []rg.Limit{{Resource: "a", Period: "month", Limit: 400000}}})
	expect(t, err, nil)
	for i := range 4 {
		cost := rg.ResourceCost{"a": 30000}
		r, err := g.Reserve(ctx, fmt.Sprint(i), cost)
		expect(t, err, nil)
		expect(t, g.Commit(ctx, r.ID, cost), nil)
		now = now.Add(24 * time.Hour)
	}
	now = end
	expect(t, g.Reconcile(ctx, rg.UsageSnapshot{Period: "M#2026-01", SampledAt: now.Add(-72 * time.Hour), Actual: rg.ResourceCost{"a": 300000}}), nil)
	_, err = g.Reserve(ctx, "excess", rg.ResourceCost{"a": 1})
	expect(t, err, rg.ErrQuotaExceeded)
	u, err := g.GetUsage(ctx)
	expect(t, err, nil)
	if u.Effective["a"] != 420000 {
		t.Fatal(u)
	}
}

func safetyExpiredRetentionReplay(t *testing.T, newStore func(*testing.T) rg.Store, emergency bool) {
	ctx, s := t.Context(), newStore(t)
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	g, err := rg.New(s, func() time.Time { return now }, rg.Policy{Limits: []rg.Limit{{Resource: "a", Period: "month", Limit: 1000}}})
	expect(t, err, nil)
	cost := rg.ResourceCost{"a": 1}
	r, err := g.Reserve(ctx, "hold", cost)
	expect(t, err, nil)
	expect(t, g.Commit(ctx, r.ID, cost), nil)
	now = now.Add(7 * 24 * time.Hour)
	stored, err := s.Get(ctx, r.ID)
	expect(t, err, nil)
	if stored.State != rg.Committed || stored.SettledAt == nil {
		t.Fatal(stored)
	}
	if emergency {
		_, err = g.ReserveEmergency(ctx, r.ID, cost)
	} else {
		_, err = g.Reserve(ctx, r.ID, cost)
	}
	expect(t, err, rg.ErrConflict)
}

func safety(t *testing.T, newStore func(*testing.T) rg.Store) {
	for _, tc := range []safetyCase{
		{"partial started", true, 0, rg.ResourceCost{"a": 2}, rg.ResourceCost{"a": 2, "b": 6}},
		{"missing started", true, 0, nil, rg.ResourceCost{"a": 3, "b": 6}},
		{"explicit zero", true, 0, rg.ResourceCost{"b": 0}, rg.ResourceCost{"a": 3, "b": 0}},
		{"partial unstarted", false, 0, rg.ResourceCost{"b": 1}, rg.ResourceCost{"b": 1}},
		{"deadline overrun", false, 5 * time.Minute, rg.ResourceCost{"a": 4, "b": 2}, rg.ResourceCost{"a": 4, "b": 6}},
		{"swept overrun", true, 7 * time.Minute, rg.ResourceCost{"a": 7, "b": 1}, rg.ResourceCost{"a": 7, "b": 6}},
		{"late overrun", true, 6 * time.Minute, rg.ResourceCost{"c": 1}, rg.ResourceCost{"a": 3, "b": 6, "c": 1}},
	} {
		t.Run(tc.name, func(t *testing.T) { runSafetyCommitCase(t, newStore, tc) })
	}
	for _, day := range []int{30, 31} {
		t.Run(fmt.Sprintf("rollover %d", day), func(t *testing.T) { runSafetyRollover(t, newStore, day) })
	}
	for _, operation := range []string{"evaluate", "reserve", "emergency", "start", "one minute", "settlement", "read"} {
		t.Run("clock "+operation, func(t *testing.T) { runSafetyClockOp(t, newStore, operation) })
	}
	for _, action := range []string{"commit", "release", "pause"} {
		t.Run("clock replay "+action, func(t *testing.T) { runSafetyClockReplay(t, newStore, action) })
	}
	t.Run("provider lag and stale snapshot", func(t *testing.T) { safetyProviderLag(t, newStore) })
	for _, emergency := range []bool{false, true} {
		t.Run(fmt.Sprintf("expired retention replay %t", emergency), func(t *testing.T) {
			safetyExpiredRetentionReplay(t, newStore, emergency)
		})
	}
}

func velocity(t *testing.T, newStore func(*testing.T) rg.Store) {
	for _, tc := range []struct {
		age    time.Duration
		recent int64
	}{{24 * time.Hour, 5}, {24*time.Hour + time.Minute, 0}} {
		t.Run("hourly velocity "+tc.age.String(), func(t *testing.T) {
			ctx, s := t.Context(), newStore(t)
			at := time.Date(2026, 1, 29, 12, 10, 0, 0, time.UTC)
			now := at
			g, err := rg.New(s, func() time.Time { return now }, rg.Policy{Limits: []rg.Limit{{Resource: "a", Period: "month", Limit: 100}}})
			expect(t, err, nil)
			for i, n := range []int64{2, 3} {
				cost := rg.ResourceCost{"a": n}
				r, err := g.Reserve(ctx, fmt.Sprint(i), cost)
				expect(t, err, nil)
				expect(t, g.Commit(ctx, r.ID, cost), nil)
				now = now.Add(time.Minute)
			}
			now = at.Add(tc.age)
			l, err := s.LoadCounters(ctx, []string{"M#2026-01"}, now, now.Add(-24*time.Hour))
			expect(t, err, nil)
			if l.Recent["a"] != tc.recent {
				t.Fatal(l)
			}
		})
	}
}
