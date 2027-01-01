package tick_test

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/LESdylan/automate/internal/application/control"
	"github.com/LESdylan/automate/internal/application/tick"
	"github.com/LESdylan/automate/internal/infrastructure/memory"
	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
	"github.com/LESdylan/automate/pkg/resourcegovernor/memstore"
)

type step struct {
	name    string
	control bool
	run     func(context.Context, *tick.Run) error
}

func (s step) Name() string                               { return s.name }
func (s step) Control() bool                              { return s.control }
func (s step) Run(ctx context.Context, r *tick.Run) error { return s.run(ctx, r) }

type fixture struct {
	now  time.Time
	cfg  tick.Config
	deps tick.Deps
}

func setup(t *testing.T) fixture {
	t.Helper()
	now := time.Unix(0, 0).UTC()
	clock := memory.FixedClock{Time: now}
	store := memstore.New()
	g, err := rg.New(store, clock.Now, rg.Policy{Limits: []rg.Limit{{Resource: "requests", Period: "day", Limit: 100}}})
	if err != nil {
		t.Fatal(err)
	}
	return fixture{now, tick.Config{Deadline: 10 * time.Second, LeaseName: "tick", LeaseTTL: time.Minute,
		WorstCase: rg.ResourceCost{"requests": 10}, ControlCost: rg.ResourceCost{"requests": 1},
		Measure: func(d time.Duration, c tick.Counters) rg.ResourceCost {
			if d < 0 {
				t.Error(d)
			}
			return rg.ResourceCost{"requests": c.Requests}
		}}, tick.Deps{Governor: g, State: memory.New(clock), Reservations: store}}
}

type executeCase struct {
	name, outcome string
	want          []string
	cost          int64
	err           error
}

func TestExecute(t *testing.T) {
	failure := errors.New("step failure")
	for _, tc := range []executeCase{
		{"paused", "skipped_paused", []string{"poll"}, 0, nil},
		{"overlap", "skipped_overlap", []string{"poll"}, 0, nil},
		{"unstarted duplicate", "skipped_duplicate", []string{"poll"}, 0, nil},
		{"quota", "skipped_quota", []string{"poll"}, 0, nil},
		{"step error", "failed", []string{"poll", "first"}, 2, failure},
		{"timeout", "deadline_exceeded", []string{"poll", "first"}, 10, context.DeadlineExceeded},
		{"normal", "completed", []string{"poll", "first", "last"}, 4, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t)
			configureExecuteCase(t, &f, tc.name)
			var calls []string
			worker := tick.New(f.cfg, f.deps,
				makeExecuteStep(t, f, tc, &calls, "first"),
				makeExecuteStep(t, f, tc, &calls, "poll"),
				makeExecuteStep(t, f, tc, &calls, "last"),
			)
			report, err := worker.Execute(t.Context(), "slot", f.now)
			assertExecuteOutcome(t, f, worker, tc, &calls, report, err)
		})
	}
}

func configureExecuteCase(t *testing.T, f *fixture, name string) {
	t.Helper()
	ctx := t.Context()
	g := f.deps.Governor
	var err error
	switch name {
	case "paused":
		err = g.Pause(ctx, "maintenance", "operator")
	case "overlap":
		_, err = f.deps.State.AcquireLease(ctx, "tick", "other", time.Minute, f.now)
	case "quota":
		f.cfg.WorstCase["requests"] = 90
	case "unstarted duplicate":
		_, err = g.Reserve(ctx, "slot", f.cfg.WorstCase)
	case "timeout":
		f.cfg.Deadline = 30 * time.Millisecond
	}
	if err != nil {
		t.Fatal(err)
	}
}

func makeExecuteStep(t *testing.T, f fixture, tc executeCase, calls *[]string, name string) step {
	t.Helper()
	return step{name, name == "poll", func(ctx context.Context, r *tick.Run) error {
		*calls = append(*calls, name)
		if _, ok := ctx.Deadline(); !ok || r.Remaining() <= 0 || r.Remaining() > f.cfg.Deadline {
			t.Error("missing time bound")
		}
		if (r.Mode == rg.Paused) != (tc.name == "paused") {
			t.Error(r.Mode)
		}
		var wg sync.WaitGroup
		for range 2 {
			wg.Go(func() { r.Counters.Add(tick.Counters{Requests: 1, BytesIn: 2, BytesOut: 3, Messages: 4, Items: 5}) })
		}
		wg.Wait()
		if name == "first" {
			if tc.name == "timeout" {
				<-ctx.Done()
				return nil
			}
			if tc.err != nil {
				return tc.err
			}
		}
		return nil
	}}
}

func assertExecuteOutcome(t *testing.T, f fixture, worker *tick.Tick, tc executeCase, calls *[]string, report tick.Report, err error) {
	t.Helper()
	if !errors.Is(err, tc.err) || report.Outcome != tc.outcome || !slices.Equal(*calls, tc.want) || len(report.Steps) != len(*calls) {
		t.Fatalf("%+v %v %v", report, err, *calls)
	}
	n := int64(2 * len(*calls))
	if report.Counters != (tick.Counters{Requests: n, BytesIn: 2 * n, BytesOut: 3 * n, Messages: 4 * n, Items: 5 * n}) {
		t.Fatal(report.Counters)
	}
	for i, s := range report.Steps {
		if s.Name != (*calls)[i] || s.Duration < 0 {
			t.Fatal(s)
		}
	}
	if tc.err != nil && !errors.Is(report.Steps[1].Error, tc.err) {
		t.Fatal(report.Steps)
	}
	assertExecuteAccounting(t, f, worker, tc, calls)
}

func assertExecuteAccounting(t *testing.T, f fixture, worker *tick.Tick, tc executeCase, calls *[]string) {
	t.Helper()
	ctx := t.Context()
	if tc.cost > 0 {
		res, err := f.deps.Reservations.Get(ctx, "slot")
		if err != nil || res.StartedAt == nil || res.State != rg.Committed || res.Actual["requests"] != tc.cost {
			t.Fatal(res, err)
		}
	}
	usage, err := f.deps.Governor.(*rg.Governor).GetUsage(ctx)
	if err != nil || usage.Used["requests"] != tc.cost+1 {
		t.Fatal(usage, err)
	}
	if tc.name == "normal" {
		again, err := worker.Execute(ctx, "slot", f.now)
		if err != nil || again.Outcome != "skipped_duplicate" || len(*calls) != 4 {
			t.Fatal(again, err, *calls)
		}
	}
	if tc.name != "overlap" {
		if _, err := f.deps.State.AcquireLease(ctx, "tick", "next", time.Minute, f.now); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDeadlineDuringMeasureSettlesAtWorstCase(t *testing.T) {
	f := setup(t)
	f.cfg.Deadline = 20 * time.Millisecond
	f.cfg.Measure = func(time.Duration, tick.Counters) rg.ResourceCost {
		time.Sleep(40 * time.Millisecond)
		return rg.ResourceCost{"requests": 2}
	}
	worker := tick.New(f.cfg, f.deps, step{"work", false, func(context.Context, *tick.Run) error { return nil }})
	report, err := worker.Execute(t.Context(), "slot", f.now)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("%+v %v", report, err)
	}
	res, err := f.deps.Reservations.Get(t.Context(), "slot")
	if err != nil || res.State != rg.Committed || res.Actual["requests"] != f.cfg.WorstCase["requests"] {
		t.Fatalf("committed %v want worst case %v: %v", res.Actual, f.cfg.WorstCase, err)
	}
}

func TestConcurrentExecute(t *testing.T) {
	for _, id := range []string{"same", "different"} {
		t.Run(id, func(t *testing.T) {
			assertConcurrentOverlap(t, id)
		})
	}
}

func assertConcurrentOverlap(t *testing.T, id string) {
	t.Helper()
	f := setup(t)
	var calls atomic.Int32
	entered, release := make(chan struct{}), make(chan struct{})
	worker := tick.New(f.cfg, f.deps, step{"ordinary", false, func(ctx context.Context, _ *tick.Run) error {
		if calls.Add(1) == 1 {
			close(entered)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-release:
			return nil
		}
	}})
	done := make(chan error, 1)
	go func() { _, err := worker.Execute(t.Context(), "same", f.now); done <- err }()
	select {
	case <-entered:
	case err := <-done:
		t.Fatalf("first tick never entered: %v", err)
	}
	report, err := worker.Execute(t.Context(), id, f.now)
	close(release)
	if first := <-done; first != nil || err != nil || report.Outcome != "skipped_overlap" || calls.Load() != 1 {
		t.Fatal(first, err, report, calls.Load())
	}
}

func TestControlIntegration(t *testing.T) {
	for _, tc := range []struct {
		name, outcome string
		mode          rg.OperatingMode
		err           error
	}{
		{"pause in poll", "skipped_paused", rg.Paused, nil},
		{"resume in poll", "completed", rg.Normal, nil},
		{"pause during work", "failed", rg.Paused, rg.ErrPaused},
		{"control error", "failed", rg.Normal, rg.ErrConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertControlIntegration(t, tc.name, tc.outcome, tc.mode, tc.err)
		})
	}
}

func assertControlIntegration(t *testing.T, name, outcome string, mode rg.OperatingMode, wantErr error) {
	t.Helper()
	f := setup(t)
	ctx := t.Context()
	c := control.New(control.Deps{Store: f.deps.State, Governor: f.deps.Governor, Notifier: &memory.Notifier{}, NoticeCost: rg.ResourceCost{"requests": 1}})
	f.deps.Control = c
	if name == "resume in poll" {
		if err := c.Pause(ctx, "maintenance", "operator"); err != nil {
			t.Fatal(err)
		}
	}
	poll := step{"poll", true, func(ctx context.Context, _ *tick.Run) error {
		switch name {
		case "pause in poll":
			return c.Pause(ctx, "stop", "operator")
		case "resume in poll":
			return c.Resume(ctx, "operator")
		case "control error":
			return rg.ErrConflict
		}
		return nil
	}}
	ordinary := step{"work", false, func(work context.Context, _ *tick.Run) error {
		switch name {
		case "pause during work":
			if err := c.Pause(ctx, "stop", "operator"); err != nil {
				return err
			}
			if !errors.Is(context.Cause(work), rg.ErrPaused) {
				t.Error("active work was not cancelled")
			}
		case "resume in poll":
		default:
			t.Error("unexpected ordinary step")
		}
		return nil
	}}
	report, err := tick.New(f.cfg, f.deps, poll, ordinary).Execute(ctx, "slot", f.now)
	if !errors.Is(err, wantErr) || report.Outcome != outcome || report.Mode != mode {
		t.Fatal(report, err)
	}
}

func TestMissingSnapshotStillRunsControlSteps(t *testing.T) {
	f := setup(t)
	clock := memory.FixedClock{Time: f.now}
	store := memstore.New()
	g, err := rg.New(store, clock.Now, rg.Policy{RequireSnapshot: true, Limits: []rg.Limit{{Resource: "requests", Period: "month", Class: "billing", Limit: 100}}})
	if err != nil {
		t.Fatal(err)
	}
	f.deps.Governor, f.deps.Reservations = g, store
	var calls []string
	record := func(name string) func(context.Context, *tick.Run) error {
		return func(context.Context, *tick.Run) error { calls = append(calls, name); return nil }
	}
	worker := tick.New(f.cfg, f.deps, step{name: "poll", control: true, run: record("poll")}, step{name: "work", run: record("work")})
	report, err := worker.Execute(t.Context(), "slot", f.now)
	if err != nil || report.Outcome != "skipped_paused" || !slices.Equal(calls, []string{"poll"}) {
		t.Fatalf("outcome %q, calls %v, err %v", report.Outcome, calls, err)
	}
}

func TestRunSpent(t *testing.T) {
	for _, tc := range []struct {
		name  string
		spent func() bool
		want  bool
	}{
		{"unset", nil, false},
		{"capacity left", func() bool { return false }, false},
		{"spent", func() bool { return true }, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t)
			f.cfg.Spent = tc.spent
			var got []bool
			observe := func(_ context.Context, r *tick.Run) error {
				got = append(got, r.Spent())
				return nil
			}
			report, err := tick.New(f.cfg, f.deps, step{"first", false, observe}, step{"last", false, observe}).Execute(t.Context(), "slot", f.now)
			if err != nil || report.Outcome != "completed" || !slices.Equal(got, []bool{tc.want, tc.want}) {
				t.Fatalf("report = %+v, err = %v, spent = %v", report, err, got)
			}
		})
	}
}
