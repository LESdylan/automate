package discovery_test

import (
	"context"
	"fmt"
	"strconv"
	"testing"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/domain/candidates"
	"github.com/LESdylan/automate/internal/domain/jobs"
	"github.com/LESdylan/automate/internal/domain/sources"
	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
)

type cachingProvider struct{ fakeProvider }

func (c *cachingProvider) Fetch(ctx context.Context, src sources.Source, cache sources.CacheState) ([]jobs.Posting, sources.CacheState, bool, app.FetchStats, error) {
	if cache.SnapshotHash != nil {
		return nil, cache, true, c.stats, nil
	}
	return c.fakeProvider.Fetch(ctx, src, cache)
}

func excludingEngineers() candidates.UserPreferences {
	prefs := notifyPrefs()
	prefs.ExcludedTitleKeywords = []string{"engineer"}
	return prefs
}

func acceptEngineersAndAskForARematch(t *testing.T, f fixture, id string) {
	t.Helper()
	stored, err := f.store.GetPreferences(t.Context(), userID)
	if err != nil {
		t.Fatal(err)
	}
	prefs := notifyPrefs()
	if err := f.store.PutPreferences(t.Context(), prefs, stored.Version); err != nil {
		t.Fatal(err)
	}
	src := storedSource(t, f.store, id)
	src.RematchAfter, src.NextScheduledAt = ptr(""), ptr(f.now)
	if err := f.store.PutSource(t.Context(), src, src.Version); err != nil {
		t.Fatal(err)
	}
}

func cursorText(cursor *string) string {
	if cursor == nil {
		return "none"
	}
	return "after " + strconv.Quote(*cursor)
}

func rejectedMatches(t *testing.T, f fixture, id string) int {
	t.Helper()
	rejected := 0
	for jobID := range memberJobIDs(t, f.store, id) {
		match, err := f.store.GetMatchByJob(t.Context(), userID, jobID)
		if err != nil {
			t.Fatal(err)
		}
		if match.Rejected {
			rejected++
		}
	}
	return rejected
}

type rematchRun struct {
	cursor   *string
	rejected int
	queued   int
	reads    int
}

func assertRematchRun(t *testing.T, f fixture, id string, reads int, want rematchRun) {
	t.Helper()
	got := storedSource(t, f.store, id)
	if cursor, wanted := cursorText(got.RematchAfter), cursorText(want.cursor); cursor != wanted {
		t.Fatalf("cursor = %s, want %s", cursor, wanted)
	}
	if rejected := rejectedMatches(t, f, id); rejected != want.rejected {
		t.Fatalf("still rejected = %d, want %d", rejected, want.rejected)
	}
	if queued := outboxCount(t, f.store, f.now); queued != want.queued {
		t.Fatalf("queued = %d, want %d", queued, want.queued)
	}
	if reads != want.reads {
		t.Fatalf("stored jobs read = %d, want %d", reads, want.reads)
	}
	if got.SyncPending || got.FailureCount != 0 {
		t.Fatalf("the source looks interrupted or failed: %+v", got)
	}
}

func TestRematchContinuesAcrossRunsAndAlertsOnce(t *testing.T) {
	for _, tc := range []struct {
		name      string
		baselined bool
		queued    []int
	}{
		{"jobs seen after the baseline alert", true, []int{2, 4, 5, 5}},
		{"jobs of the silent baseline stay silent", false, []int{0, 0, 0, 0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider := &cachingProvider{fakeProvider{postings: numberedPostings(5)}}
			f := newFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, notifyProfile(), excludingEngineers())
			src := seedSource(t, f.store, sources.Greenhouse, "a", tc.baselined)
			f.run(t, rg.Normal)
			assertRematchRun(t, f, src.SourceID, 0, rematchRun{rejected: 5})

			acceptEngineersAndAskForARematch(t, f, src.SourceID)
			for run, want := range []rematchRun{
				{cursor: ptr("2"), rejected: 3, reads: 2},
				{cursor: ptr("4"), rejected: 1, reads: 2},
				{reads: 1},
				{},
			} {
				want.queued = tc.queued[run]
				log := f.runWithBudget(t, "GetJob", 2)
				assertRematchRun(t, f, src.SourceID, log.count("GetJob"), want)
				redue(t, f.store, src.SourceID, f.now)
			}
		})
	}
}

func askForARematch(t *testing.T, f fixture, id string, interrupted bool) {
	t.Helper()
	src := storedSource(t, f.store, id)
	src.RematchAfter, src.NextScheduledAt, src.SyncPending = ptr(""), ptr(f.now), interrupted
	if err := f.store.PutSource(t.Context(), src, src.Version); err != nil {
		t.Fatal(err)
	}
}

func TestRematchOfAnInterruptedSourceKeepsItsPace(t *testing.T) {
	provider := &cachingProvider{fakeProvider{postings: numberedPostings(5)}}
	f := newFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, notifyProfile(), notifyPrefs())
	src := seedSource(t, f.store, sources.Greenhouse, "a", true)
	f.run(t, rg.Normal)
	askForARematch(t, f, src.SourceID, true)
	for run, want := range []*string{ptr("1"), ptr("4"), nil} {
		f.runWithBudget(t, "GetJob", 3)
		got := storedSource(t, f.store, src.SourceID)
		if cursor, wanted := cursorText(got.RematchAfter), cursorText(want); cursor != wanted || got.SyncPending {
			t.Fatalf("run %d: cursor = %s, want %s; interrupted = %v, want false", run+1, cursor, wanted, got.SyncPending)
		}
		redue(t, f.store, src.SourceID, f.now)
	}
}

func TestThrottledRematchKeepsItsProgressAndDoesNotFailTheSource(t *testing.T) {
	provider := &cachingProvider{fakeProvider{postings: numberedPostings(5)}}
	log := newCallLog()
	f := guardedFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, log)
	src := seedSource(t, f.store, sources.Greenhouse, "a", true)
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	askForARematch(t, f, src.SourceID, false)
	before := log.count("GetMatchByJob")
	log.hook = func(method string, call int) error {
		if method == "GetMatchByJob" && call == before+3 {
			return fmt.Errorf("read match: %w", app.ErrThrottled)
		}
		return nil
	}
	for run, want := range []*string{ptr("2"), nil} {
		if err := runStep(t, f); err != nil {
			t.Fatalf("run %d: %v", run+1, err)
		}
		got := storedSource(t, f.store, src.SourceID)
		if cursor, wanted := cursorText(got.RematchAfter), cursorText(want); cursor != wanted || got.FailureCount != 0 || got.State != sources.Active {
			t.Fatalf("run %d: cursor = %s, want %s; source = %+v", run+1, cursor, wanted, got)
		}
		redue(t, f.store, src.SourceID, f.now)
	}
}

func TestRematchRequestedDuringARunIsNotLost(t *testing.T) {
	provider := &cachingProvider{fakeProvider{postings: numberedPostings(2)}}
	log := newCallLog()
	f := guardedFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, log)
	src := seedSource(t, f.store, sources.Greenhouse, "a", true)
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	askForARematch(t, f, src.SourceID, false)
	requested := false
	log.hook = func(method string, _ int) error {
		if method == "GetJob" && !requested {
			requested = true
			askForARematch(t, f, src.SourceID, false)
		}
		return nil
	}
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	if got := storedSource(t, f.store, src.SourceID); cursorText(got.RematchAfter) != cursorText(ptr("")) {
		t.Fatalf("cursor = %s, want the request made during the run to be kept", cursorText(got.RematchAfter))
	}
	log.hook = nil
	redue(t, f.store, src.SourceID, f.now)
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	if got := storedSource(t, f.store, src.SourceID); got.RematchAfter != nil {
		t.Fatalf("cursor = %s, want none after the second pass", cursorText(got.RematchAfter))
	}
}
