package storetest

import (
	"fmt"
	"maps"
	"slices"
	"testing"
	"time"

	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
)

func runClockReset(t *testing.T, newStore func(*testing.T) rg.Store, period string) {
	ctx, s := t.Context(), newStore(t)
	correct := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	future := correct.AddDate(1, 0, 0)
	now := future
	g, err := rg.New(s, func() time.Time { return now }, rg.Policy{Limits: []rg.Limit{{Resource: "a", Period: period, Limit: 1000}}})
	expect(t, err, nil)
	cost := rg.ResourceCost{"a": 2}
	r, err := g.Reserve(ctx, "future", cost)
	expect(t, err, nil)
	expect(t, g.Commit(ctx, r.ID, cost), nil)
	hold, err := g.Reserve(ctx, "open", cost)
	expect(t, err, nil)
	before, err := s.LoadState(ctx)
	expect(t, err, nil)
	now = correct
	_, err = g.Reserve(ctx, "new", cost)
	expect(t, err, rg.ErrUnreliable)
	_, err = g.GetUsage(ctx)
	expect(t, err, rg.ErrUnreliable)
	_, err = g.GetOperatingMode(ctx)
	expect(t, err, rg.ErrUnreliable)
	_, err = g.PauseState(ctx)
	expect(t, err, rg.ErrUnreliable)
	expect(t, g.ResetClock(ctx, now, " ", "repair"), rg.ErrInvalid)
	expect(t, g.ResetClock(ctx, now, "operator", ""), rg.ErrInvalid)
	expect(t, g.ResetClock(ctx, now, "operator", "repair"), nil)
	after, err := s.LoadState(ctx)
	expect(t, err, nil)
	want := rg.PauseState{Paused: true, Manual: true, Actor: "operator", Reason: "repair", ChangedAt: correct}
	if after.Version != before.Version+1 || !after.LastActedAt.Equal(correct) || after.Pause != want {
		t.Fatal(after)
	}
	expect(t, s.SaveState(ctx, before), rg.ErrConflict)
	_, err = g.Reserve(ctx, "new", cost)
	expect(t, err, rg.ErrPaused)
	expect(t, g.Resume(ctx, "operator"), rg.ErrPaused)
	now = correct.Add(30 * time.Minute)
	expect(t, g.Resume(ctx, "operator"), nil)
	next, err := g.Reserve(ctx, "new", rg.ResourceCost{"a": 3})
	expect(t, err, nil)
	if !slices.Equal(next.Periods, []string{"M#2026-01", "D#2026-01-01"}) {
		t.Fatal(next)
	}
	u, err := g.GetUsage(ctx)
	expect(t, err, nil)
	if u.Claimed["a"] != 3 || u.Used["a"] != 0 {
		t.Fatal(u)
	}
	got, err := s.Get(ctx, hold.ID)
	expect(t, err, nil)
	if got.State != rg.Open || !got.ValidUntil.Equal(hold.ValidUntil) {
		t.Fatal(got)
	}
	l, err := s.LoadCounters(ctx, r.Periods, future, future.Add(-24*time.Hour))
	expect(t, err, nil)
	for _, key := range r.Periods {
		c := l.Periods[key]
		if c.Used["a"] != 2 || c.Claimed["a"] != 4 || l.Recent["a"] != 2 {
			t.Fatal(l)
		}
	}
}

func clockReset(t *testing.T, newStore func(*testing.T) rg.Store) {
	for _, period := range []string{"day", "month"} {
		t.Run("reset "+period, func(t *testing.T) {
			runClockReset(t, newStore, period)
		})
	}
}

func retainedPeriods(t *testing.T, newStore func(*testing.T) rg.Store) {
	t.Run("retained periods", func(t *testing.T) {
		ctx, s := t.Context(), newStore(t)
		start := time.Date(2025, 12, 1, 0, 0, 0, 0, time.UTC)
		now := start
		g, err := rg.New(s, func() time.Time { return now }, rg.Policy{ReservationTTL: 120 * 24 * time.Hour, Limits: []rg.Limit{{Resource: "a", Period: "day", Limit: 1000}}})
		expect(t, err, nil)
		cost := rg.ResourceCost{"a": 1}
		for _, id := range []string{"a", "b"} {
			_, err := g.Reserve(ctx, id, cost)
			expect(t, err, nil)
		}
		for i, day := range []int{1, 31, 58, 59, 60, 61, 62, 63} {
			now = start.AddDate(0, 0, day)
			r, err := g.Reserve(ctx, fmt.Sprint(i), cost)
			expect(t, err, nil)
			expect(t, g.Commit(ctx, r.ID, cost), nil)
		}
		want := map[string]bool{"M#2025-12": true, "D#2025-12-01": true, "M#2026-01": true, "M#2026-02": true, "D#2026-01-31": true, "D#2026-02-01": true, "D#2026-02-02": true}
		for _, id := range []string{"a", "b"} {
			expect(t, g.Release(ctx, id), nil)
			if id == "b" {
				delete(want, "M#2025-12")
				delete(want, "D#2025-12-01")
			}
			state, err := s.LoadState(ctx)
			expect(t, err, nil)
			if !maps.Equal(state.OpenedPeriods, want) {
				t.Fatalf("after %s got %v, want %v", id, state.OpenedPeriods, want)
			}
		}
		now = start.AddDate(0, 0, 1)
		expect(t, g.ResetClock(ctx, now, "operator", "repair"), nil)
		now = now.Add(30 * time.Minute)
		expect(t, g.Resume(ctx, "operator"), nil)
		u, err := g.GetUsage(ctx)
		expect(t, err, nil)
		if u.Used["a"] != 1 {
			t.Fatal(u)
		}
	})
}
