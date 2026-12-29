package storetest

import (
	"errors"
	"testing"
	"time"

	rg "github.com/univers42/jobRadar42/pkg/resourcegovernor"
)

func expect(t *testing.T, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("got %v, want %v", err, want)
	}
}

func Run(t *testing.T, newStore func(t *testing.T) rg.Store) {
	t.Helper()
	safety(t, newStore)
	clockReset(t, newStore)
	retainedPeriods(t, newStore)
	velocity(t, newStore)
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	keys := []string{"M#2026-01", "D#2026-01-01"}
	for _, name := range []string{
		"atomic claims", "duplicate create", "conditional transitions", "release",
		"expired open only", "optimistic state", "stale creation", "stale period",
	} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			s := newStore(t)
			load := func() rg.State {
				t.Helper()
				state, err := s.LoadState(ctx)
				expect(t, err, nil)
				return state
			}
			counters := func() rg.Ledger {
				t.Helper()
				ledger, err := s.LoadCounters(ctx, keys, now, now.Add(-24*time.Hour))
				expect(t, err, nil)
				return ledger
			}
			verify := func(claimed, used int64) {
				t.Helper()
				ledger := counters()
				for _, key := range keys {
					c, ok := ledger.Periods[key]
					if !ok {
						t.Fatalf("missing counters for %s", key)
					}
					if c.Claimed["a"] != claimed || c.Used["a"] != used || c.Claimed["b"] != claimed*2 || c.Used["b"] != used*2 {
						t.Fatalf("%s: %+v", key, c)
					}
				}
			}
			r := rg.Reservation{ID: "first", Periods: keys, Reserved: rg.ResourceCost{"a": 3, "b": 6}, State: rg.Open, ValidUntil: now.Add(time.Minute)}
			claims := []rg.Claim{{Period: keys[0], MaxClaimed: rg.ResourceCost{"a": 10}}, {Period: keys[1], MaxClaimed: rg.ResourceCost{"b": 0}}}
			initial := load()
			if name == "optimistic state" || name == "stale creation" {
				next := initial
				next.Mode = rg.Critical
				expect(t, s.SaveState(ctx, next), nil)
				expect(t, s.SaveState(ctx, initial), rg.ErrConflict)
				if got := load(); got.Version != initial.Version+1 || got.Mode != rg.Critical {
					t.Fatal(got)
				}
				if name == "stale creation" {
					_, err := s.Create(ctx, r, claims, initial)
					expect(t, err, rg.ErrConflict)
					verify(0, 0)
				}
				return
			}
			_, err := s.Create(ctx, r, claims, initial)
			expect(t, err, nil)
			if got := load(); got.Version != initial.Version+1 {
				t.Fatalf("state version after create %d", got.Version)
			}
			verify(3, 0)
			switch name {
			case "stale period":
				r.ID = "stale"
				claims[1].MaxClaimed["b"] = 6
				_, err = s.Create(ctx, r, claims, load())
				expect(t, err, rg.ErrConflict)
				verify(3, 0)
			case "atomic claims":
				r.ID = "second"
				ledger := counters()
				for i, c := range claims {
					claims[i].Version = ledger.Periods[c.Period].Version
				}
				_, err = s.Create(ctx, r, claims, load())
				expect(t, err, rg.ErrQuotaExceeded)
				_, err = s.Get(ctx, r.ID)
				expect(t, err, rg.ErrNotFound)
				verify(3, 0)
			case "duplicate create":
				r.Reserved["a"] = 7
				got, err := s.Create(ctx, r, claims, initial)
				expect(t, err, nil)
				if got.Reserved["a"] != 3 {
					t.Fatal(got)
				}
				got.Reserved["a"] = 9
				stored, err := s.Get(ctx, r.ID)
				expect(t, err, nil)
				if stored.Reserved["a"] != 3 {
					t.Fatal(stored)
				}
				verify(3, 0)
			case "conditional transitions":
				started := r
				started.StartedAt = &now
				expect(t, s.Transition(ctx, r, started, load()), nil)
				expect(t, s.Transition(ctx, r, started, load()), rg.ErrConflict)
				done := started
				done.State = rg.Committed
				done.Actual = rg.ResourceCost{"a": 2, "b": 4}
				done.SettledAt = &now
				expect(t, s.Transition(ctx, started, done, initial), rg.ErrConflict)
				verify(3, 0)
				expect(t, s.Transition(ctx, started, done, load()), nil)
				expect(t, s.Transition(ctx, started, done, load()), rg.ErrConflict)
				verify(2, 2)
				if got := counters().Recent["a"]; got != 2 {
					t.Fatal(got)
				}
			case "release":
				released := r
				released.State = rg.Released
				released.SettledAt = &now
				expect(t, s.Transition(ctx, r, released, load()), nil)
				verify(0, 0)
			case "expired open only":
				for _, tc := range []struct {
					at    time.Time
					count int
				}{{now, 0}, {r.ValidUntil, 1}} {
					expired, err := s.ListExpired(ctx, tc.at)
					expect(t, err, nil)
					if len(expired) != tc.count || len(expired) > 0 && expired[0].ID != r.ID {
						t.Fatal(expired)
					}
				}
				settled := r
				settled.State = rg.Settled
				settled.Actual = r.Reserved
				settled.SettledAt = &r.ValidUntil
				expect(t, s.Transition(ctx, r, settled, load()), nil)
				expired, err := s.ListExpired(ctx, r.ValidUntil)
				expect(t, err, nil)
				if len(expired) != 0 {
					t.Fatal(expired)
				}
				verify(3, 3)
			}
		})
	}
}
