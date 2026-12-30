package storetest

import (
	"context"
	"reflect"
	"testing"
	"time"

	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
)

type clockFixture struct {
	*rg.Governor
	now time.Time
}

func seedClock(t *testing.T, s Storage, p rg.Policy) *clockFixture {
	t.Helper()
	ctx := t.Context()
	today := time.Now().UTC()
	f := &clockFixture{now: time.Date(today.Year(), today.Month()+1, 1, 12, 0, 0, 0, time.UTC)}
	p.Limits = []rg.Limit{{Resource: "a", Period: "month", Limit: 10000}}
	g, err := rg.New(s, func() time.Time { return f.now }, p)
	expect(t, err, nil)
	f.Governor = g
	expect(t, g.Reconcile(ctx, f.snapshot()), nil)
	r, err := g.Reserve(ctx, "settled", rg.ResourceCost{"a": 2})
	expect(t, err, nil)
	f.now = r.ValidUntil
	expect(t, g.SettleExpired(ctx, f.now), nil)
	_, err = g.Reserve(ctx, "open", rg.ResourceCost{"a": 3})
	expect(t, err, nil)
	return f
}

const (
	monthLayout  = "M#2006-01"
	opPauseState = "pause state"
)

func (f *clockFixture) snapshot() rg.UsageSnapshot {
	return rg.UsageSnapshot{Period: f.now.Format(monthLayout), SampledAt: f.now, Actual: rg.ResourceCost{"a": 100}}
}

func (f *clockFixture) call(ctx context.Context, op string) error {
	cost := rg.ResourceCost{"a": 3}
	var err error
	switch op {
	case "read":
		_, err = f.GetUsage(ctx)
	case "mode":
		_, err = f.GetOperatingMode(ctx)
	case "evaluate":
		_, err = f.Evaluate(ctx, cost)
	case "sweep":
		err = f.SettleExpired(ctx, f.now)
	case "reserve":
		_, err = f.Reserve(ctx, "new", cost)
	case "emergency":
		_, err = f.ReserveEmergency(ctx, "new", cost)
	case "start":
		err = f.MarkStarted(ctx, "open")
	case "commit":
		err = f.Commit(ctx, "open", cost)
	case "release":
		err = f.Release(ctx, "open")
	case "pause":
		err = f.Pause(ctx, "maintenance", "operator")
	case opPauseState:
		_, err = f.PauseState(ctx)
	case "resume":
		err = f.Resume(ctx, "operator")
	case "reconcile":
		err = f.Reconcile(ctx, f.snapshot())
	default:
		return rg.ErrInvalid
	}
	return err
}

func runClockResetAfterOp(t *testing.T, fresh func(*testing.T) Storage, op string) {
	ctx, s := t.Context(), fresh(t)
	f := seedClock(t, s, rg.Policy{})
	correct := f.now
	_, err := f.Reserve(ctx, "pressure", rg.ResourceCost{"a": 5000})
	expect(t, err, nil)
	expect(t, f.Release(ctx, "pressure"), nil)
	before, err := f.GetUsage(ctx)
	expect(t, err, nil)
	if before.Effective["a"] != 102 || before.Mode != rg.Optimized {
		t.Fatal(before)
	}
	f.now = correct.AddDate(0, 0, 400)
	var want error
	if op == "commit" {
		want = rg.ErrConflict
	}
	expect(t, f.call(ctx, op), want)
	f.now = correct
	expect(t, f.ResetClock(ctx, correct, "operator", "repair"), nil)
	expect(t, f.Resume(ctx, "operator"), rg.ErrPaused)
	f.now = correct.Add(30 * time.Minute)
	expect(t, f.Resume(ctx, "operator"), nil)
	after, err := f.GetUsage(ctx)
	expect(t, err, nil)
	if after.Effective["a"] < before.Effective["a"]+3 || after.Used["a"] != 5 {
		t.Errorf("usage before %+v after %+v", before, after)
	}
	f.now = correct.Add(59 * time.Minute)
	mode, err := f.GetOperatingMode(ctx)
	expect(t, err, nil)
	if mode != rg.Critical {
		t.Errorf("early recovery to %s", mode)
	}
	state, err := s.LoadState(ctx)
	expect(t, err, nil)
	month, day := correct.Format(monthLayout), correct.Format("D#2006-01-02")
	for _, key := range []string{month, day} {
		if !state.OpenedPeriods[key] {
			t.Errorf("lost %s", key)
		}
	}
	r, err := s.Get(ctx, "settled")
	expect(t, err, nil)
	if r.State != rg.Settled {
		t.Fatal(r)
	}
	expect(t, f.Commit(ctx, r.ID, rg.ResourceCost{"a": 4}), rg.ErrConflict)
	u, err := f.GetUsage(ctx)
	expect(t, err, nil)
	if u.Used["a"] != 7 || u.Effective["a"] != 107 || u.Mode != rg.Paused {
		t.Fatal(u)
	}
	key := day
	if op == "reserve" || op == "read" {
		key = month
	}
	expect(t, s.DropCounter(ctx, key), nil)
	_, err = f.GetUsage(ctx)
	expect(t, err, rg.ErrUnreliable)
}

func runClockNoWrite(t *testing.T, fresh func(*testing.T) Storage, op string) {
	ctx, s := t.Context(), fresh(t)
	f := seedClock(t, s, rg.Policy{})
	expect(t, f.Release(ctx, "open"), nil)
	before, err := s.LoadState(ctx)
	expect(t, err, nil)
	for _, advance := range []time.Duration{time.Minute, 400 * 24 * time.Hour} {
		f.now = before.LastActedAt.Add(advance)
		if s.Capacity != nil {
			s.Capacity()
		}
		expect(t, f.call(ctx, op), nil)
		if s.Capacity != nil {
			if _, writes := s.Capacity(); writes != 0 {
				t.Fatal(writes)
			}
		}
		after, err := s.LoadState(ctx)
		expect(t, err, nil)
		if !reflect.DeepEqual(before, after) {
			t.Fatal(after)
		}
		_, err = s.Get(ctx, "settled")
		expect(t, err, nil)
		count, err := s.Buckets(ctx, before.LastActedAt.Truncate(24*time.Hour))
		expect(t, err, nil)
		if count != 1 {
			t.Fatal(count)
		}
	}
}

func clockOverrunBeforeExpiry(t *testing.T, fresh func(*testing.T) Storage) {
	ctx, s := t.Context(), fresh(t)
	f := seedClock(t, s, rg.Policy{})
	_, err := f.Reserve(ctx, "another", rg.ResourceCost{"a": 1})
	expect(t, err, nil)
	expect(t, f.SettleExpired(ctx, f.now.AddDate(0, 0, 400)), nil)
	expect(t, f.ResetClock(ctx, f.now, "operator", "repair"), nil)
	f.now = f.now.Add(30 * time.Minute)
	expect(t, f.Resume(ctx, "operator"), nil)
	expect(t, f.Commit(ctx, "open", rg.ResourceCost{"a": 5}), rg.ErrConflict)
	r, err := s.Get(ctx, "open")
	expect(t, err, nil)
	u, err := f.GetUsage(ctx)
	expect(t, err, nil)
	if r.State != rg.Settled || r.Actual["a"] != 5 || u.Effective["a"] != 108 || u.Mode != rg.Paused {
		t.Fatal(r, u)
	}
}

func clockClampedCommit(t *testing.T, fresh func(*testing.T) Storage) {
	ctx, s := t.Context(), fresh(t)
	f := seedClock(t, s, rg.Policy{})
	correct := f.now
	f.now = correct.AddDate(0, 0, 400)
	expect(t, f.Pause(ctx, "maintenance", "operator"), nil)
	f.now = correct
	expect(t, f.Commit(ctx, "open", rg.ResourceCost{"a": 3}), rg.ErrConflict)
	expect(t, f.ResetClock(ctx, correct, "operator", "repair"), nil)
	_, err := s.Get(ctx, "settled")
	expect(t, err, nil)
	u, err := f.GetUsage(ctx)
	expect(t, err, nil)
	if u.Effective["a"] != 105 {
		t.Fatal(u)
	}
}

func clockFailedReadPersistsPause(t *testing.T, fresh func(*testing.T) Storage) {
	ctx, s := t.Context(), fresh(t)
	f := seedClock(t, s, rg.Policy{})
	expect(t, s.DropCounter(ctx, f.snapshot().Period), nil)
	f.now = f.now.Add(2 * time.Minute)
	expect(t, f.call(ctx, "read"), rg.ErrUnreliable)
	state, err := s.LoadState(ctx)
	expect(t, err, nil)
	if state.Mode != rg.Paused || !state.LastActedAt.Equal(f.now) {
		t.Fatal(state)
	}
}

func clockModeReadPersistsTime(t *testing.T, fresh func(*testing.T) Storage) {
	ctx, s := t.Context(), fresh(t)
	f := seedClock(t, s, rg.Policy{})
	expect(t, f.Release(ctx, "open"), nil)
	f.now = f.now.Add(37 * time.Hour)
	mode, err := f.GetOperatingMode(ctx)
	expect(t, err, nil)
	state, err := s.LoadState(ctx)
	expect(t, err, nil)
	if mode != rg.Restricted || !state.LastActedAt.Equal(f.now) {
		t.Fatal(state)
	}
	f.now = f.now.Add(-time.Hour)
	expect(t, f.call(ctx, "read"), rg.ErrUnreliable)
}

func clockResetSnapshot(t *testing.T, fresh func(*testing.T) Storage) {
	ctx, s := t.Context(), fresh(t)
	f := seedClock(t, s, rg.Policy{})
	expect(t, f.ResetClock(ctx, time.Time{}, "operator", "repair"), rg.ErrInvalid)
	correct := f.now
	f.now = correct.AddDate(0, 0, 400)
	expect(t, f.Reconcile(ctx, f.snapshot()), nil)
	expect(t, f.ResetClock(ctx, correct, "operator", "repair"), nil)
	stored, err := s.LoadState(ctx)
	expect(t, err, nil)
	if !stored.Snapshot.SampledAt.Equal(f.now) {
		t.Fatal(stored)
	}
	f.now = correct
	expect(t, f.Reconcile(ctx, f.snapshot()), nil)
	older := f.snapshot()
	older.SampledAt = correct.Add(-time.Minute)
	expect(t, f.Reconcile(ctx, older), rg.ErrConflict)
}

func clockResetRestoresRecoveryHold(t *testing.T, fresh func(*testing.T) Storage) {
	ctx, s := t.Context(), fresh(t)
	f := seedClock(t, s, rg.Policy{})
	correct := f.now
	expect(t, f.Release(ctx, "open"), nil)
	high := f.snapshot()
	high.Forecast = rg.ResourceCost{"a": 9500}
	expect(t, f.Reconcile(ctx, high), nil)
	low := f.snapshot()
	low.Forecast = rg.ResourceCost{"a": 0}
	expect(t, f.Reconcile(ctx, low), nil)
	mode, err := f.GetOperatingMode(ctx)
	expect(t, err, nil)
	if mode != rg.Paused {
		t.Fatal(mode)
	}
	f.now = correct.AddDate(0, 0, 400)
	expect(t, f.call(ctx, "read"), nil)
	f.now = f.now.Add(40 * time.Minute)
	expect(t, f.call(ctx, "read"), nil)
	mode, err = f.GetOperatingMode(ctx)
	expect(t, err, nil)
	if mode != rg.Restricted {
		t.Fatal(mode)
	}
	f.now = correct
	expect(t, f.ResetClock(ctx, correct, "operator", "repair"), nil)
	state, err := s.LoadState(ctx)
	expect(t, err, nil)
	if state.Mode != rg.Paused || !state.MarginSince.Equal(correct) || state.LastRecovery != (rg.Recovery{}) {
		t.Fatal(state)
	}
	expect(t, f.Resume(ctx, "operator"), rg.ErrPaused)
	for _, step := range []struct {
		at   time.Duration
		want rg.OperatingMode
	}{
		{29 * time.Minute, rg.Paused},
		{30 * time.Minute, rg.Critical},
		{59 * time.Minute, rg.Critical},
		{60 * time.Minute, rg.Restricted},
		{89 * time.Minute, rg.Restricted},
		{90 * time.Minute, rg.Optimized},
		{119 * time.Minute, rg.Optimized},
		{120 * time.Minute, rg.Normal},
	} {
		f.now = correct.Add(step.at)
		expect(t, f.call(ctx, "read"), nil)
		state, err := s.LoadState(ctx)
		expect(t, err, nil)
		if state.Mode != step.want {
			t.Fatalf("after %v got %s, want %s", step.at, state.Mode, step.want)
		}
		if step.at == 30*time.Minute {
			expect(t, f.Resume(ctx, "operator"), nil)
		}
	}
}

func clockSafety(t *testing.T, fresh func(*testing.T) Storage) {
	for _, op := range []string{"read", "sweep", "reserve", "commit"} {
		t.Run("reset after "+op, func(t *testing.T) { runClockResetAfterOp(t, fresh, op) })
	}
	for _, op := range []string{"read", "sweep"} {
		t.Run("no write "+op, func(t *testing.T) { runClockNoWrite(t, fresh, op) })
	}
	t.Run("overrun before original expiry", func(t *testing.T) { clockOverrunBeforeExpiry(t, fresh) })
	t.Run("clamped commit after jump", func(t *testing.T) { clockClampedCommit(t, fresh) })
	t.Run("failed read persists pause time", func(t *testing.T) { clockFailedReadPersistsPause(t, fresh) })
	t.Run("mode read persists time", func(t *testing.T) { clockModeReadPersistsTime(t, fresh) })
	t.Run("reset snapshot", func(t *testing.T) { clockResetSnapshot(t, fresh) })
	t.Run("reset restores the whole recovery hold", func(t *testing.T) { clockResetRestoresRecoveryHold(t, fresh) })
}

func dumpStorage(t *testing.T, ctx context.Context, s Storage, correct time.Time) []any {
	t.Helper()
	if s.Dump != nil {
		data, err := s.Dump(ctx)
		expect(t, err, nil)
		return []any{data}
	}
	state, err := s.LoadState(ctx)
	expect(t, err, nil)
	open, err := s.Get(ctx, "open")
	expect(t, err, nil)
	settled, err := s.Get(ctx, "settled")
	expect(t, err, nil)
	l, err := s.LoadCounters(ctx, open.Periods, correct, correct.Add(-24*time.Hour))
	expect(t, err, nil)
	_, err = s.Get(ctx, "new")
	expect(t, err, rg.ErrNotFound)
	return []any{state, open, settled, l}
}

func runBoundedClockOp(t *testing.T, ctx context.Context, s Storage, f *clockFixture, op string, before []any, correct time.Time) {
	if s.Capacity != nil {
		s.Capacity()
	}
	expect(t, f.call(ctx, op), rg.ErrUnreliable)
	if s.Capacity != nil {
		if _, writes := s.Capacity(); writes != 0 {
			t.Fatal(writes)
		}
	}
	if got := dumpStorage(t, ctx, s, correct); !reflect.DeepEqual(got, before) {
		t.Fatal("store changed after refused clock reading")
	}
}

func boundedClock(t *testing.T, fresh func(*testing.T) Storage) {
	const bound = 36 * time.Hour
	t.Run("clock bound", func(t *testing.T) {
		ctx, s := t.Context(), fresh(t)
		f := seedClock(t, s, rg.Policy{MaxClockAdvance: bound})
		correct := f.now
		before := dumpStorage(t, ctx, s, correct)
		f.now = correct.AddDate(0, 0, 400)
		for _, op := range []string{"read", "mode", "evaluate", "sweep", "reserve", "emergency", "start", "commit", "release", "pause", opPauseState, "resume", "reconcile"} {
			t.Run(op, func(t *testing.T) { runBoundedClockOp(t, ctx, s, f, op, before, correct) })
		}
		expect(t, f.Reconcile(ctx, rg.UsageSnapshot{Period: correct.Format(monthLayout), SampledAt: correct, Actual: rg.ResourceCost{"a": 100}}), rg.ErrUnreliable)
		f.now = correct.Add(bound + time.Nanosecond)
		expect(t, f.call(ctx, "pause"), rg.ErrUnreliable)
		f.now = correct.Add(bound)
		expect(t, f.call(ctx, "pause"), nil)
		f.now = f.now.Add(bound + time.Second)
		expect(t, f.call(ctx, "pause"), rg.ErrUnreliable)
		expect(t, f.ResetClock(ctx, f.now, "operator", "repair"), nil)
		expect(t, f.call(ctx, opPauseState), nil)
	})
	t.Run("negative clock bound", func(t *testing.T) {
		p := rg.Policy{MaxClockAdvance: -time.Second, Limits: []rg.Limit{{Resource: "a", Period: "month", Limit: 100}}}
		expect(t, p.Validate(), rg.ErrInvalid)
	})
}
