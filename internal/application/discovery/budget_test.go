package discovery_test

import (
	"context"
	"fmt"
	"strconv"
	"testing"
	"time"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/application/discovery"
	"github.com/LESdylan/automate/internal/application/tick"
	"github.com/LESdylan/automate/internal/domain/events"
	"github.com/LESdylan/automate/internal/domain/jobs"
	"github.com/LESdylan/automate/internal/domain/sources"
	"github.com/LESdylan/automate/internal/infrastructure/memory"
	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
	"github.com/LESdylan/automate/pkg/resourcegovernor/memstore"
)

type lastStep struct{ runs int }

func (*lastStep) Name() string  { return "last" }
func (*lastStep) Control() bool { return false }
func (l *lastStep) Run(context.Context, *tick.Run) error {
	l.runs++
	return nil
}

func (f fixture) runWithBudget(t *testing.T, method string, allowed int) *callLog {
	t.Helper()
	log := newCallLog()
	guarded := &guardedStore{Store: f.store, log: log}
	f.deps.Jobs = guarded
	ledger := memstore.New()
	clock := memory.FixedClock{Time: f.now}
	governor, err := rg.New(ledger, clock.Now, rg.Policy{Limits: []rg.Limit{{Resource: "ticks", Period: "day", Limit: 100}}})
	if err != nil {
		t.Fatal(err)
	}
	cost := rg.ResourceCost{"ticks": 1}
	last := &lastStep{}
	worker := tick.New(tick.Config{
		Deadline: 10 * time.Second, LeaseName: "tick", LeaseTTL: time.Minute, WorstCase: cost, ControlCost: rg.ResourceCost{"ticks": 0},
		Measure: func(time.Duration, tick.Counters) rg.ResourceCost { return cost },
		Spent:   func() bool { return log.count(method) >= allowed },
	}, tick.Deps{Governor: governor, State: f.store, Reservations: ledger}, discovery.New(f.deps, f.cfg), last)
	report, err := worker.Execute(t.Context(), "slot", f.now)
	if err != nil || report.Outcome != "completed" || last.runs != 1 {
		t.Fatalf("report = %+v, err = %v, later steps = %d", report, err, last.runs)
	}
	reservation, err := ledger.Get(t.Context(), "slot")
	if err != nil || reservation.State != rg.Committed {
		t.Fatalf("reservation = %+v, err = %v", reservation, err)
	}
	lease, err := f.store.AcquireLease(t.Context(), "tick", "next", time.Minute, f.now)
	if err != nil {
		t.Fatalf("lease not released: %v", err)
	}
	if err := f.store.ReleaseLease(t.Context(), lease); err != nil {
		t.Fatal(err)
	}
	return log
}

func numberedPostings(n int) []jobs.Posting {
	postings := make([]jobs.Posting, n)
	for i := range postings {
		id := strconv.Itoa(i + 1)
		postings[i] = notifyPosting(id, "https://jobs.example/"+id)
		postings[i].Title = ptr("Engineer " + id)
	}
	return postings
}

func assertSuspended(t *testing.T, f fixture, before sources.Source, members int) {
	t.Helper()
	got := storedSource(t, f.store, before.SourceID)
	if stored := len(memberJobIDs(t, f.store, before.SourceID)); stored != members {
		t.Fatalf("memberships = %d, want %d", stored, members)
	}
	if got.BaselineComplete != before.BaselineComplete || got.SyncPending || got.Cache.SnapshotHash != nil || got.Cache.Pages != nil {
		t.Fatalf("suspended sync looks complete or interrupted: %+v", got)
	}
	if got.FailureCount != before.FailureCount || got.State != before.State || got.Reliability != nil || got.LastSuccessfulAt != nil || got.LastAttemptedAt != nil {
		t.Fatalf("suspension moved the health record: %+v", got)
	}
	if got.NextScheduledAt == nil || got.NextScheduledAt.After(f.now) {
		t.Fatalf("not due at once: %v", got.NextScheduledAt)
	}
}

func assertBaselined(t *testing.T, f fixture, id string) {
	t.Helper()
	done := storedSource(t, f.store, id)
	if !done.BaselineComplete || done.SyncPending || done.FailureCount != 0 || done.Cache.SnapshotHash == nil {
		t.Fatalf("baseline not completed: %+v", done)
	}
	if got := outboxCount(t, f.store, f.now); got != 0 {
		t.Fatalf("baseline queued %d notices", got)
	}
}

func TestSpentRunSuspendsTheSync(t *testing.T) {
	for _, tc := range []struct {
		name     string
		failures int64
		state    sources.State
	}{
		{"healthy", 0, sources.Active},
		{"backing off", 2, sources.Backoff},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider := &fakeProvider{postings: numberedPostings(5)}
			f := newFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, notifyProfile(), notifyPrefs())
			src := seedSource(t, f.store, sources.Greenhouse, "a", false)
			src = storedSource(t, f.store, src.SourceID)
			src.FailureCount, src.State = tc.failures, tc.state
			if err := f.store.PutSource(t.Context(), src, src.Version); err != nil {
				t.Fatal(err)
			}
			for _, members := range []int{2, 4} {
				log := f.runWithBudget(t, "ApplyDelta", 2)
				assertSuspended(t, f, src, members)
				if reads := log.count("GetJob"); reads != 0 {
					t.Fatalf("a continuation read %d stored jobs, want 0", reads)
				}
			}
			f.runWithBudget(t, "ApplyDelta", 2)
			assertBaselined(t, f, src.SourceID)
		})
	}
}

func TestSpentRunSplitsNewPostingsOnABaselinedBoard(t *testing.T) {
	provider := &fakeProvider{postings: numberedPostings(5)}
	f := newFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, notifyProfile(), notifyPrefs())
	src := seedSource(t, f.store, sources.Greenhouse, "a", false)
	f.run(t, rg.Normal)
	assertBaselined(t, f, src.SourceID)
	provider.postings = numberedPostings(8)
	redue(t, f.store, src.SourceID, f.now)
	for i, want := range []int{2, 3} {
		f.runWithBudget(t, "ApplyDelta", 2)
		got := storedSource(t, f.store, src.SourceID)
		if queued := outboxCount(t, f.store, f.now); queued != want || !got.BaselineComplete || got.SyncPending || (got.Cache.SnapshotHash != nil) != (want == 3) {
			t.Fatalf("run %d: queued = %d, want %d, source = %+v", i+1, queued, want, got)
		}
	}
}

func TestEveryRunAppliesOnePostingPerStartedSource(t *testing.T) {
	provider := &fakeProvider{postings: numberedPostings(3)}
	f := newFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, notifyProfile(), notifyPrefs())
	src := seedSource(t, f.store, sources.Greenhouse, "a", false)
	for _, members := range []int{1, 2} {
		f.runWithBudget(t, "ListMemberships("+src.SourceID+")", 1)
		assertSuspended(t, f, src, members)
	}
	f.runWithBudget(t, "ListMemberships("+src.SourceID+")", 1)
	assertBaselined(t, f, src.SourceID)
}

func twoSources(t *testing.T, interrupted bool) (fixture, sources.Source, sources.Source) {
	t.Helper()
	ahead, behind := &fakeProvider{postings: numberedPostings(1)}, &fakeProvider{postings: lastPostings(4)}
	f := newFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: ahead, sources.Lever: behind}, notifyProfile(), notifyPrefs())
	first := seedSource(t, f.store, sources.Greenhouse, "a", false)
	if interrupted {
		seedSource(t, f.store, sources.Lever, "b", false)
	}
	f.run(t, rg.Normal)
	if !interrupted {
		seedSource(t, f.store, sources.Lever, "b", false)
	}
	second := storedSource(t, f.store, "lever:b")
	second.Priority, second.BaselineComplete, second.SyncPending = sources.Medium, false, interrupted
	if err := f.store.PutSource(t.Context(), second, second.Version); err != nil {
		t.Fatal(err)
	}
	behind.postings = lastPostings(6)
	redue(t, f.store, second.SourceID, f.now)
	return f, first, second
}

func lastPostings(n int) []jobs.Posting {
	return numberedPostings(n + 1)[1:]
}

func TestUnchangedSourceAheadCannotStallTheNext(t *testing.T) {
	for _, tc := range []struct {
		name        string
		method      string
		interrupted bool
		runs        int
	}{
		{"clean", "ApplyDelta", false, 3},
		{"interrupted", "GetJob", true, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, first, second := twoSources(t, tc.interrupted)
			for run := 1; run <= tc.runs; run++ {
				redue(t, f.store, first.SourceID, f.now)
				f.runWithBudget(t, tc.method, 2)
				if got := storedSource(t, f.store, second.SourceID); got.BaselineComplete != (run == tc.runs) {
					t.Fatalf("run %d of %d: %+v", run, tc.runs, got)
				}
			}
			assertBaselined(t, f, second.SourceID)
		})
	}
}

func TestSpentRunStartsNoFurtherSource(t *testing.T) {
	first, second := &fakeProvider{postings: numberedPostings(3)}, &fakeProvider{postings: numberedPostings(1)}
	f := newFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: first, sources.Lever: second}, notifyProfile(), notifyPrefs())
	seedSource(t, f.store, sources.Greenhouse, "a", false)
	seedSource(t, f.store, sources.Lever, "b", false)
	f.runWithBudget(t, "ApplyDelta", 2)
	if first.calls != 1 || second.calls != 0 {
		t.Fatalf("fetches = %d and %d, want 1 and 0", first.calls, second.calls)
	}
}

func TestSpentRunSuspendsClosures(t *testing.T) {
	provider := &fakeProvider{postings: numberedPostings(5)}
	f := newFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, notifyProfile(), notifyPrefs())
	src := seedSource(t, f.store, sources.Greenhouse, "a", false)
	f.run(t, rg.Normal)
	provider.postings = nil
	redue(t, f.store, src.SourceID, f.now)
	for i, want := range []int{2, 4, 5} {
		f.runWithBudget(t, "PutJob", 2)
		page, err := f.store.ListMemberships(t.Context(), src.SourceID, 100, "")
		if err != nil {
			t.Fatal(err)
		}
		closed := 0
		for _, member := range page.Items {
			if member.State == "expired" {
				closed++
			}
		}
		got := storedSource(t, f.store, src.SourceID)
		if closed != want || got.SyncPending || (got.Cache.SnapshotHash != nil) != (want == 5) {
			t.Fatalf("run %d: closed = %d, want %d, source = %+v", i+1, closed, want, got)
		}
	}
}

func assertRepaired(t *testing.T, f fixture, sourceID, jobID string, want bool) {
	t.Helper()
	job, err := f.store.GetJob(t.Context(), jobID)
	if err != nil {
		t.Fatal(err)
	}
	if pending := storedSource(t, f.store, sourceID).SyncPending; pending == want || (job.Status == jobs.Active) != want {
		t.Fatalf("pending = %v, job = %s, want repaired %v", pending, job.Status, want)
	}
}

func TestInterruptedSyncStaysPendingUntilItsJobIsReactivated(t *testing.T) {
	for _, tc := range []struct {
		name   string
		method string
		runs   int
	}{
		{"suspended before the expired job", "ApplyDelta", 2},
		{"checks exceed a whole run", "GetJob", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider := &fakeProvider{postings: numberedPostings(5)}
			f := newFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, notifyProfile(), notifyPrefs())
			src := seedSource(t, f.store, sources.Greenhouse, "a", false)
			f.run(t, rg.Normal)
			jobID := jobs.NewID(src.SourceID, "5")
			expireAndMarkPending(t, f, src.SourceID, jobID)
			postings := numberedPostings(8)
			provider.postings = append(postings[5:], postings[:5]...)
			redue(t, f.store, src.SourceID, f.now)
			for run := 1; run <= tc.runs; run++ {
				f.runWithBudget(t, tc.method, 2)
				assertRepaired(t, f, src.SourceID, jobID, run == tc.runs)
			}
			if got := outboxCount(t, f.store, f.now); got != 3 {
				t.Fatalf("queued = %d, want 3", got)
			}
		})
	}
}

func failureEvents(t *testing.T, store *memory.Store) int {
	t.Helper()
	page, err := store.ListEvents(t.Context(), "", 1000, "")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range page.Items {
		if e.Type == events.SourceFailed {
			n++
		}
	}
	return n
}

func assertThrottledSourceWaits(t *testing.T, f fixture, before sources.Source) {
	t.Helper()
	got := storedSource(t, f.store, before.SourceID)
	if got.FailureCount != 0 || got.State != before.State || got.Reliability != nil || got.CooldownUntil != nil {
		t.Fatalf("a throttled table was counted against the source: %+v", got)
	}
	if !got.SyncPending || got.BaselineComplete {
		t.Fatalf("the interrupted sync is not marked for recovery: %+v", got)
	}
	if got.NextScheduledAt != nil && got.NextScheduledAt.After(f.now) {
		t.Fatalf("not due on the next run: %v", got.NextScheduledAt)
	}
	if n := failureEvents(t, f.store); n != 0 {
		t.Fatalf("%d source failures were reported", n)
	}
}

func TestThrottledSyncIsContinuedByTheNextRunWithoutAFailure(t *testing.T) {
	first, second := &fakeProvider{postings: numberedPostings(4)}, &fakeProvider{postings: numberedPostings(4)}
	log := newCallLog()
	f := guardedFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: first, sources.Lever: second}, log)
	started := seedSource(t, f.store, sources.Greenhouse, "a", false)
	waiting := seedSource(t, f.store, sources.Lever, "b", false)
	log.hook = func(method string, call int) error {
		if method == "ApplyDelta" && call == 3 {
			return fmt.Errorf("apply delta: %w", app.ErrThrottled)
		}
		return nil
	}
	if err := runStep(t, f); err != nil {
		t.Fatalf("a throttled table failed the step: %v", err)
	}
	if first.calls+second.calls != 1 {
		t.Fatalf("fetches = %d and %d, want one source started on a throttled table", first.calls, second.calls)
	}
	if second.calls == 1 {
		started, waiting = waiting, started
	}
	assertThrottledSourceWaits(t, f, started)
	log.hook = nil
	for range 2 {
		if err := runStep(t, f); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{started.SourceID, waiting.SourceID} {
		assertBaselined(t, f, id)
		if stored := len(memberJobIDs(t, f.store, id)); stored != 4 {
			t.Fatalf("%s: memberships = %d, want 4", id, stored)
		}
	}
}
