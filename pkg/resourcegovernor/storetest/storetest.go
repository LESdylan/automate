package storetest

import (
	"errors"
	"testing"
	"time"

	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
)

func expect(t *testing.T, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("got %v, want %v", err, want)
	}
}

const caseStaleCreation = "stale creation"

type storeRunEnv struct {
	t    *testing.T
	s    rg.Store
	now  time.Time
	keys []string
}

func (e *storeRunEnv) load() rg.State {
	e.t.Helper()
	state, err := e.s.LoadState(e.t.Context())
	expect(e.t, err, nil)
	return state
}

func (e *storeRunEnv) counters() rg.Ledger {
	e.t.Helper()
	ledger, err := e.s.LoadCounters(e.t.Context(), e.keys, e.now, e.now.Add(-24*time.Hour))
	expect(e.t, err, nil)
	return ledger
}

func (e *storeRunEnv) verify(claimed, used int64) {
	e.t.Helper()
	ledger := e.counters()
	for _, key := range e.keys {
		c, ok := ledger.Periods[key]
		if !ok {
			e.t.Fatalf("missing counters for %s", key)
		}
		if c.Claimed["a"] != claimed || c.Used["a"] != used || c.Claimed["b"] != claimed*2 || c.Used["b"] != used*2 {
			e.t.Fatalf("%s: %+v", key, c)
		}
	}
}

func (e *storeRunEnv) runOptimistic(name string, r rg.Reservation, claims []rg.Claim, initial rg.State) {
	ctx := e.t.Context()
	next := initial
	next.Mode = rg.Critical
	expect(e.t, e.s.SaveState(ctx, next), nil)
	expect(e.t, e.s.SaveState(ctx, initial), rg.ErrConflict)
	if got := e.load(); got.Version != initial.Version+1 || got.Mode != rg.Critical {
		e.t.Fatal(got)
	}
	if name == caseStaleCreation {
		_, err := e.s.Create(ctx, r, claims, initial)
		expect(e.t, err, rg.ErrConflict)
		e.verify(0, 0)
	}
}

func (e *storeRunEnv) runDuplicateCreate(r rg.Reservation, claims []rg.Claim, initial rg.State) {
	ctx := e.t.Context()
	r.Reserved["a"] = 7
	got, err := e.s.Create(ctx, r, claims, initial)
	expect(e.t, err, nil)
	if got.Reserved["a"] != 3 {
		e.t.Fatal(got)
	}
	got.Reserved["a"] = 9
	stored, err := e.s.Get(ctx, r.ID)
	expect(e.t, err, nil)
	if stored.Reserved["a"] != 3 {
		e.t.Fatal(stored)
	}
	e.verify(3, 0)
}

func (e *storeRunEnv) runConditionalTransitions(r rg.Reservation, initial rg.State) {
	ctx := e.t.Context()
	started := r
	started.StartedAt = &e.now
	expect(e.t, e.s.Transition(ctx, r, started, e.load()), nil)
	expect(e.t, e.s.Transition(ctx, r, started, e.load()), rg.ErrConflict)
	done := started
	done.State = rg.Committed
	done.Actual = rg.ResourceCost{"a": 2, "b": 4}
	done.SettledAt = &e.now
	expect(e.t, e.s.Transition(ctx, started, done, initial), rg.ErrConflict)
	e.verify(3, 0)
	expect(e.t, e.s.Transition(ctx, started, done, e.load()), nil)
	expect(e.t, e.s.Transition(ctx, started, done, e.load()), rg.ErrConflict)
	e.verify(2, 2)
	if got := e.counters().Recent["a"]; got != 2 {
		e.t.Fatal(got)
	}
}

func (e *storeRunEnv) runExpiredOpenOnly(r rg.Reservation) {
	ctx := e.t.Context()
	for _, tc := range []struct {
		at    time.Time
		count int
	}{{e.now, 0}, {r.ValidUntil, 1}} {
		expired, err := e.s.ListExpired(ctx, tc.at)
		expect(e.t, err, nil)
		if len(expired) != tc.count || len(expired) > 0 && expired[0].ID != r.ID {
			e.t.Fatal(expired)
		}
	}
	settled := r
	settled.State = rg.Settled
	settled.Actual = r.Reserved
	settled.SettledAt = &r.ValidUntil
	expect(e.t, e.s.Transition(ctx, r, settled, e.load()), nil)
	expired, err := e.s.ListExpired(ctx, r.ValidUntil)
	expect(e.t, err, nil)
	if len(expired) != 0 {
		e.t.Fatal(expired)
	}
	e.verify(3, 3)
}

func runStoreCase(t *testing.T, newStore func(t *testing.T) rg.Store, name string, now time.Time, keys []string) {
	ctx := t.Context()
	e := &storeRunEnv{t: t, s: newStore(t), now: now, keys: keys}
	r := rg.Reservation{ID: "first", Periods: keys, Reserved: rg.ResourceCost{"a": 3, "b": 6}, State: rg.Open, ValidUntil: now.Add(time.Minute)}
	claims := []rg.Claim{{Period: keys[0], MaxClaimed: rg.ResourceCost{"a": 10}}, {Period: keys[1], MaxClaimed: rg.ResourceCost{"b": 0}}}
	initial := e.load()
	if name == "optimistic state" || name == caseStaleCreation {
		e.runOptimistic(name, r, claims, initial)
		return
	}
	_, err := e.s.Create(ctx, r, claims, initial)
	expect(t, err, nil)
	if got := e.load(); got.Version != initial.Version+1 {
		t.Fatalf("state version after create %d", got.Version)
	}
	e.verify(3, 0)
	switch name {
	case "stale period":
		r.ID = "stale"
		claims[1].MaxClaimed["b"] = 6
		_, err = e.s.Create(ctx, r, claims, e.load())
		expect(t, err, rg.ErrConflict)
		e.verify(3, 0)
	case "atomic claims":
		r.ID = "second"
		ledger := e.counters()
		for i, c := range claims {
			claims[i].Version = ledger.Periods[c.Period].Version
		}
		_, err = e.s.Create(ctx, r, claims, e.load())
		expect(t, err, rg.ErrQuotaExceeded)
		_, err = e.s.Get(ctx, r.ID)
		expect(t, err, rg.ErrNotFound)
		e.verify(3, 0)
	case "duplicate create":
		e.runDuplicateCreate(r, claims, initial)
	case "conditional transitions":
		e.runConditionalTransitions(r, initial)
	case "release":
		released := r
		released.State = rg.Released
		released.SettledAt = &now
		expect(t, e.s.Transition(ctx, r, released, e.load()), nil)
		e.verify(0, 0)
	case "expired open only":
		e.runExpiredOpenOnly(r)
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
		"expired open only", "optimistic state", caseStaleCreation, "stale period",
	} {
		t.Run(name, func(t *testing.T) {
			runStoreCase(t, newStore, name, now, keys)
		})
	}
}
