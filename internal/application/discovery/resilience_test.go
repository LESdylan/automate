package discovery_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/application/discovery"
	"github.com/LESdylan/automate/internal/application/tick"
	"github.com/LESdylan/automate/internal/domain/events"
	"github.com/LESdylan/automate/internal/domain/jobs"
	"github.com/LESdylan/automate/internal/domain/sources"
	"github.com/LESdylan/automate/internal/infrastructure/httpfetch"
	"github.com/LESdylan/automate/internal/infrastructure/memory"
	"github.com/LESdylan/automate/internal/infrastructure/providers/fetcherr"
	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
	"github.com/LESdylan/automate/pkg/resourcegovernor/memstore"
)

type timeoutProvider struct{ calls int }

func (p *timeoutProvider) Fetch(_ context.Context, _ sources.Source, cache sources.CacheState) ([]jobs.Posting, sources.CacheState, bool, app.FetchStats, error) {
	p.calls++
	return nil, cache, false, app.FetchStats{}, &fetcherr.Error{Provider: "greenhouse", Kind: httpfetch.Canceled, Err: context.DeadlineExceeded}
}

type delayedProvider struct {
	delay    time.Duration
	postings []jobs.Posting
	calls    int
	granted  time.Duration
}

func (p *delayedProvider) Fetch(ctx context.Context, _ sources.Source, cache sources.CacheState) ([]jobs.Posting, sources.CacheState, bool, app.FetchStats, error) {
	p.calls++
	deadline, ok := ctx.Deadline()
	if ok {
		p.granted = time.Until(deadline)
	}
	if ok && p.granted >= p.delay {
		return p.postings, sources.CacheState{SnapshotHash: ptr("snapshot")}, false, app.FetchStats{}, nil
	}
	<-ctx.Done()
	return nil, cache, false, app.FetchStats{}, &fetcherr.Error{Provider: "greenhouse", Kind: httpfetch.Canceled, Err: ctx.Err()}
}

type probeStep struct{ ran bool }

func (p *probeStep) Name() string { return "probe" }

func (p *probeStep) Control() bool { return false }

func (p *probeStep) Run(context.Context, *tick.Run) error {
	p.ran = true
	return nil
}

func runTick(t *testing.T, f fixture, deadline time.Duration, steps ...tick.Step) tick.Report {
	t.Helper()
	clock := memory.FixedClock{Time: f.now}
	ledger := memstore.New()
	governor, err := rg.New(ledger, clock.Now, rg.Policy{Limits: []rg.Limit{{Resource: "requests", Period: "day", Limit: 100}}})
	if err != nil {
		t.Fatal(err)
	}
	cfg := tick.Config{
		Deadline:    deadline,
		LeaseName:   "tick",
		LeaseTTL:    time.Minute,
		WorstCase:   rg.ResourceCost{"requests": 10},
		ControlCost: rg.ResourceCost{"requests": 1},
		Measure:     func(time.Duration, tick.Counters) rg.ResourceCost { return rg.ResourceCost{"requests": 1} },
	}
	deps := tick.Deps{Governor: governor, State: f.store, Reservations: ledger}
	report, err := tick.New(cfg, deps, steps...).Execute(t.Context(), "slot", f.now)
	if err != nil {
		t.Fatalf("tick ended with %v (%s)", err, report.Outcome)
	}
	return report
}

type eventFailStore struct {
	*guardedStore
	kind events.Type
	err  error
}

func (s *eventFailStore) AppendEvent(ctx context.Context, e events.Envelope) error {
	if e.Type == s.kind {
		return s.err
	}
	return s.guardedStore.AppendEvent(ctx, e)
}

func TestBaselineReopenInterruptionStaysSilent(t *testing.T) {
	provider := &fakeProvider{postings: []jobs.Posting{notifyPosting("1", "https://jobs.example/1")}}
	log := newCallLog()
	f := guardedFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, log)
	src := seedSource(t, f.store, sources.Greenhouse, "a", false)
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	provider.postings = nil
	redue(t, f.store, src.SourceID, f.now)
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	provider.postings = []jobs.Posting{notifyPosting("1", "https://jobs.example/1")}
	redue(t, f.store, src.SourceID, f.now)
	log.hook = func(method string, _ int) error {
		if method == "GetMatchByJob" {
			return errInterrupted
		}
		return nil
	}
	if err := runStep(t, f); !errors.Is(err, errInterrupted) {
		t.Fatalf("expected interruption, got %v", err)
	}
	if member := membership(t, f.store, src.SourceID, "1"); !member.Silent || !member.PendingMatch {
		t.Fatalf("interrupted reopen lost its silence: %+v", member)
	}
	log.hook = nil
	redue(t, f.store, src.SourceID, f.now)
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	if member := membership(t, f.store, src.SourceID, "1"); !member.Silent || member.PendingMatch {
		t.Fatalf("recovered reopen: %+v", member)
	}
	if got := outboxCount(t, f.store, f.now); got != 0 {
		t.Fatalf("reopened baseline notified: %d", got)
	}
}

func TestClosingInterruptionThenUnchangedPostingReactivates(t *testing.T) {
	provider := &fakeProvider{postings: []jobs.Posting{notifyPosting("1", "https://jobs.example/1")}}
	log := newCallLog()
	f := guardedFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, log)
	src := seedSource(t, f.store, sources.Greenhouse, "a", true)
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	jobID := jobs.NewID(src.SourceID, "1")
	provider.postings = nil
	redue(t, f.store, src.SourceID, f.now)
	log.hook = func(method string, _ int) error {
		if method == "AppendEvent" {
			return errInterrupted
		}
		return nil
	}
	if err := runStep(t, f); !errors.Is(err, errInterrupted) {
		t.Fatalf("expected interruption, got %v", err)
	}
	if job, err := f.store.GetJob(t.Context(), jobID); err != nil || job.Status != jobs.Expired {
		t.Fatalf("job not expired before the close completed: %+v %v", job, err)
	}
	if member := membership(t, f.store, src.SourceID, "1"); member.State != "active" {
		t.Fatalf("membership closed before the close completed: %+v", member)
	}
	log.hook = nil
	provider.postings = []jobs.Posting{notifyPosting("1", "https://jobs.example/1")}
	redue(t, f.store, src.SourceID, f.now)
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	job, err := f.store.GetJob(t.Context(), jobID)
	if err != nil || job.Status != jobs.Active || job.ExpiredAt != nil {
		t.Fatalf("live vacancy stayed expired: %+v %v", job, err)
	}
	if member := membership(t, f.store, src.SourceID, "1"); member.State != "active" {
		t.Fatalf("membership not active: %+v", member)
	}
	if got := jobEventCount(t, f.store, events.JobUpdated, jobID); got != 1 {
		t.Fatalf("reactivation updated events: %d", got)
	}
	if got := outboxCount(t, f.store, f.now); got != 1 {
		t.Fatalf("reactivation notified again: %d", got)
	}
	if storedSource(t, f.store, src.SourceID).SyncPending {
		t.Fatal("recovered sync still pending")
	}
}

func TestAliasReopenInterruptionReplaysUpdated(t *testing.T) {
	shared := "https://jobs.example/1"
	owner := &fakeProvider{postings: []jobs.Posting{notifyPosting("1", shared)}}
	alias := &fakeProvider{postings: []jobs.Posting{notifyPosting("9", shared)}}
	log := newCallLog()
	f := guardedFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: owner, sources.Lever: alias}, log)
	a := seedSource(t, f.store, sources.Greenhouse, "a", true)
	b := seedSource(t, f.store, sources.Lever, "b", true)
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	jobID := jobs.NewID(a.SourceID, "1")
	owner.postings = nil
	alias.postings = nil
	redue(t, f.store, a.SourceID, f.now)
	redue(t, f.store, b.SourceID, f.now)
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	alias.postings = []jobs.Posting{notifyPosting("9", shared)}
	redue(t, f.store, b.SourceID, f.now)
	log.hook = func(method string, _ int) error {
		if method == "PutMembership" {
			return errInterrupted
		}
		return nil
	}
	if err := runStep(t, f); !errors.Is(err, errInterrupted) {
		t.Fatalf("expected interruption, got %v", err)
	}
	if job, err := f.store.GetJob(t.Context(), jobID); err != nil || job.Status != jobs.Active {
		t.Fatalf("job not reactivated before the interruption: %+v %v", job, err)
	}
	log.hook = nil
	redue(t, f.store, b.SourceID, f.now)
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	if member := membership(t, f.store, b.SourceID, "9"); member.State != "active" {
		t.Fatalf("alias membership not reopened: %+v", member)
	}
	if got := jobEventCount(t, f.store, events.JobUpdated, jobID); got != 1 {
		t.Fatalf("alias reopen updated events: %d", got)
	}
	if got := outboxCount(t, f.store, f.now); got != 1 {
		t.Fatalf("notifications: %d", got)
	}
}

func TestProviderTimeoutFailsSourceAndContinues(t *testing.T) {
	slow := &timeoutProvider{}
	ok := &fakeProvider{postings: []jobs.Posting{notifyPosting("1", "https://jobs.example/1")}}
	f := newFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: slow, sources.Lever: ok}, notifyProfile(), notifyPrefs())
	bad := seedSource(t, f.store, sources.Greenhouse, "a", true)
	good := seedSource(t, f.store, sources.Lever, "b", true)
	if err := runStep(t, f); err != nil {
		t.Fatalf("provider timeout ended the step: %v", err)
	}
	failed := storedSource(t, f.store, bad.SourceID)
	if failed.FailureCount != 1 || failed.State != sources.Backoff {
		t.Fatalf("timed-out source not backed off: %+v", failed)
	}
	if failed.NextScheduledAt == nil || !failed.NextScheduledAt.After(f.now) {
		t.Fatalf("timed-out source not rescheduled: %+v", failed)
	}
	if got := eventCount(t, f.store, events.SourceFailed); got != 1 {
		t.Fatalf("source.failed events: %d", got)
	}
	if len(memberJobIDs(t, f.store, good.SourceID)) != 1 {
		t.Fatal("next source not processed")
	}
}

func TestFetchBudgetBoundsTheWholeFetch(t *testing.T) {
	for _, tc := range []struct {
		name        string
		delay       time.Duration
		fetchBudget time.Duration
		wantBudget  time.Duration
		wantSynced  bool
	}{
		{"slow board inside the fetch budget", 3 * time.Second, 0, 5 * time.Second, true},
		{"hanging board cut at the fetch budget", time.Hour, 20 * time.Millisecond, 20 * time.Millisecond, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertFetchBudgetOutcome(t, tc.delay, tc.fetchBudget, tc.wantBudget, tc.wantSynced)
		})
	}
}

func assertFetchBudgetOutcome(t *testing.T, delay, fetchBudget, wantBudget time.Duration, wantSynced bool) {
	t.Helper()
	slow := &delayedProvider{delay: delay, postings: []jobs.Posting{notifyPosting("1", "https://jobs.example/1")}}
	ok := &fakeProvider{postings: []jobs.Posting{notifyPosting("2", "https://jobs.example/2")}}
	f := newFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: slow, sources.Lever: ok}, notifyProfile(), notifyPrefs())
	bad := seedSource(t, f.store, sources.Greenhouse, "a", true)
	good := seedSource(t, f.store, sources.Lever, "b", true)
	f.cfg.SourceBudget = 2 * time.Second
	f.cfg.FetchBudget = fetchBudget
	runTick(t, f, 12*time.Second, discovery.New(f.deps, f.cfg))
	if slow.calls != 1 {
		t.Fatalf("slow source fetched %d times", slow.calls)
	}
	if slow.granted > wantBudget || slow.granted < wantBudget-100*time.Millisecond {
		t.Fatalf("fetch budget %s, want %s", slow.granted, wantBudget)
	}
	if len(memberJobIDs(t, f.store, good.SourceID)) != 1 {
		t.Fatal("next source starved by the slow board")
	}
	assertFetchBudgetSourceState(t, f, bad.SourceID, wantSynced)
}

func assertFetchBudgetSourceState(t *testing.T, f fixture, sourceID string, wantSynced bool) {
	t.Helper()
	stored := storedSource(t, f.store, sourceID)
	if wantSynced {
		if stored.FailureCount != 0 || stored.State != sources.Active {
			t.Fatalf("healthy board backed off: %+v", stored)
		}
		if len(memberJobIDs(t, f.store, sourceID)) != 1 {
			t.Fatal("slow board not synced")
		}
		if got := eventCount(t, f.store, events.SourceFailed); got != 0 {
			t.Fatalf("source.failed events: %d", got)
		}
		return
	}
	if stored.FailureCount != 1 || stored.State != sources.Backoff {
		t.Fatalf("hanging source not backed off: %+v", stored)
	}
	if stored.NextScheduledAt == nil || !stored.NextScheduledAt.After(f.now) {
		t.Fatalf("hanging source not rescheduled: %+v", stored)
	}
	if got := sourceFailureKind(t, f.store, sourceID); got != string(httpfetch.Canceled) {
		t.Fatalf("failure kind: %q", got)
	}
}

func TestRunRemainingCapsFetchBudget(t *testing.T) {
	for _, tc := range []struct {
		name     string
		deadline time.Duration
		want     time.Duration
	}{
		{"margin reserved", 2 * time.Second, time.Second},
		{"margin larger than the run", 500 * time.Millisecond, 500 * time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			slow := &delayedProvider{delay: 100 * time.Millisecond, postings: []jobs.Posting{notifyPosting("1", "https://jobs.example/1")}}
			f := newFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: slow}, notifyProfile(), notifyPrefs())
			src := seedSource(t, f.store, sources.Greenhouse, "a", true)
			runTick(t, f, tc.deadline, discovery.New(f.deps, f.cfg))
			if slow.granted > tc.want || slow.granted < tc.want-250*time.Millisecond {
				t.Fatalf("fetch budget %s, want at most %s", slow.granted, tc.want)
			}
			if storedSource(t, f.store, src.SourceID).FailureCount != 0 {
				t.Fatal("board cut by the run remaining")
			}
			if len(memberJobIDs(t, f.store, src.SourceID)) != 1 {
				t.Fatal("board not synced")
			}
		})
	}
}

func TestPendingSyncBacksOffAcrossRuns(t *testing.T) {
	provider := &fakeProvider{postings: []jobs.Posting{notifyPosting("1", "https://jobs.example/1")}}
	log := newCallLog()
	f := guardedFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, log)
	src := seedSource(t, f.store, sources.Greenhouse, "a", true)
	log.hook = func(method string, _ int) error {
		if method == "ApplyDelta" {
			return app.ErrConflict
		}
		return nil
	}
	var gaps []time.Duration
	for range 3 {
		if err := runStep(t, f); err != nil {
			t.Fatal(err)
		}
		s := storedSource(t, f.store, src.SourceID)
		if !s.SyncPending {
			t.Fatalf("conflict skip finalised the sync: %+v", s)
		}
		if s.LastAttemptedAt == nil || s.NextScheduledAt == nil {
			t.Fatalf("pending sync not stamped or scheduled: %+v", s)
		}
		gaps = append(gaps, s.NextScheduledAt.Sub(*s.LastAttemptedAt))
		redue(t, f.store, src.SourceID, f.now)
	}
	for i := 1; i < len(gaps); i++ {
		if gaps[i] <= gaps[i-1] {
			t.Fatalf("pending retry gaps did not grow: %v", gaps)
		}
	}
}

type deltaFaultStore struct {
	*guardedStore
	armed     bool
	reloadErr error
	retryErr  error
	deltas    int
}

func (s *deltaFaultStore) ApplyDelta(ctx context.Context, d app.JobDelta) error {
	s.deltas++
	switch s.deltas {
	case 1:
		s.armed = true
		return app.ErrConflict
	case 2:
		s.armed = false
		if s.retryErr != nil {
			return s.retryErr
		}
	}
	return s.guardedStore.ApplyDelta(ctx, d)
}

func (s *deltaFaultStore) GetJob(ctx context.Context, id string) (jobs.Job, error) {
	if s.armed && s.reloadErr != nil {
		s.armed = false
		return jobs.Job{}, s.reloadErr
	}
	return s.guardedStore.GetJob(ctx, id)
}

func TestDeltaRetryErrorOnlyConflictsSkip(t *testing.T) {
	throttled := errors.New("throttled")
	for _, tc := range []struct {
		name        string
		reloadErr   error
		retryErr    error
		wantFailure bool
	}{
		{"reload throttled", throttled, nil, true},
		{"retry throttled", nil, throttled, true},
		{"retry conflict", nil, app.ErrConflict, false},
		{"reload missing job", app.ErrNotFound, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertDeltaRetryOutcome(t, tc.reloadErr, tc.retryErr, tc.wantFailure)
		})
	}
}

func assertDeltaRetryOutcome(t *testing.T, reloadErr, retryErr error, wantFailure bool) {
	t.Helper()
	badProvider := &fakeProvider{postings: []jobs.Posting{notifyPosting("1", "https://jobs.example/1")}}
	goodProvider := &fakeProvider{postings: []jobs.Posting{notifyPosting("2", "https://jobs.example/2")}}
	f := guardedFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: badProvider, sources.Lever: goodProvider}, newCallLog())
	bad := seedSource(t, f.store, sources.Greenhouse, "a", true)
	good := seedSource(t, f.store, sources.Lever, "b", true)
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	changed := notifyPosting("1", "https://jobs.example/1")
	changed.Description = ptr("Build different things.")
	badProvider.postings = []jobs.Posting{changed}
	goodProvider.postings = []jobs.Posting{notifyPosting("2", "https://jobs.example/2"), notifyPosting("3", "https://jobs.example/3")}
	redue(t, f.store, bad.SourceID, f.now)
	redue(t, f.store, good.SourceID, f.now)
	f.deps.Jobs = &deltaFaultStore{guardedStore: f.deps.Jobs.(*guardedStore), reloadErr: reloadErr, retryErr: retryErr}
	if err := runStep(t, f); err != nil {
		t.Fatalf("delta retry error ended the step: %v", err)
	}
	assertDeltaRetrySourceState(t, f, bad.SourceID, wantFailure)
	if len(memberJobIDs(t, f.store, good.SourceID)) != 2 {
		t.Fatal("later source not processed")
	}
}

func assertDeltaRetrySourceState(t *testing.T, f fixture, sourceID string, wantFailure bool) {
	t.Helper()
	if wantFailure {
		failed := storedSource(t, f.store, sourceID)
		if failed.FailureCount != 1 || failed.State != sources.Backoff {
			t.Fatalf("storage error not recorded as a source failure: %+v", failed)
		}
		if got := sourceFailureKind(t, f.store, sourceID); got != "storage" {
			t.Fatalf("failure kind: %q", got)
		}
		return
	}
	if got := eventCount(t, f.store, events.SourceFailed); got != 0 {
		t.Fatalf("skip recorded as a source failure: %d", got)
	}
	if !storedSource(t, f.store, sourceID).SyncPending {
		t.Fatal("skip finalised the sync")
	}
}

func TestAbsentPendingMemberSkipDoesNotFailSource(t *testing.T) {
	provider := &fakeProvider{postings: []jobs.Posting{notifyPosting("1", "https://jobs.example/1")}}
	log := newCallLog()
	f := guardedFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, log)
	src := seedSource(t, f.store, sources.Greenhouse, "a", true)
	log.hook = func(method string, call int) error {
		if method == "Enqueue" && call <= 4 {
			return app.ErrConflict
		}
		return nil
	}
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	if !membership(t, f.store, src.SourceID, "1").PendingMatch {
		t.Fatal("conflicting intent did not leave the member pending")
	}
	provider.postings = []jobs.Posting{notifyPosting("2", "https://jobs.example/2")}
	redue(t, f.store, src.SourceID, f.now)
	if err := runStep(t, f); err != nil {
		t.Fatalf("absent pending member skip ended the step: %v", err)
	}
	if got := eventCount(t, f.store, events.SourceFailed); got != 0 {
		t.Fatalf("skip recorded as a source failure: %d", got)
	}
	if got := len(memberJobIDs(t, f.store, src.SourceID)); got != 2 {
		t.Fatalf("postings of the board not applied: %d", got)
	}
	if got := outboxCountForJob(t, f.store, f.now, jobs.NewID(src.SourceID, "2")); got != 1 {
		t.Fatalf("new posting not notified: %d", got)
	}
	if !storedSource(t, f.store, src.SourceID).SyncPending {
		t.Fatal("skip finalised the sync")
	}
}

func TestUnreportedSourceFailureDoesNotEndTheStep(t *testing.T) {
	first := &fakeProvider{err: &fetcherr.Error{Provider: "greenhouse", Kind: httpfetch.Transient, Err: errors.New("boom")}}
	second := &fakeProvider{err: &fetcherr.Error{Provider: "lever", Kind: httpfetch.Transient, Err: errors.New("boom")}}
	log := newCallLog()
	f := guardedFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: first, sources.Lever: second}, log)
	a := seedSource(t, f.store, sources.Greenhouse, "a", true)
	b := seedSource(t, f.store, sources.Lever, "b", true)
	f.deps.Events = &eventFailStore{guardedStore: f.deps.Events.(*guardedStore), kind: events.SourceFailed, err: errors.New("event store down")}
	step := discovery.New(f.deps, f.cfg)
	probe := &probeStep{}
	runTick(t, f, 12*time.Second, step, probe)
	if !probe.ran {
		t.Fatal("dropped source.failed stopped the steps after discovery")
	}
	if got := step.Result().UnreportedFailures; got != 2 {
		t.Fatalf("unreported failures: %d", got)
	}
	for _, id := range []string{a.SourceID, b.SourceID} {
		s := storedSource(t, f.store, id)
		if s.FailureCount != 1 || s.State != sources.Backoff {
			t.Fatalf("source %s not backed off: %+v", id, s)
		}
	}
}

func TestSkippedAbsentMemberIsNotClosedInTheSameRun(t *testing.T) {
	for _, tc := range []struct {
		name   string
		method string
		err    error
	}{
		{"conflict", "Enqueue", app.ErrConflict},
		{"job not found", "GetJob", app.ErrNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertSkippedAbsentMemberNotClosed(t, tc.method, tc.err)
		})
	}
}

func assertSkippedAbsentMemberNotClosed(t *testing.T, faultMethod string, faultErr error) {
	t.Helper()
	provider := &fakeProvider{postings: []jobs.Posting{notifyPosting("1", "https://jobs.example/1")}}
	log := newCallLog()
	f := guardedFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, log)
	src := seedSource(t, f.store, sources.Greenhouse, "a", true)
	jobID := jobs.NewID(src.SourceID, "1")
	log.hook = func(method string, _ int) error {
		if method == "GetMatchByJob" {
			return errInterrupted
		}
		return nil
	}
	if err := runStep(t, f); !errors.Is(err, errInterrupted) {
		t.Fatalf("expected interruption, got %v", err)
	}
	provider.postings = nil
	redue(t, f.store, src.SourceID, f.now)
	log.hook = func(method string, _ int) error {
		if method == faultMethod {
			return faultErr
		}
		return nil
	}
	if err := runStep(t, f); err != nil {
		t.Fatalf("skipped absent member ended the step: %v", err)
	}
	if member := membership(t, f.store, src.SourceID, "1"); member.State != "active" {
		t.Fatalf("skipped member closed in the same run: %+v", member)
	}
	if job, err := f.store.GetJob(t.Context(), jobID); err != nil || job.Status != jobs.Active {
		t.Fatalf("skipped member's job expired: %+v %v", job, err)
	}
	if got := eventCount(t, f.store, events.JobExpired); got != 0 {
		t.Fatalf("expired events: %d", got)
	}
	log.hook = nil
	redue(t, f.store, src.SourceID, f.now)
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	if member := membership(t, f.store, src.SourceID, "1"); member.State != "expired" {
		t.Fatalf("member not closed on the next run: %+v", member)
	}
}

func TestStoreTimeoutIsSourceFailure(t *testing.T) {
	badProvider := &fakeProvider{postings: []jobs.Posting{notifyPosting("1", "https://jobs.example/1")}}
	goodProvider := &fakeProvider{postings: []jobs.Posting{notifyPosting("2", "https://jobs.example/2")}}
	log := newCallLog()
	f := guardedFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: badProvider, sources.Lever: goodProvider}, log)
	bad := seedSource(t, f.store, sources.Greenhouse, "a", true)
	good := seedSource(t, f.store, sources.Lever, "b", true)
	log.hook = func(method string, _ int) error {
		if method == "ListMemberships("+bad.SourceID+")" {
			return fmt.Errorf("store timeout: %w", context.DeadlineExceeded)
		}
		return nil
	}
	if err := runStep(t, f); err != nil {
		t.Fatalf("store timeout ended the step: %v", err)
	}
	failed := storedSource(t, f.store, bad.SourceID)
	if failed.FailureCount != 1 || failed.State != sources.Backoff {
		t.Fatalf("store timeout not recorded as a source failure: %+v", failed)
	}
	if got := sourceFailureKind(t, f.store, bad.SourceID); got != "storage" {
		t.Fatalf("failure kind: %q", got)
	}
	if len(memberJobIDs(t, f.store, good.SourceID)) != 1 {
		t.Fatal("later source not processed")
	}
}
