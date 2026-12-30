package discovery_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/application/discovery"
	"github.com/LESdylan/automate/internal/application/tick"
	"github.com/LESdylan/automate/internal/domain/candidates"
	"github.com/LESdylan/automate/internal/domain/events"
	"github.com/LESdylan/automate/internal/domain/jobs"
	"github.com/LESdylan/automate/internal/domain/sources"
	"github.com/LESdylan/automate/internal/infrastructure/memory"
	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
)

var errInterrupted = context.Canceled

type callLog struct {
	mu        sync.Mutex
	counts    map[string]int
	hook      func(method string, call int) error
	listings  int
	conflicts int
}

func newCallLog() *callLog { return &callLog{counts: make(map[string]int)} }

func (l *callLog) enter(name string) error {
	l.mu.Lock()
	l.counts[name]++
	call := l.counts[name]
	hook := l.hook
	l.mu.Unlock()
	if hook != nil {
		return hook(name, call)
	}
	return nil
}

func (l *callLog) count(name string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.counts[name]
}

func (l *callLog) total(prefix string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for name, count := range l.counts {
		if name == prefix || strings.HasPrefix(name, prefix+"(") {
			n += count
		}
	}
	return n
}

func (l *callLog) reset() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.counts = make(map[string]int)
	l.listings = 0
	l.conflicts = 0
}

func (l *callLog) listing() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.listings++
}

func (l *callLog) listingCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.listings
}

func (l *callLog) conflict() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.conflicts++
}

func (l *callLog) conflictCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.conflicts
}

type guardedStore struct {
	*memory.Store
	log *callLog
}

func (g *guardedStore) ListSources(ctx context.Context, limit int, cursor string) (app.Page[sources.Source], error) {
	if err := g.log.enter("ListSources"); err != nil {
		return app.Page[sources.Source]{}, err
	}
	return g.Store.ListSources(ctx, limit, cursor)
}

func (g *guardedStore) PutSource(ctx context.Context, v sources.Source, expected int64) error {
	if err := g.log.enter("PutSource"); err != nil {
		return err
	}
	return g.Store.PutSource(ctx, v, expected)
}

func (g *guardedStore) ListMemberships(ctx context.Context, id string, limit int, cursor string) (app.Page[sources.Membership], error) {
	if err := g.log.enter("ListMemberships(" + id + ")"); err != nil {
		return app.Page[sources.Membership]{}, err
	}
	if cursor == "" {
		g.log.listing()
	}
	return g.Store.ListMemberships(ctx, id, limit, cursor)
}

func (g *guardedStore) ListJobMemberships(ctx context.Context, id string, limit int, cursor string) (app.Page[sources.Membership], error) {
	if err := g.log.enter("ListJobMemberships(" + id + ")"); err != nil {
		return app.Page[sources.Membership]{}, err
	}
	return g.Store.ListJobMemberships(ctx, id, limit, cursor)
}

func (g *guardedStore) PutMembership(ctx context.Context, v sources.Membership, expected int64) error {
	if err := g.log.enter("PutMembership"); err != nil {
		return err
	}
	return g.Store.PutMembership(ctx, v, expected)
}

func (g *guardedStore) GetJob(ctx context.Context, id string) (jobs.Job, error) {
	if err := g.log.enter("GetJob"); err != nil {
		return jobs.Job{}, err
	}
	return g.Store.GetJob(ctx, id)
}

func (g *guardedStore) PutJob(ctx context.Context, v jobs.Job, expected int64) error {
	if err := g.log.enter("PutJob"); err != nil {
		return err
	}
	return g.Store.PutJob(ctx, v, expected)
}

func (g *guardedStore) ListDedup(ctx context.Context, kind, hash string, limit int, cursor string) (app.Page[jobs.DedupKey], error) {
	if err := g.log.enter("ListDedup"); err != nil {
		return app.Page[jobs.DedupKey]{}, err
	}
	return g.Store.ListDedup(ctx, kind, hash, limit, cursor)
}

func (g *guardedStore) ApplyDelta(ctx context.Context, d app.JobDelta) error {
	if err := g.log.enter("ApplyDelta"); err != nil {
		return err
	}
	err := g.Store.ApplyDelta(ctx, d)
	if errors.Is(err, app.ErrConflict) {
		g.log.conflict()
	}
	return err
}

func (g *guardedStore) GetMatch(ctx context.Context, user, key string) (candidates.JobMatch, error) {
	if err := g.log.enter("GetMatch"); err != nil {
		return candidates.JobMatch{}, err
	}
	return g.Store.GetMatch(ctx, user, key)
}

func (g *guardedStore) GetMatchByJob(ctx context.Context, user, job string) (candidates.JobMatch, error) {
	if err := g.log.enter("GetMatchByJob"); err != nil {
		return candidates.JobMatch{}, err
	}
	return g.Store.GetMatchByJob(ctx, user, job)
}

func (g *guardedStore) PutMatch(ctx context.Context, v candidates.JobMatch, expected int64) error {
	if err := g.log.enter("PutMatch"); err != nil {
		return err
	}
	return g.Store.PutMatch(ctx, v, expected)
}

func (g *guardedStore) ListMatches(ctx context.Context, user string, limit int, cursor string) (app.Page[candidates.JobMatch], error) {
	if err := g.log.enter("ListMatches"); err != nil {
		return app.Page[candidates.JobMatch]{}, err
	}
	return g.Store.ListMatches(ctx, user, limit, cursor)
}

func (g *guardedStore) GetUser(ctx context.Context, id string) (candidates.User, error) {
	if err := g.log.enter("GetUser"); err != nil {
		return candidates.User{}, err
	}
	return g.Store.GetUser(ctx, id)
}

func (g *guardedStore) GetProfile(ctx context.Context, id string) (candidates.CandidateProfile, error) {
	if err := g.log.enter("GetProfile"); err != nil {
		return candidates.CandidateProfile{}, err
	}
	return g.Store.GetProfile(ctx, id)
}

func (g *guardedStore) GetPreferences(ctx context.Context, id string) (candidates.UserPreferences, error) {
	if err := g.log.enter("GetPreferences"); err != nil {
		return candidates.UserPreferences{}, err
	}
	return g.Store.GetPreferences(ctx, id)
}

func (g *guardedStore) Enqueue(ctx context.Context, item candidates.NotificationOutbox, n candidates.Notification, expected int64) error {
	if err := g.log.enter("Enqueue"); err != nil {
		return err
	}
	return g.Store.Enqueue(ctx, item, n, expected)
}

func (g *guardedStore) AppendEvent(ctx context.Context, e events.Envelope) error {
	if err := g.log.enter("AppendEvent"); err != nil {
		return err
	}
	return g.Store.AppendEvent(ctx, e)
}

func guardedFixture(t *testing.T, providers map[sources.Provider]app.Provider, log *callLog) fixture {
	t.Helper()
	f := newFixture(t, providers, notifyProfile(), notifyPrefs())
	g := &guardedStore{Store: f.store, log: log}
	f.deps.Sources, f.deps.Jobs, f.deps.Matches, f.deps.Outbox, f.deps.Events = g, g, g, g, g
	return f
}

func runStep(t *testing.T, f fixture) error {
	t.Helper()
	return discovery.New(f.deps, f.cfg).Run(t.Context(), &tick.Run{Mode: rg.Normal})
}

func storedSource(t *testing.T, store *memory.Store, id string) sources.Source {
	t.Helper()
	s, err := store.GetSource(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func matchReads(log *callLog) int {
	return log.total("GetMatch") + log.total("GetMatchByJob") + log.total("ListMatches")
}

func jobWrites(log *callLog) int {
	return log.total("ApplyDelta") + log.total("PutMembership") + log.total("PutJob") + log.total("PutMatch") + log.total("Enqueue") + log.total("AppendEvent")
}

func TestInterruptionAfterDeltaNotifiesOnce(t *testing.T) {
	provider := &fakeProvider{postings: []jobs.Posting{notifyPosting("1", "https://jobs.example/1")}}
	log := newCallLog()
	f := guardedFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, log)
	src := seedSource(t, f.store, sources.Greenhouse, "a", true)
	log.hook = func(method string, _ int) error {
		if method == "GetMatchByJob" {
			return errInterrupted
		}
		return nil
	}
	if err := runStep(t, f); !errors.Is(err, errInterrupted) {
		t.Fatalf("expected interruption, got %v", err)
	}
	assertInterruptedSyncState(t, f, src.SourceID)
	log.hook = nil
	redue(t, f.store, src.SourceID, f.now)
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	if outboxCount(t, f.store, f.now) != 1 || matchCount(t, f.store) != 1 {
		t.Fatalf("recovery: outbox %d matches %d", outboxCount(t, f.store, f.now), matchCount(t, f.store))
	}
	done := storedSource(t, f.store, src.SourceID)
	if done.SyncPending || !done.BaselineComplete || done.Cache.SnapshotHash == nil {
		t.Fatalf("recovery did not complete the sync: %+v", done)
	}
	if membership(t, f.store, src.SourceID, "1").PendingMatch {
		t.Fatal("pending flag not cleared")
	}
	redue(t, f.store, src.SourceID, f.now)
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	if outboxCount(t, f.store, f.now) != 1 {
		t.Fatalf("third run duplicated the notification: %d", outboxCount(t, f.store, f.now))
	}
}

func assertInterruptedSyncState(t *testing.T, f fixture, sourceID string) {
	t.Helper()
	pending := storedSource(t, f.store, sourceID)
	if !pending.SyncPending {
		t.Fatalf("sync not marked pending: %+v", pending)
	}
	if pending.Cache.SnapshotHash != nil {
		t.Fatalf("partial run promoted the cache: %+v", pending)
	}
	member := membership(t, f.store, sourceID, "1")
	if !member.PendingMatch || member.Silent {
		t.Fatalf("member not pending: %+v", member)
	}
	if outboxCount(t, f.store, f.now) != 0 || matchCount(t, f.store) != 0 {
		t.Fatalf("interrupted run matched or enqueued")
	}
}

func TestInterruptionAfterMatchNoDuplicate(t *testing.T) {
	provider := &fakeProvider{postings: []jobs.Posting{notifyPosting("1", "https://jobs.example/1")}}
	log := newCallLog()
	f := guardedFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, log)
	src := seedSource(t, f.store, sources.Greenhouse, "a", true)
	log.hook = func(method string, _ int) error {
		if method == "PutMembership" {
			return errInterrupted
		}
		return nil
	}
	if err := runStep(t, f); !errors.Is(err, errInterrupted) {
		t.Fatalf("expected interruption, got %v", err)
	}
	if outboxCount(t, f.store, f.now) != 1 || matchCount(t, f.store) != 1 {
		t.Fatalf("match and intent not durable before the interruption")
	}
	if !membership(t, f.store, src.SourceID, "1").PendingMatch {
		t.Fatal("pending flag cleared before durability")
	}
	log.hook = nil
	redue(t, f.store, src.SourceID, f.now)
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	if outboxCount(t, f.store, f.now) != 1 {
		t.Fatalf("recovery duplicated the intent: %d", outboxCount(t, f.store, f.now))
	}
	if membership(t, f.store, src.SourceID, "1").PendingMatch {
		t.Fatal("pending flag not cleared on recovery")
	}
	if storedSource(t, f.store, src.SourceID).SyncPending {
		t.Fatal("sync still pending after recovery")
	}
}

func TestInterruptionBeforeIntentNotifiesOnce(t *testing.T) {
	provider := &fakeProvider{postings: []jobs.Posting{notifyPosting("1", "https://jobs.example/1")}}
	log := newCallLog()
	f := guardedFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, log)
	src := seedSource(t, f.store, sources.Greenhouse, "a", true)
	log.hook = func(method string, _ int) error {
		if method == "Enqueue" {
			return errInterrupted
		}
		return nil
	}
	if err := runStep(t, f); !errors.Is(err, errInterrupted) {
		t.Fatalf("expected interruption, got %v", err)
	}
	if matchCount(t, f.store) != 1 || outboxCount(t, f.store, f.now) != 0 {
		t.Fatalf("match durable without intent: matches %d outbox %d", matchCount(t, f.store), outboxCount(t, f.store, f.now))
	}
	if !membership(t, f.store, src.SourceID, "1").PendingMatch {
		t.Fatal("pending flag cleared before the intent")
	}
	log.hook = nil
	redue(t, f.store, src.SourceID, f.now)
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	if outboxCount(t, f.store, f.now) != 1 {
		t.Fatalf("recovery lost the notification: %d", outboxCount(t, f.store, f.now))
	}
	if membership(t, f.store, src.SourceID, "1").PendingMatch {
		t.Fatal("pending flag not cleared after the intent")
	}
	redue(t, f.store, src.SourceID, f.now)
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	if outboxCount(t, f.store, f.now) != 1 {
		t.Fatalf("third run duplicated the notification: %d", outboxCount(t, f.store, f.now))
	}
}

func TestBaselineInterruptionStaysSilent(t *testing.T) {
	provider := &fakeProvider{postings: []jobs.Posting{notifyPosting("1", "https://jobs.example/1")}}
	log := newCallLog()
	f := guardedFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, log)
	src := seedSource(t, f.store, sources.Greenhouse, "a", false)
	log.hook = func(method string, _ int) error {
		if method == "GetMatchByJob" {
			return errInterrupted
		}
		return nil
	}
	if err := runStep(t, f); !errors.Is(err, errInterrupted) {
		t.Fatalf("expected interruption, got %v", err)
	}
	if storedSource(t, f.store, src.SourceID).BaselineComplete {
		t.Fatal("interrupted baseline marked complete")
	}
	if member := membership(t, f.store, src.SourceID, "1"); !member.PendingMatch || !member.Silent {
		t.Fatalf("baseline member lost its silence: %+v", member)
	}
	log.hook = nil
	redue(t, f.store, src.SourceID, f.now)
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	if outboxCount(t, f.store, f.now) != 0 {
		t.Fatalf("silent baseline notified after recovery: %d", outboxCount(t, f.store, f.now))
	}
	if !storedSource(t, f.store, src.SourceID).BaselineComplete {
		t.Fatal("recovered baseline not complete")
	}
	redue(t, f.store, src.SourceID, f.now)
	provider.postings = append(provider.postings, notifyPosting("2", "https://jobs.example/2"))
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	if outboxCount(t, f.store, f.now) != 1 {
		t.Fatalf("new job after recovered baseline not notified: %d", outboxCount(t, f.store, f.now))
	}
}

type conditionalProvider struct {
	postings  []jobs.Posting
	seen      []sources.CacheState
	unchanged bool
}

func (p *conditionalProvider) Fetch(_ context.Context, _ sources.Source, cache sources.CacheState) ([]jobs.Posting, sources.CacheState, bool, app.FetchStats, error) {
	p.seen = append(p.seen, cache)
	if p.unchanged && (cache.SnapshotHash != nil || len(cache.Pages) > 0) {
		return nil, cache, true, app.FetchStats{}, nil
	}
	return p.postings, sources.CacheState{SnapshotHash: ptr("snapshot")}, false, app.FetchStats{}, nil
}

func TestPendingSyncBypassesValidators(t *testing.T) {
	provider := &conditionalProvider{postings: []jobs.Posting{notifyPosting("1", "https://jobs.example/1")}}
	log := newCallLog()
	f := guardedFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, log)
	src := seedSource(t, f.store, sources.Greenhouse, "a", true)
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	if storedSource(t, f.store, src.SourceID).Cache.SnapshotHash == nil {
		t.Fatal("first sync did not promote the cache")
	}
	provider.postings = append(provider.postings, notifyPosting("2", "https://jobs.example/2"))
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
	if !storedSource(t, f.store, src.SourceID).SyncPending {
		t.Fatal("interrupted sync not marked pending")
	}
	log.hook = nil
	provider.unchanged = true
	redue(t, f.store, src.SourceID, f.now)
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	last := provider.seen[len(provider.seen)-1]
	if last.SnapshotHash != nil || len(last.Pages) != 0 {
		t.Fatalf("pending sync sent validators: %+v", last)
	}
	done := storedSource(t, f.store, src.SourceID)
	if done.SyncPending || done.Cache.SnapshotHash == nil {
		t.Fatalf("pending sync did not complete: %+v", done)
	}
	if outboxCount(t, f.store, f.now) != 2 {
		t.Fatalf("recovered sync lost the new job: %d", outboxCount(t, f.store, f.now))
	}
	for _, external := range []string{"1", "2"} {
		if membership(t, f.store, src.SourceID, external).PendingMatch {
			t.Fatalf("member %s still pending", external)
		}
	}
}

func TestClosingKeepsJobWhileAMemberIsActive(t *testing.T) {
	shared := "https://jobs.example/1"
	for _, tc := range []struct {
		name                   string
		closeOwner, closeAlias bool
		want                   jobs.Status
	}{
		{"alias closes", false, true, jobs.Active},
		{"owner closes", true, false, jobs.Active},
		{"both close", true, true, jobs.Expired},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertClosingKeepsJob(t, shared, tc.closeOwner, tc.closeAlias, tc.want)
		})
	}
}

func assertClosingKeepsJob(t *testing.T, shared string, closeOwner, closeAlias bool, want jobs.Status) {
	t.Helper()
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
	if membership(t, f.store, b.SourceID, "9").AliasOf == nil {
		t.Fatal("second board is not an alias")
	}
	if closeOwner {
		owner.postings = nil
	}
	if closeAlias {
		alias.postings = nil
	}
	redue(t, f.store, a.SourceID, f.now)
	redue(t, f.store, b.SourceID, f.now)
	log.reset()
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	assertClosedMembersAndJob(t, f, log, closedJobExpectation{ownerID: a.SourceID, aliasID: b.SourceID, jobID: jobID, closeOwner: closeOwner, closeAlias: closeAlias, want: want})
}

type closedJobExpectation struct {
	ownerID    string
	aliasID    string
	jobID      string
	closeOwner bool
	closeAlias bool
	want       jobs.Status
}

func assertClosedMembersAndJob(t *testing.T, f fixture, log *callLog, exp closedJobExpectation) {
	t.Helper()
	job, err := f.store.GetJob(t.Context(), exp.jobID)
	if err != nil {
		t.Fatal(err)
	}
	if job.Status != exp.want {
		t.Fatalf("job status %s, want %s", job.Status, exp.want)
	}
	ownerMember := membership(t, f.store, exp.ownerID, "1")
	aliasMember := membership(t, f.store, exp.aliasID, "9")
	if ownerMember.State != stateOf(!exp.closeOwner) || aliasMember.State != stateOf(!exp.closeAlias) {
		t.Fatalf("members: %+v %+v", ownerMember, aliasMember)
	}
	if log.total("ListJobMemberships") == 0 {
		t.Fatal("closing did not read the job's memberships")
	}
	wantEvents := 0
	if exp.want == jobs.Expired {
		wantEvents = 1
	}
	if eventCount(t, f.store, events.JobExpired) != wantEvents {
		t.Fatalf("expired events: %d", eventCount(t, f.store, events.JobExpired))
	}
}

func stateOf(active bool) string {
	if active {
		return "active"
	}
	return "expired"
}

func TestReopenedPostingReactivatesWithoutNotifying(t *testing.T) {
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
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	if membership(t, f.store, src.SourceID, "1").State != "expired" {
		t.Fatal("absence did not close the membership")
	}
	provider.postings = []jobs.Posting{notifyPosting("1", "https://jobs.example/1")}
	redue(t, f.store, src.SourceID, f.now)
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	member := membership(t, f.store, src.SourceID, "1")
	if member.State != "active" || member.EndedAt != nil {
		t.Fatalf("membership not reactivated: %+v", member)
	}
	job, err := f.store.GetJob(t.Context(), jobID)
	if err != nil {
		t.Fatal(err)
	}
	if job.Status != jobs.Active || job.ExpiredAt != nil {
		t.Fatalf("job not reactivated: %+v", job)
	}
	if eventCount(t, f.store, events.JobUpdated) != 1 {
		t.Fatalf("reopened posting did not emit job.updated: %d", eventCount(t, f.store, events.JobUpdated))
	}
	if outboxCount(t, f.store, f.now) != 1 {
		t.Fatalf("reopened posting notified again: %d", outboxCount(t, f.store, f.now))
	}
}

func TestDoubleConflictSkipsJob(t *testing.T) {
	provider := &fakeProvider{postings: []jobs.Posting{notifyPosting("1", "https://jobs.example/1")}}
	log := newCallLog()
	f := guardedFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, log)
	src := seedSource(t, f.store, sources.Greenhouse, "a", true)
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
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
	after, err := f.store.GetJob(t.Context(), jobID)
	if err != nil {
		t.Fatal(err)
	}
	if after.ContentHash != before.ContentHash {
		t.Fatal("conflicting delta was applied")
	}
	if eventCount(t, f.store, events.JobUpdated) != 0 {
		t.Fatalf("skipped job emitted an event: %d", eventCount(t, f.store, events.JobUpdated))
	}
	if len(memberJobIDs(t, f.store, src.SourceID)) != 2 {
		t.Fatalf("the rest of the board was not processed: %d", len(memberJobIDs(t, f.store, src.SourceID)))
	}
	if outboxCount(t, f.store, f.now) != 2 {
		t.Fatalf("notifications: %d", outboxCount(t, f.store, f.now))
	}
}

func TestUnchangedSyncReadsNoMatchesAndWritesOnlySource(t *testing.T) {
	provider := &fakeProvider{postings: []jobs.Posting{notifyPosting("1", "https://jobs.example/1"), notifyPosting("2", "https://jobs.example/2")}}
	log := newCallLog()
	f := guardedFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, log)
	src := seedSource(t, f.store, sources.Greenhouse, "a", true)
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	redue(t, f.store, src.SourceID, f.now)
	log.reset()
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	if got := matchReads(log); got != 0 {
		t.Fatalf("unchanged sync read matches %d times", got)
	}
	if got := jobWrites(log); got != 0 {
		t.Fatalf("unchanged sync wrote %d times besides the source", got)
	}
	if got := log.count("PutSource"); got != 1 {
		t.Fatalf("source updates: %d", got)
	}
}

func TestClosingReadsNoOtherSource(t *testing.T) {
	owner := &fakeProvider{postings: []jobs.Posting{notifyPosting("1", "https://jobs.example/1")}}
	other := &fakeProvider{postings: []jobs.Posting{notifyPosting("9", "https://jobs.example/9")}}
	log := newCallLog()
	f := guardedFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: owner, sources.Lever: other}, log)
	a := seedSource(t, f.store, sources.Greenhouse, "a", true)
	b := seedSource(t, f.store, sources.Lever, "b", true)
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	owner.postings = nil
	redue(t, f.store, a.SourceID, f.now)
	log.reset()
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	if got := log.count("ListMemberships(" + b.SourceID + ")"); got != 0 {
		t.Fatalf("closing read the other source %d times", got)
	}
	if log.count("ListJobMemberships("+jobs.NewID(a.SourceID, "1")+")") == 0 {
		t.Fatal("closing did not read the job's own partition")
	}
	if job, err := f.store.GetJob(t.Context(), jobs.NewID(a.SourceID, "1")); err != nil || job.Status != jobs.Expired {
		t.Fatalf("job not expired: %+v %v", job, err)
	}
}

func TestNotModifiedDoesNotCloseOrPromote(t *testing.T) {
	provider := &fakeProvider{postings: []jobs.Posting{notifyPosting("1", "https://jobs.example/1")}}
	log := newCallLog()
	f := guardedFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, log)
	src := seedSource(t, f.store, sources.Greenhouse, "a", true)
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	provider.notModified = true
	redue(t, f.store, src.SourceID, f.now)
	log.reset()
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	if membership(t, f.store, src.SourceID, "1").State != "active" {
		t.Fatal("not-modified closed a member")
	}
	if got := jobWrites(log); got != 0 {
		t.Fatalf("not-modified wrote %d times", got)
	}
	if got := log.count("PutSource"); got != 1 {
		t.Fatalf("source updates: %d", got)
	}
}

func TestInterruptedSyncDoesNotCloseAbsentMembers(t *testing.T) {
	provider := &fakeProvider{postings: []jobs.Posting{notifyPosting("1", "https://jobs.example/1"), notifyPosting("2", "https://jobs.example/2")}}
	log := newCallLog()
	f := guardedFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, log)
	src := seedSource(t, f.store, sources.Greenhouse, "a", true)
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	first := storedSource(t, f.store, src.SourceID)
	provider.postings = []jobs.Posting{notifyPosting("2", "https://jobs.example/2"), notifyPosting("3", "https://jobs.example/3")}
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
	if membership(t, f.store, src.SourceID, "1").State != "active" {
		t.Fatal("partial run closed an absent member")
	}
	pending := storedSource(t, f.store, src.SourceID)
	if pending.LastSuccessfulAt == nil || !pending.LastSuccessfulAt.Equal(*first.LastSuccessfulAt) {
		t.Fatalf("partial run advanced success: %+v", pending)
	}
	if !pending.SyncPending {
		t.Fatal("partial run did not leave the sync pending")
	}
}

func TestDeadlineDuringSyncKeepsCache(t *testing.T) {
	provider := &fakeProvider{postings: []jobs.Posting{notifyPosting("1", "https://jobs.example/1")}}
	log := newCallLog()
	f := guardedFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, log)
	src := seedSource(t, f.store, sources.Greenhouse, "a", true)
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	first := storedSource(t, f.store, src.SourceID)
	provider.postings = []jobs.Posting{notifyPosting("1", "https://jobs.example/1"), notifyPosting("2", "https://jobs.example/2")}
	redue(t, f.store, src.SourceID, f.now)
	log.hook = func(method string, _ int) error {
		if method == "GetMatchByJob" {
			return context.DeadlineExceeded
		}
		return nil
	}
	if err := runStep(t, f); err != nil {
		t.Fatalf("store timeout ended the step: %v", err)
	}
	after := storedSource(t, f.store, src.SourceID)
	if after.Cache.SnapshotHash == nil || *after.Cache.SnapshotHash != *first.Cache.SnapshotHash {
		t.Fatalf("partial run promoted the cache: %+v", after)
	}
	if after.LastSuccessfulAt == nil || !after.LastSuccessfulAt.Equal(*first.LastSuccessfulAt) {
		t.Fatalf("partial run advanced success: %+v", after)
	}
	if !after.SyncPending {
		t.Fatal("partial run did not leave the sync pending")
	}
	if after.FailureCount != 1 || after.State != sources.Backoff {
		t.Fatalf("store timeout not recorded as a source failure: %+v", after)
	}
	if got := sourceFailureKind(t, f.store, src.SourceID); got != "storage" {
		t.Fatalf("failure kind: %q", got)
	}
}

func TestSilentDecisionSurvivesLaterBaselineCompletion(t *testing.T) {
	provider := &fakeProvider{postings: []jobs.Posting{notifyPosting("1", "https://jobs.example/1"), notifyPosting("2", "https://jobs.example/2")}}
	log := newCallLog()
	f := guardedFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, log)
	src := seedSource(t, f.store, sources.Greenhouse, "a", false)
	log.hook = func(method string, call int) error {
		if method == "GetMatchByJob" && call == 2 {
			return errInterrupted
		}
		return nil
	}
	if err := runStep(t, f); !errors.Is(err, errInterrupted) {
		t.Fatalf("expected interruption, got %v", err)
	}
	if member := membership(t, f.store, src.SourceID, "1"); !member.Silent || member.PendingMatch {
		t.Fatalf("baseline member before interruption: %+v", member)
	}
	if member := membership(t, f.store, src.SourceID, "2"); !member.Silent || !member.PendingMatch {
		t.Fatalf("interrupted baseline member: %+v", member)
	}
	log.hook = nil
	redue(t, f.store, src.SourceID, f.now)
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	assertSilentBaselineCompleted(t, f, src.SourceID)
	redue(t, f.store, src.SourceID, f.now)
	provider.postings = append(provider.postings, notifyPosting("3", "https://jobs.example/3"))
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	if member := membership(t, f.store, src.SourceID, "3"); member.Silent {
		t.Fatalf("post-baseline member marked silent: %+v", member)
	}
	if outboxCount(t, f.store, f.now) != 1 {
		t.Fatalf("notifications: %d", outboxCount(t, f.store, f.now))
	}
}

func assertSilentBaselineCompleted(t *testing.T, f fixture, sourceID string) {
	t.Helper()
	for _, external := range []string{"1", "2"} {
		if member := membership(t, f.store, sourceID, external); !member.Silent || member.PendingMatch {
			t.Fatalf("baseline member after completion: %+v", member)
		}
	}
	if outboxCount(t, f.store, f.now) != 0 {
		t.Fatalf("silent baseline notified: %d", outboxCount(t, f.store, f.now))
	}
}

func TestSyncPendingSetBeforeFirstDelta(t *testing.T) {
	provider := &fakeProvider{postings: []jobs.Posting{notifyPosting("1", "https://jobs.example/1")}}
	log := newCallLog()
	f := guardedFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, log)
	src := seedSource(t, f.store, sources.Greenhouse, "a", true)
	var pendingAtFirstDelta bool
	log.hook = func(method string, _ int) error {
		if method == "ApplyDelta" {
			pendingAtFirstDelta = storedSource(t, f.store, src.SourceID).SyncPending
		}
		return nil
	}
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	if !pendingAtFirstDelta {
		t.Fatal("first delta written before syncPending was persisted")
	}
	if storedSource(t, f.store, src.SourceID).SyncPending {
		t.Fatal("successful sync left syncPending set")
	}
}

func TestUnchangedBoardDoesNotMarkPending(t *testing.T) {
	provider := &fakeProvider{postings: []jobs.Posting{notifyPosting("1", "https://jobs.example/1")}}
	log := newCallLog()
	f := guardedFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, log)
	src := seedSource(t, f.store, sources.Greenhouse, "a", true)
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	redue(t, f.store, src.SourceID, f.now)
	log.reset()
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	if log.count("PutSource") != 1 {
		t.Fatalf("unchanged board wrote the source %d times", log.count("PutSource"))
	}
	if storedSource(t, f.store, src.SourceID).SyncPending {
		t.Fatal("unchanged board marked the sync pending")
	}
}

func TestNormalizationSkipsCounted(t *testing.T) {
	badURL := jobs.Posting{ExternalID: "3", Title: ptr("Engineer"), ApplyURL: ptr("not-a-url")}
	provider := &fakeProvider{postings: []jobs.Posting{{ExternalID: ""}, notifyPosting("2", "https://jobs.example/2"), badURL}}
	log := newCallLog()
	f := guardedFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, log)
	src := seedSource(t, f.store, sources.Greenhouse, "a", true)
	step := discovery.New(f.deps, f.cfg)
	if err := step.Run(t.Context(), &tick.Run{Mode: rg.Normal}); err != nil {
		t.Fatal(err)
	}
	if got := step.Result().Skipped; got != 2 {
		t.Fatalf("skipped postings: %d", got)
	}
	if outboxCount(t, f.store, f.now) != 1 {
		t.Fatalf("good posting not notified: %d", outboxCount(t, f.store, f.now))
	}
	provider.postings = []jobs.Posting{notifyPosting("2", "https://jobs.example/2")}
	redue(t, f.store, src.SourceID, f.now)
	if err := step.Run(t.Context(), &tick.Run{Mode: rg.Normal}); err != nil {
		t.Fatal(err)
	}
	if got := step.Result().Skipped; got != 0 {
		t.Fatalf("skip count not reset per run: %d", got)
	}
}

func TestFailedDeliveryKeepsIntentAndNeverReenqueues(t *testing.T) {
	provider := &fakeProvider{postings: []jobs.Posting{notifyPosting("1", "https://jobs.example/1")}}
	log := newCallLog()
	f := guardedFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, log)
	src := seedSource(t, f.store, sources.Greenhouse, "a", true)
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	page, err := f.store.ListDue(t.Context(), f.now.Add(time.Hour), 10, "")
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("outbox: %+v %v", page, err)
	}
	item := page.Items[0]
	claimed, err := f.store.Claim(t.Context(), item.DueAt, item.ID, item.Version)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.Fail(t.Context(), claimed.DueAt, claimed.ID, claimed.Version, f.now); err != nil {
		t.Fatal(err)
	}
	changed := notifyPosting("1", "https://jobs.example/1")
	changed.Description = ptr("Build different things.")
	provider.postings = []jobs.Posting{changed}
	redue(t, f.store, src.SourceID, f.now)
	if err := runStep(t, f); err != nil {
		t.Fatal(err)
	}
	if outboxCount(t, f.store, f.now) != 0 {
		t.Fatalf("failed notification re-enqueued: %d", outboxCount(t, f.store, f.now))
	}
	match, err := f.store.GetMatchByJob(t.Context(), userID, jobs.NewID(src.SourceID, "1"))
	if err != nil {
		t.Fatal(err)
	}
	if match.IntentID == nil || match.Notification == nil || match.Notification.Status != "failed" {
		t.Fatalf("failed intent not preserved: %+v", match)
	}
}
