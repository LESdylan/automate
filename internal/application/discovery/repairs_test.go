package discovery_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/application/discovery"
	"github.com/LESdylan/automate/internal/application/tick"
	"github.com/LESdylan/automate/internal/domain/dedup"
	"github.com/LESdylan/automate/internal/domain/events"
	"github.com/LESdylan/automate/internal/domain/jobs"
	"github.com/LESdylan/automate/internal/domain/normalize"
	"github.com/LESdylan/automate/internal/domain/sources"
	"github.com/LESdylan/automate/internal/infrastructure/memory"
	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
)

type cacheProvider struct {
	postings  []jobs.Posting
	unchanged bool
	seen      []sources.CacheState
	calls     int
}

func (p *cacheProvider) Fetch(_ context.Context, _ sources.Source, cache sources.CacheState) ([]jobs.Posting, sources.CacheState, bool, app.FetchStats, error) {
	p.calls++
	p.seen = append(p.seen, cache)
	if p.unchanged && cache.SnapshotHash != nil {
		return nil, cache, true, app.FetchStats{}, nil
	}
	return p.postings, sources.CacheState{SnapshotHash: ptr(fmt.Sprintf("snapshot-%d", p.calls))}, false, app.FetchStats{}, nil
}

func jobEventCount(t *testing.T, store *memory.Store, kind events.Type, jobID string) int {
	t.Helper()
	page, err := store.ListEvents(t.Context(), "", 1000, "")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range page.Items {
		if e.Type != kind {
			continue
		}
		var payload struct {
			JobID string `json:"job_id"`
		}
		if err := json.Unmarshal(e.Payload, &payload); err != nil {
			t.Fatal(err)
		}
		if payload.JobID == jobID {
			n++
		}
	}
	return n
}

func outboxCountForJob(t *testing.T, store *memory.Store, now time.Time, jobID string) int {
	t.Helper()
	page, err := store.ListDue(t.Context(), now.Add(time.Hour), 1000, "")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, item := range page.Items {
		if item.JobID == jobID {
			n++
		}
	}
	return n
}

func sourceFailureKind(t *testing.T, store *memory.Store, sourceID string) string {
	t.Helper()
	page, err := store.ListEvents(t.Context(), "", 1000, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range page.Items {
		if e.Type != events.SourceFailed {
			continue
		}
		var payload struct {
			SourceID string `json:"source_id"`
			Kind     string `json:"failure_kind"`
		}
		if err := json.Unmarshal(e.Payload, &payload); err != nil {
			t.Fatal(err)
		}
		if payload.SourceID == sourceID {
			return payload.Kind
		}
	}
	t.Fatalf("source.failed event for %s not found", sourceID)
	return ""
}

func TestDoubleConflictRecoveryStoresAndNotifiesOnce(t *testing.T) {
	provider := &cacheProvider{postings: []jobs.Posting{notifyPosting("1", "https://jobs.example/1")}}
	log := newCallLog()
	f := guardedFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, log)
	src := seedSource(t, f.store, sources.Greenhouse, "a", true)
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	first := storedSource(t, f.store, src.SourceID)
	jobID := jobs.NewID(src.SourceID, "1")
	before, err := f.store.GetJob(t.Context(), jobID)
	if err != nil {
		t.Fatal(err)
	}
	changed := notifyPosting("1", "https://jobs.example/1")
	changed.Description = ptr("Build different things.")
	provider.postings = []jobs.Posting{changed, notifyPosting("2", "https://jobs.example/2")}
	redue(t, f.store, src.SourceID, f.now)
	log.reset()
	log.hook = func(method string, call int) error {
		if method == "ApplyDelta" && call <= 2 {
			return app.ErrConflict
		}
		return nil
	}
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	assertDoubleConflictSkipped(t, f, src.SourceID, jobID, first, before.ContentHash)
	log.hook = nil
	provider.unchanged = true
	redue(t, f.store, src.SourceID, f.now)
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	stored, err := f.store.GetJob(t.Context(), jobID)
	if err != nil || stored.ContentHash == before.ContentHash {
		t.Fatalf("skipped job not stored on recovery: %+v %v", stored, err)
	}
	if got := outboxCountForJob(t, f.store, f.now, jobID); got != 1 {
		t.Fatalf("skipped job notifications: %d", got)
	}
	if got := jobEventCount(t, f.store, events.JobUpdated, jobID); got != 1 {
		t.Fatalf("skipped job updated events: %d", got)
	}
	if got := outboxCount(t, f.store, f.now); got != 2 {
		t.Fatalf("total notifications: %d", got)
	}
	if storedSource(t, f.store, src.SourceID).SyncPending {
		t.Fatal("recovered sync still pending")
	}
}

func TestPendingMemberResumesWhenNormalizationFails(t *testing.T) {
	provider := &fakeProvider{postings: []jobs.Posting{notifyPosting("1", "https://jobs.example/1")}}
	log := newCallLog()
	f := guardedFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, log)
	src := seedSource(t, f.store, sources.Greenhouse, "a", true)
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	changed := notifyPosting("1", "https://jobs.example/1")
	changed.Description = ptr("Build different things.")
	provider.postings = []jobs.Posting{changed}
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
	if !membership(t, f.store, src.SourceID, "1").PendingMatch {
		t.Fatal("interrupted update not pending")
	}
	log.hook = nil
	bad := notifyPosting("1", "https://jobs.example/1")
	bad.ApplyURL = ptr("not-a-url")
	provider.postings = []jobs.Posting{bad}
	redue(t, f.store, src.SourceID, f.now)
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	if membership(t, f.store, src.SourceID, "1").PendingMatch {
		t.Fatal("pending member stranded by normalization failure")
	}
	if storedSource(t, f.store, src.SourceID).SyncPending {
		t.Fatal("recovered sync still pending")
	}
	if matchCount(t, f.store) != 1 {
		t.Fatalf("pending member not matched: %d", matchCount(t, f.store))
	}
}

type aliasInterruptStore struct {
	*guardedStore
	sourceID string
	hit      bool
}

func (a *aliasInterruptStore) PutMembership(ctx context.Context, v sources.Membership, expected int64) error {
	if err := a.guardedStore.PutMembership(ctx, v, expected); err != nil {
		return err
	}
	if !a.hit && v.SourceID == a.sourceID && v.ExternalID == "9" {
		a.hit = true
		return context.Canceled
	}
	return nil
}

func TestAliasInterruptionDoesNotNotifySilentOwner(t *testing.T) {
	shared := "https://jobs.example/1"
	owner := &fakeProvider{postings: []jobs.Posting{notifyPosting("1", shared)}}
	alias := &fakeProvider{postings: []jobs.Posting{notifyPosting("9", shared)}}
	log := newCallLog()
	f := guardedFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: owner, sources.Lever: alias}, log)
	a := seedSource(t, f.store, sources.Greenhouse, "a", false)
	b := seedSource(t, f.store, sources.Lever, "b", true)
	f.deps.Jobs = &aliasInterruptStore{guardedStore: f.deps.Jobs.(*guardedStore), sourceID: b.SourceID}
	if err := runStep(t, f); !errors.Is(err, errInterrupted) {
		t.Fatalf("expected interruption, got %v", err)
	}
	member := membership(t, f.store, b.SourceID, "9")
	if member.PendingMatch {
		t.Fatalf("alias member carries a pending match: %+v", member)
	}
	if member.JobID != jobs.NewID(a.SourceID, "1") {
		t.Fatalf("alias points at %s", member.JobID)
	}
	log.hook = nil
	redue(t, f.store, a.SourceID, f.now)
	redue(t, f.store, b.SourceID, f.now)
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	if outboxCount(t, f.store, f.now) != 0 {
		t.Fatalf("silent owner notified through alias: %d", outboxCount(t, f.store, f.now))
	}
	if !membership(t, f.store, a.SourceID, "1").Silent {
		t.Fatal("owner lost its baseline silence")
	}
}

func assertDoubleConflictSkipped(t *testing.T, f fixture, sourceID, jobID string, first sources.Source, beforeHash string) {
	t.Helper()
	after := storedSource(t, f.store, sourceID)
	if !after.SyncPending {
		t.Fatalf("conflict skip finalised the sync: %+v", after)
	}
	if after.Cache.SnapshotHash == nil || *after.Cache.SnapshotHash != *first.Cache.SnapshotHash {
		t.Fatalf("conflict skip promoted the cache: %+v", after)
	}
	if after.LastSuccessfulAt == nil || !after.LastSuccessfulAt.Equal(*first.LastSuccessfulAt) {
		t.Fatalf("conflict skip advanced success: %+v", after)
	}
	stored, err := f.store.GetJob(t.Context(), jobID)
	if err != nil || stored.ContentHash != beforeHash {
		t.Fatalf("skipped job changed: %+v %v", stored, err)
	}
}

func TestClosingInterruptionRetriesWholeClose(t *testing.T) {
	for _, tc := range []struct {
		name      string
		interrupt string
	}{
		{"after job expiry", "AppendEvent"},
		{"after expired event", "PutMembership"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertClosingInterruptionRetries(t, tc.interrupt)
		})
	}
}

func assertClosingInterruptionRetries(t *testing.T, interrupt string) {
	t.Helper()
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
		if method == interrupt {
			return errInterrupted
		}
		return nil
	}
	if err := runStep(t, f); !errors.Is(err, errInterrupted) {
		t.Fatalf("expected interruption, got %v", err)
	}
	job, err := f.store.GetJob(t.Context(), jobID)
	if err != nil || job.Status != jobs.Expired {
		t.Fatalf("job not expired before membership close: %+v %v", job, err)
	}
	if member := membership(t, f.store, src.SourceID, "1"); member.State != "active" {
		t.Fatalf("membership closed before the close completed: %+v", member)
	}
	log.hook = nil
	redue(t, f.store, src.SourceID, f.now)
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	assertJobAndMemberExpired(t, f, src.SourceID, jobID)
}

func assertJobAndMemberExpired(t *testing.T, f fixture, sourceID, jobID string) {
	t.Helper()
	job, err := f.store.GetJob(t.Context(), jobID)
	if err != nil || job.Status != jobs.Expired {
		t.Fatalf("job not expired after retry: %+v %v", job, err)
	}
	if member := membership(t, f.store, sourceID, "1"); member.State != "expired" {
		t.Fatalf("membership not closed after retry: %+v", member)
	}
	if got := eventCount(t, f.store, events.JobExpired); got != 1 {
		t.Fatalf("expired events: %d", got)
	}
}

func TestClosingOrdersAcrossRuns(t *testing.T) {
	for _, tc := range []struct {
		name       string
		ownerFirst bool
	}{
		{"owner first", true},
		{"alias first", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertClosingOrdersAcrossRuns(t, tc.ownerFirst)
		})
	}
}

func assertClosingOrdersAcrossRuns(t *testing.T, ownerFirst bool) {
	t.Helper()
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
	first, second := owner, alias
	if !ownerFirst {
		first, second = alias, owner
	}
	first.postings = nil
	redue(t, f.store, a.SourceID, f.now)
	redue(t, f.store, b.SourceID, f.now)
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	job, err := f.store.GetJob(t.Context(), jobID)
	if err != nil || job.Status != jobs.Active {
		t.Fatalf("job expired while a member was active: %+v %v", job, err)
	}
	second.postings = nil
	redue(t, f.store, a.SourceID, f.now)
	redue(t, f.store, b.SourceID, f.now)
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	job, err = f.store.GetJob(t.Context(), jobID)
	if err != nil || job.Status != jobs.Expired {
		t.Fatalf("job not expired after both closes: %+v %v", job, err)
	}
	if membership(t, f.store, a.SourceID, "1").State != "expired" || membership(t, f.store, b.SourceID, "9").State != "expired" {
		t.Fatal("members not closed")
	}
	if got := eventCount(t, f.store, events.JobExpired); got != 1 {
		t.Fatalf("expired events: %d", got)
	}
}

func TestUpdatedBoardListsMembershipsOnceAndAvoidsConflicts(t *testing.T) {
	provider := &fakeProvider{}
	log := newCallLog()
	f := guardedFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, log)
	src := seedSource(t, f.store, sources.Greenhouse, "a", true)
	postings := make([]jobs.Posting, 500)
	for i := range postings {
		p := notifyPosting(fmt.Sprintf("%03d", i), fmt.Sprintf("https://jobs.example/%d", i))
		p.Locations = &[]string{fmt.Sprintf("Paris %d", i)}
		postings[i] = p
		j, err := normalize.Job(f.cfg.Lexicon, src, p, f.now)
		if err != nil {
			t.Fatal(err)
		}
		keys := dedup.KeysOf(j)
		var add []jobs.DedupKey
		if keys.URLKey != "" {
			add = append(add, jobs.DedupKey{Kind: "U", Hash: keys.URLKey, JobID: j.JobID})
		}
		if keys.IdentityKey != "" {
			add = append(add, jobs.DedupKey{Kind: "K", Hash: keys.IdentityKey, JobID: j.JobID})
		}
		m := sources.Membership{SourceID: src.SourceID, ExternalID: p.ExternalID, JobID: j.JobID, ContentHash: j.ContentHash, State: "active"}
		if err := f.store.ApplyDelta(t.Context(), app.JobDelta{Member: m, Job: j, Add: add}); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 40 {
		postings[i].Description = ptr("Build different things.")
	}
	provider.postings = postings
	log.reset()
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	if got := log.listingCount(); got != 1 {
		t.Fatalf("membership listings: %d", got)
	}
	if got := log.conflictCount(); got != 0 {
		t.Fatalf("delta conflicts: %d", got)
	}
}

func TestResumeReplaysDiscoveredEvent(t *testing.T) {
	provider := &fakeProvider{postings: []jobs.Posting{notifyPosting("1", "https://jobs.example/1")}}
	log := newCallLog()
	f := guardedFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, log)
	src := seedSource(t, f.store, sources.Greenhouse, "a", true)
	jobID := jobs.NewID(src.SourceID, "1")
	log.hook = func(method string, _ int) error {
		if method == "AppendEvent" {
			return errInterrupted
		}
		return nil
	}
	if err := runStep(t, f); !errors.Is(err, errInterrupted) {
		t.Fatalf("expected interruption, got %v", err)
	}
	if got := jobEventCount(t, f.store, events.JobDiscovered, jobID); got != 0 {
		t.Fatalf("event appended before interruption: %d", got)
	}
	log.hook = nil
	redue(t, f.store, src.SourceID, f.now)
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	if got := jobEventCount(t, f.store, events.JobDiscovered, jobID); got != 1 {
		t.Fatalf("discovered event not replayed: %d", got)
	}
}

func TestResumeAfterLostVersionClearsPendingWithoutUpdatedEvent(t *testing.T) {
	provider := &fakeProvider{postings: []jobs.Posting{notifyPosting("1", "https://jobs.example/1")}}
	log := newCallLog()
	f := guardedFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, log)
	src := seedSource(t, f.store, sources.Greenhouse, "a", true)
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	jobID := jobs.NewID(src.SourceID, "1")
	changed := notifyPosting("1", "https://jobs.example/1")
	changed.Description = ptr("Build different things.")
	provider.postings = []jobs.Posting{changed}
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
	log.hook = nil
	redue(t, f.store, src.SourceID, f.now)
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	if got := jobEventCount(t, f.store, events.JobUpdated, jobID); got != 0 {
		t.Fatalf("updated event emitted without its previous version: %d", got)
	}
	if membership(t, f.store, src.SourceID, "1").PendingMatch {
		t.Fatal("membership left pending")
	}
}

func TestDoubleEnqueueConflictLeavesPending(t *testing.T) {
	provider := &fakeProvider{postings: []jobs.Posting{notifyPosting("1", "https://jobs.example/1")}}
	log := newCallLog()
	f := guardedFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, log)
	src := seedSource(t, f.store, sources.Greenhouse, "a", true)
	log.hook = func(method string, call int) error {
		if method == "Enqueue" && call <= 2 {
			return app.ErrConflict
		}
		return nil
	}
	step := discovery.New(f.deps, f.cfg)
	if err := step.Run(t.Context(), &tick.Run{Mode: rg.Normal}); err != nil {
		t.Fatal(err)
	}
	if got := step.Result().Skipped; got != 1 {
		t.Fatalf("skipped postings: %d", got)
	}
	if !membership(t, f.store, src.SourceID, "1").PendingMatch {
		t.Fatal("pending flag cleared without an intent")
	}
	if !storedSource(t, f.store, src.SourceID).SyncPending {
		t.Fatal("sync finalised without an intent")
	}
	if outboxCount(t, f.store, f.now) != 0 {
		t.Fatalf("intent enqueued despite conflicts: %d", outboxCount(t, f.store, f.now))
	}
	log.hook = nil
	redue(t, f.store, src.SourceID, f.now)
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	if outboxCount(t, f.store, f.now) != 1 {
		t.Fatalf("recovery notifications: %d", outboxCount(t, f.store, f.now))
	}
	if membership(t, f.store, src.SourceID, "1").PendingMatch {
		t.Fatal("pending flag not cleared after recovery")
	}
}

func TestMembershipMoveExpiresOldJob(t *testing.T) {
	shared := "https://jobs.example/1"
	owner := &fakeProvider{postings: []jobs.Posting{notifyPosting("9", shared)}}
	alias := &fakeProvider{postings: []jobs.Posting{notifyPosting("1", shared)}}
	log := newCallLog()
	f := guardedFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: owner, sources.Lever: alias}, log)
	a := seedSource(t, f.store, sources.Greenhouse, "a", true)
	b := seedSource(t, f.store, sources.Lever, "b", true)
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	oldJobID := jobs.NewID(a.SourceID, "9")
	owner.postings = nil
	redue(t, f.store, a.SourceID, f.now)
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	old, err := f.store.GetJob(t.Context(), oldJobID)
	if err != nil || old.Status != jobs.Active {
		t.Fatalf("old job expired while alias active: %+v %v", old, err)
	}
	alias.postings = []jobs.Posting{notifyPosting("1", "https://jobs.example/own")}
	redue(t, f.store, b.SourceID, f.now)
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	old, err = f.store.GetJob(t.Context(), oldJobID)
	if err != nil || old.Status != jobs.Expired {
		t.Fatalf("old job not expired after move: %+v %v", old, err)
	}
	newJobID := jobs.NewID(b.SourceID, "1")
	member := membership(t, f.store, b.SourceID, "1")
	if member.JobID != newJobID {
		t.Fatalf("membership did not move: %+v", member)
	}
	if job, err := f.store.GetJob(t.Context(), newJobID); err != nil || job.Status != jobs.Active {
		t.Fatalf("new job not active: %+v %v", job, err)
	}
}

func TestAliasReopenEmitsUpdated(t *testing.T) {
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
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	if job, err := f.store.GetJob(t.Context(), jobID); err != nil || job.Status != jobs.Active {
		t.Fatalf("job not reactivated: %+v %v", job, err)
	}
	if got := jobEventCount(t, f.store, events.JobUpdated, jobID); got != 1 {
		t.Fatalf("alias reopen updated events: %d", got)
	}
	if got := outboxCount(t, f.store, f.now); got != 1 {
		t.Fatalf("notifications: %d", got)
	}
}

func TestBaselineReopenStaysSilent(t *testing.T) {
	provider := &fakeProvider{postings: []jobs.Posting{notifyPosting("1", "https://jobs.example/1")}}
	log := newCallLog()
	f := guardedFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, log)
	src := seedSource(t, f.store, sources.Greenhouse, "a", false)
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	jobID := jobs.NewID(src.SourceID, "1")
	provider.postings = nil
	redue(t, f.store, src.SourceID, f.now)
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	provider.postings = []jobs.Posting{notifyPosting("1", "https://jobs.example/1")}
	redue(t, f.store, src.SourceID, f.now)
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	member := membership(t, f.store, src.SourceID, "1")
	if member.State != "active" || !member.Silent {
		t.Fatalf("reopened baseline member: %+v", member)
	}
	if job, err := f.store.GetJob(t.Context(), jobID); err != nil || job.Status != jobs.Active {
		t.Fatalf("job not reactivated: %+v %v", job, err)
	}
	if got := jobEventCount(t, f.store, events.JobUpdated, jobID); got != 1 {
		t.Fatalf("reopened baseline updated events: %d", got)
	}
	if got := outboxCount(t, f.store, f.now); got != 0 {
		t.Fatalf("reopened baseline notified: %d", got)
	}
}

func TestStoreErrorIsSourceFailure(t *testing.T) {
	badProvider := &fakeProvider{postings: []jobs.Posting{notifyPosting("1", "https://jobs.example/1")}}
	goodProvider := &fakeProvider{postings: []jobs.Posting{notifyPosting("2", "https://jobs.example/2")}}
	log := newCallLog()
	f := guardedFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: badProvider, sources.Lever: goodProvider}, log)
	bad := seedSource(t, f.store, sources.Greenhouse, "a", true)
	good := seedSource(t, f.store, sources.Lever, "b", true)
	log.hook = func(method string, _ int) error {
		if method == "ListMemberships("+bad.SourceID+")" {
			return errors.New("store down")
		}
		return nil
	}
	if err := runStep(t, f); err != nil {
		t.Fatalf("store error aborted the step: %v", err)
	}
	failed := storedSource(t, f.store, bad.SourceID)
	if failed.FailureCount != 1 || failed.State != sources.Backoff {
		t.Fatalf("source failure not recorded: %+v", failed)
	}
	if got := sourceFailureKind(t, f.store, bad.SourceID); got != "storage" {
		t.Fatalf("failure kind: %q", got)
	}
	if len(memberJobIDs(t, f.store, good.SourceID)) != 1 {
		t.Fatal("later source not processed")
	}
}

func TestPersistSourceErrorEndsStep(t *testing.T) {
	provider := &fakeProvider{postings: []jobs.Posting{notifyPosting("1", "https://jobs.example/1")}}
	log := newCallLog()
	f := guardedFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, log)
	seedSource(t, f.store, sources.Greenhouse, "a", true)
	log.hook = func(method string, _ int) error {
		if method == "PutSource" {
			return errors.New("persist down")
		}
		return nil
	}
	if err := runStep(t, f); err == nil {
		t.Fatal("source persistence failure did not end the step")
	}
}
