package storetest

import (
	"context"
	"fmt"
	"maps"
	"testing"
	"time"

	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
)

type Storage struct {
	rg.Store
	Dump        func(context.Context) (string, error)
	DropCounter func(context.Context, string) error
	Buckets     func(context.Context, time.Time) (int, error)
	Capacity    func() (float64, float64)
}

const januaryMonthKey = "M#2026-01"

func storageLostPeriod(t *testing.T, fresh func(*testing.T) Storage, period string) {
	ctx, s := t.Context(), fresh(t)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	g, err := rg.New(s, func() time.Time { return now }, rg.Policy{Limits: []rg.Limit{{Resource: "a", Period: "month", Limit: 100}}})
	expect(t, err, nil)
	keys := []string{period}
	l, err := s.LoadCounters(ctx, keys, now, now.Add(-24*time.Hour))
	expect(t, err, nil)
	if c, ok := l.Periods[period]; !ok || c.Version != 0 || c.Used["a"] != 0 {
		t.Fatal(l)
	}
	for i := range 2 {
		r, err := g.Reserve(ctx, fmt.Sprint(i), rg.ResourceCost{"a": 1})
		expect(t, err, nil)
		expect(t, g.Release(ctx, r.ID), nil)
		if period == januaryMonthKey {
			now = now.AddDate(0, 1, 0)
		} else {
			now = now.AddDate(0, 0, 1)
		}
	}
	state, err := s.LoadState(ctx)
	expect(t, err, nil)
	expect(t, s.SaveState(ctx, rg.State{Version: state.Version}), nil)
	stored, err := s.LoadState(ctx)
	expect(t, err, nil)
	if stored.LastActedAt.Before(state.LastActedAt) {
		t.Fatal(stored)
	}
	expect(t, s.DropCounter(ctx, period), nil)
	_, err = s.LoadCounters(ctx, keys, now, now.Add(-24*time.Hour))
	expect(t, err, rg.ErrUnreliable)
}

func storagePrunedPeriod(t *testing.T, fresh func(*testing.T) Storage, period string) {
	ctx, s := t.Context(), fresh(t)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	g, err := rg.New(s, func() time.Time { return now }, rg.Policy{Limits: []rg.Limit{{Resource: "a", Period: "day", Limit: 100}}})
	expect(t, err, nil)
	r, err := g.Reserve(ctx, "closed", rg.ResourceCost{"a": 2})
	expect(t, err, nil)
	expect(t, g.Commit(ctx, r.ID, r.Reserved), nil)
	now = now.AddDate(0, 2, 0)
	expect(t, g.Pause(ctx, "maintenance", "operator"), nil)
	state, err := s.LoadState(ctx)
	expect(t, err, nil)
	if !state.OpenedPeriods[period] {
		t.Fatal(state)
	}
	expect(t, g.Resume(ctx, "operator"), nil)
	state, err = s.LoadState(ctx)
	expect(t, err, nil)
	if state.OpenedPeriods[period] {
		t.Fatal(state)
	}
	for _, want := range []int64{2, 0} {
		if want == 0 {
			expect(t, s.DropCounter(ctx, period), nil)
		}
		l, err := s.LoadCounters(ctx, []string{period}, now, now.Add(-24*time.Hour))
		expect(t, err, nil)
		if c, ok := l.Periods[period]; !ok || c.Used["a"] != want || c.Claimed["a"] != want || (c.Version == 0) != (want == 0) {
			t.Fatal(l)
		}
	}
}

func storageLostCounterSettlement(t *testing.T, fresh func(*testing.T) Storage, amount int64) {
	ctx, s := t.Context(), fresh(t)
	now := time.Now().UTC().Truncate(time.Second)
	g, err := rg.New(s, func() time.Time { return now }, rg.Policy{Limits: []rg.Limit{{Resource: "a", Period: "month", Limit: 100}}})
	expect(t, err, nil)
	r, err := g.Reserve(ctx, "hold", rg.ResourceCost{"a": amount})
	expect(t, err, nil)
	now = r.ValidUntil
	if amount > 0 {
		expect(t, g.SettleExpired(ctx, now), nil)
		r, err = s.Get(ctx, r.ID)
		expect(t, err, nil)
	}
	next := r
	next.State, next.SettledAt, next.Actual = rg.Settled, &now, rg.ResourceCost{"a": amount + 1}
	state, err := s.LoadState(ctx)
	expect(t, err, nil)
	expect(t, s.DropCounter(ctx, r.Periods[1]), nil)
	expect(t, s.Transition(ctx, r, next, state), rg.ErrUnreliable)
	_, err = s.LoadCounters(ctx, r.Periods, now, now.Add(-24*time.Hour))
	expect(t, err, rg.ErrUnreliable)
}

func storageSettlementContinues(t *testing.T, fresh func(*testing.T) Storage) {
	ctx, s := t.Context(), fresh(t)
	day := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	now := day
	g, err := rg.New(s, func() time.Time { return now }, rg.Policy{ReservationTTL: 48 * time.Hour, Limits: []rg.Limit{{Resource: "a", Period: "month", Limit: 1000}}})
	expect(t, err, nil)
	cost := rg.ResourceCost{"a": 1}
	first, err := g.Reserve(ctx, "first", cost)
	expect(t, err, nil)
	now = day.AddDate(0, 0, 1)
	for _, id := range []string{"second", "third"} {
		_, err := g.Reserve(ctx, id, cost)
		expect(t, err, nil)
	}
	now = day.AddDate(0, 0, 4)
	expect(t, s.DropCounter(ctx, first.Periods[1]), nil)
	expect(t, g.SettleExpired(ctx, now), rg.ErrUnreliable)
	stored, err := s.Get(ctx, first.ID)
	expect(t, err, nil)
	if stored.State != rg.Open {
		t.Fatal(stored)
	}
	for _, id := range []string{"second", "third"} {
		r, err := s.Get(ctx, id)
		expect(t, err, nil)
		if r.State != rg.Settled || !maps.Equal(r.Actual, cost) {
			t.Fatal(r)
		}
	}
}

func checkExpiryAtMidpoint(t *testing.T, ctx context.Context, s Storage, at time.Time, create func(string, time.Time) rg.Reservation) {
	t.Helper()
	create("open1", at)
	create("open2", at)
	if s.Capacity != nil {
		s.Capacity()
	}
	expired, err := s.ListExpired(ctx, at)
	expect(t, err, nil)
	if len(expired) != 0 {
		t.Fatal(expired)
	}
	if s.Capacity != nil {
		reads, _ := s.Capacity()
		if reads <= 0 || reads > 4 {
			t.Fatalf("expiry used %g reads", reads)
		}
	}
	expired, err = s.ListExpired(ctx, at.Add(time.Minute))
	expect(t, err, nil)
	if len(expired) != 2 {
		t.Fatal(expired)
	}
	got, err := s.Get(ctx, "1")
	expect(t, err, nil)
	if got.State != rg.Committed {
		t.Fatal(got)
	}
}

func checkCommitWrites(t *testing.T, s Storage, i int, early *float64) {
	t.Helper()
	if s.Capacity == nil {
		return
	}
	_, writes := s.Capacity()
	if i == 30 {
		*early = writes
	}
	if i == 3000 && (writes <= 0 || writes > *early) {
		t.Fatalf("commit 30 used %g writes, commit 3000 used %g", *early, writes)
	}
}

func checkCommitStep(t *testing.T, ctx context.Context, s Storage, day time.Time, i, n int, early *float64) {
	t.Helper()
	checkCommitWrites(t, s, i, early)
	if i != 30 && i != n {
		return
	}
	count, err := s.Buckets(ctx, day)
	expect(t, err, nil)
	if n == 1 && count != 0 || i == 30 && count != 1 || i == 3000 && count != 24 {
		t.Fatalf("%d commits left %d buckets", i, count)
	}
}

func storageCommitScale(t *testing.T, fresh func(*testing.T) Storage, n int) {
	ctx, s := t.Context(), fresh(t)
	day := time.Now().UTC().Truncate(24 * time.Hour)
	period := day.Format("D#2006-01-02")
	var version int64
	create := func(id string, at time.Time) rg.Reservation {
		t.Helper()
		state, err := s.LoadState(ctx)
		expect(t, err, nil)
		r, err := s.Create(ctx, rg.Reservation{ID: id, Periods: []string{period}, State: rg.Open, ValidUntil: at.Add(time.Minute), Reserved: rg.ResourceCost{"requests": 1}}, []rg.Claim{{Period: period, Version: version}}, state)
		expect(t, err, nil)
		version++
		return r
	}
	var early float64
	for i := 1; i <= n; i++ {
		at := day.Add(time.Duration(i-1) * 24 * time.Hour / time.Duration(n))
		r := create(fmt.Sprint(i), at)
		done := r
		done.State, done.SettledAt, done.Actual = rg.Committed, &at, r.Reserved
		if n == 1 {
			done.Actual = rg.ResourceCost{"requests": 0}
		}
		state, err := s.LoadState(ctx)
		expect(t, err, nil)
		if s.Capacity != nil {
			s.Capacity()
		}
		expect(t, s.Transition(ctx, r, done, state), nil)
		version++
		checkCommitStep(t, ctx, s, day, i, n, &early)
		if i == 2000 {
			checkExpiryAtMidpoint(t, ctx, s, at, create)
		}
	}
	l, err := s.LoadCounters(ctx, []string{period}, day.Add(24*time.Hour-time.Second), day.Add(-time.Second))
	expect(t, err, nil)
	if n == 3000 && l.Recent["requests"] != 3000 {
		t.Fatal(l)
	}
}

func RunStorage(t *testing.T, fresh func(*testing.T) Storage) {
	t.Helper()
	clockSafety(t, fresh)
	boundedClock(t, fresh)
	for _, period := range []string{januaryMonthKey, "D#2026-01-01"} {
		t.Run("lost "+period, func(t *testing.T) { storageLostPeriod(t, fresh, period) })
	}
	for _, period := range []string{januaryMonthKey, "D#2026-01-01"} {
		t.Run("pruned "+period, func(t *testing.T) { storagePrunedPeriod(t, fresh, period) })
	}
	for _, amount := range []int64{0, 1} {
		t.Run(fmt.Sprintf("lost counter during settlement %d", amount), func(t *testing.T) {
			storageLostCounterSettlement(t, fresh, amount)
		})
	}
	t.Run("settlement continues past a failure", func(t *testing.T) { storageSettlementContinues(t, fresh) })
	for _, n := range []int{1, 3000} {
		t.Run(fmt.Sprintf("%d commits", n), func(t *testing.T) { storageCommitScale(t, fresh, n) })
	}
}
