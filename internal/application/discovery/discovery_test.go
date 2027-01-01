package discovery_test

import (
	"context"
	"errors"
	"testing"
	"time"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/application/discovery"
	"github.com/LESdylan/automate/internal/application/tick"
	"github.com/LESdylan/automate/internal/domain/candidates"
	"github.com/LESdylan/automate/internal/domain/events"
	"github.com/LESdylan/automate/internal/domain/jobs"
	"github.com/LESdylan/automate/internal/domain/matching"
	"github.com/LESdylan/automate/internal/domain/normalize"
	"github.com/LESdylan/automate/internal/domain/scheduling"
	"github.com/LESdylan/automate/internal/domain/sources"
	"github.com/LESdylan/automate/internal/infrastructure/httpfetch"
	"github.com/LESdylan/automate/internal/infrastructure/memory"
	"github.com/LESdylan/automate/internal/infrastructure/providers/fetcherr"
	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
)

const userID = "u1"

func epoch() time.Time { return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC) }

func ptr[T any](v T) *T { return &v }

type fakeProvider struct {
	postings    []jobs.Posting
	notModified bool
	stats       app.FetchStats
	err         error
	calls       int
}

func (f *fakeProvider) Fetch(ctx context.Context, _ sources.Source, cache sources.CacheState) ([]jobs.Posting, sources.CacheState, bool, app.FetchStats, error) {
	f.calls++
	if err := ctx.Err(); err != nil {
		return nil, cache, false, f.stats, err
	}
	if f.err != nil {
		return nil, cache, false, f.stats, f.err
	}
	if f.notModified {
		return nil, cache, true, f.stats, nil
	}
	return f.postings, sources.CacheState{SnapshotHash: ptr("snapshot")}, false, f.stats, nil
}

type fixture struct {
	store *memory.Store
	now   time.Time
	cfg   discovery.Config
	deps  discovery.Deps
}

func notifyProfile() candidates.CandidateProfile {
	return candidates.CandidateProfile{UserID: userID}
}

func notifyPrefs() candidates.UserPreferences {
	return candidates.UserPreferences{
		UserID:         userID,
		Locations:      &[]string{"paris"},
		RemotePolicies: &[]string{"remote"},
		AlertsEnabled:  true,
	}
}

func newFixture(t *testing.T, providers map[sources.Provider]app.Provider, profile candidates.CandidateProfile, prefs candidates.UserPreferences) fixture {
	t.Helper()
	now := epoch()
	store := memory.New(memory.FixedClock{Time: now})
	ctx := t.Context()
	if err := store.PutCompany(ctx, sources.Company{CompanyID: "co1", Name: "Acme"}, 0); err != nil {
		t.Fatal(err)
	}
	user := candidates.User{UserID: userID, TelegramUserID: "123", ChatID: ptr("123"), Enabled: true}
	if err := store.PutUser(ctx, user, 0); err != nil {
		t.Fatal(err)
	}
	if err := store.PutProfile(ctx, profile, 0); err != nil {
		t.Fatal(err)
	}
	if err := store.PutPreferences(ctx, prefs, 0); err != nil {
		t.Fatal(err)
	}
	cfg := discovery.Config{
		Policy:          scheduling.DefaultPolicy(),
		Lexicon:         normalize.DefaultLexicon(),
		Matching:        matching.DefaultConfig(),
		NotifyThreshold: 60,
		UserIDs:         []string{userID},
		SourceBudget:    0,
		MaxSources:      10,
	}
	deps := discovery.Deps{
		Sources:   store,
		Jobs:      store,
		Matches:   store,
		Outbox:    store,
		Events:    store,
		Providers: providers,
		Clock:     memory.FixedClock{Time: now},
		Jitter:    func() float64 { return 0.5 },
	}
	return fixture{store: store, now: now, cfg: cfg, deps: deps}
}

func (f fixture) run(t *testing.T, mode rg.OperatingMode) *tick.Run {
	t.Helper()
	step := discovery.New(f.deps, f.cfg)
	run := &tick.Run{Mode: mode}
	if err := step.Run(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	return run
}

func seedSource(t *testing.T, store *memory.Store, provider sources.Provider, token string, baseline bool) sources.Source {
	t.Helper()
	id, err := sources.NewID(provider, token)
	if err != nil {
		t.Fatal(err)
	}
	s := sources.Source{
		SourceID:         id,
		CompanyID:        "co1",
		CompanyName:      "Acme",
		Provider:         provider,
		Token:            token,
		Host:             "boards.example.com",
		Enabled:          true,
		Priority:         sources.High,
		State:            sources.Active,
		BaselineComplete: baseline,
	}
	if err := store.PutSource(t.Context(), s, 0); err != nil {
		t.Fatal(err)
	}
	return s
}

func notifyPosting(externalID, applyURL string) jobs.Posting {
	return jobs.Posting{
		ExternalID:  externalID,
		Title:       ptr("Engineer"),
		Description: ptr("Build things."),
		ApplyURL:    ptr(applyURL),
		Locations:   &[]string{"Paris"},
		Remote:      ptr(true),
	}
}

func redue(t *testing.T, store *memory.Store, id string, now time.Time) {
	t.Helper()
	s, err := store.GetSource(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	s.NextScheduledAt = ptr(now.Add(-time.Minute))
	if err := store.PutSource(t.Context(), s, s.Version); err != nil {
		t.Fatal(err)
	}
}

func outboxCount(t *testing.T, store *memory.Store, now time.Time) int {
	t.Helper()
	page, err := store.ListDue(t.Context(), now.Add(time.Hour), 100, "")
	if err != nil {
		t.Fatal(err)
	}
	return len(page.Items)
}

func matchCount(t *testing.T, store *memory.Store) int {
	t.Helper()
	page, err := store.ListMatches(t.Context(), userID, 100, "")
	if err != nil {
		t.Fatal(err)
	}
	return len(page.Items)
}

func eventCount(t *testing.T, store *memory.Store, kind events.Type) int {
	t.Helper()
	page, err := store.ListEvents(t.Context(), "", 100, "")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range page.Items {
		if e.Type == kind {
			n++
		}
	}
	return n
}

func memberJobIDs(t *testing.T, store *memory.Store, sourceIDs ...string) map[string]bool {
	t.Helper()
	ids := make(map[string]bool)
	for _, sid := range sourceIDs {
		page, err := store.ListMemberships(t.Context(), sid, 100, "")
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range page.Items {
			ids[m.JobID] = true
		}
	}
	return ids
}

func membership(t *testing.T, store *memory.Store, sourceID, externalID string) sources.Membership {
	t.Helper()
	page, err := store.ListMemberships(t.Context(), sourceID, 100, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range page.Items {
		if m.ExternalID == externalID {
			return m
		}
	}
	t.Fatalf("membership %s/%s not found", sourceID, externalID)
	return sources.Membership{}
}

func TestNewJobNotifies(t *testing.T) {
	provider := &fakeProvider{postings: []jobs.Posting{notifyPosting("1", "https://jobs.example/1")}}
	f := newFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, notifyProfile(), notifyPrefs())
	src := seedSource(t, f.store, sources.Greenhouse, "a", true)
	f.run(t, rg.Normal)
	if matchCount(t, f.store) != 1 {
		t.Fatalf("matches: %d", matchCount(t, f.store))
	}
	if outboxCount(t, f.store, f.now) != 1 {
		t.Fatalf("outbox: %d", outboxCount(t, f.store, f.now))
	}
	if eventCount(t, f.store, events.JobDiscovered) != 1 {
		t.Fatalf("discovered events: %d", eventCount(t, f.store, events.JobDiscovered))
	}
	if len(memberJobIDs(t, f.store, src.SourceID)) != 1 {
		t.Fatalf("jobs: %d", len(memberJobIDs(t, f.store, src.SourceID)))
	}
}

func TestSameFetchTwice(t *testing.T) {
	provider := &fakeProvider{postings: []jobs.Posting{notifyPosting("1", "https://jobs.example/1")}}
	f := newFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, notifyProfile(), notifyPrefs())
	src := seedSource(t, f.store, sources.Greenhouse, "a", true)
	f.run(t, rg.Normal)
	redue(t, f.store, src.SourceID, f.now)
	f.run(t, rg.Normal)
	if outboxCount(t, f.store, f.now) != 1 {
		t.Fatalf("second fetch produced another item: %d", outboxCount(t, f.store, f.now))
	}
}

func TestRestartNoSecondItem(t *testing.T) {
	provider := &fakeProvider{postings: []jobs.Posting{notifyPosting("1", "https://jobs.example/1")}}
	f := newFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, notifyProfile(), notifyPrefs())
	src := seedSource(t, f.store, sources.Greenhouse, "a", true)
	f.run(t, rg.Normal)
	redue(t, f.store, src.SourceID, f.now)
	restarted := discovery.New(f.deps, f.cfg)
	if err := restarted.Run(t.Context(), &tick.Run{Mode: rg.Normal}); err != nil {
		t.Fatal(err)
	}
	if outboxCount(t, f.store, f.now) != 1 {
		t.Fatalf("restart produced another item: %d", outboxCount(t, f.store, f.now))
	}
}

func TestBaselineSilentThenNotifies(t *testing.T) {
	provider := &fakeProvider{postings: []jobs.Posting{notifyPosting("1", "https://jobs.example/1")}}
	f := newFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, notifyProfile(), notifyPrefs())
	src := seedSource(t, f.store, sources.Greenhouse, "a", false)
	f.run(t, rg.Normal)
	if outboxCount(t, f.store, f.now) != 0 {
		t.Fatalf("baseline enqueued: %d", outboxCount(t, f.store, f.now))
	}
	if eventCount(t, f.store, events.JobDiscovered) != 0 {
		t.Fatalf("baseline emitted event: %d", eventCount(t, f.store, events.JobDiscovered))
	}
	if len(memberJobIDs(t, f.store, src.SourceID)) != 1 {
		t.Fatalf("baseline did not store job")
	}
	stored, err := f.store.GetSource(t.Context(), src.SourceID)
	if err != nil || !stored.BaselineComplete {
		t.Fatalf("baseline not marked complete: %+v %v", stored, err)
	}
	redue(t, f.store, src.SourceID, f.now)
	provider.postings = append(provider.postings, notifyPosting("2", "https://jobs.example/2"))
	f.run(t, rg.Normal)
	if outboxCount(t, f.store, f.now) != 1 {
		t.Fatalf("new job after baseline not notified: %d", outboxCount(t, f.store, f.now))
	}
}

func TestChangedContentNoSecondNotification(t *testing.T) {
	provider := &fakeProvider{postings: []jobs.Posting{notifyPosting("1", "https://jobs.example/1")}}
	f := newFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, notifyProfile(), notifyPrefs())
	src := seedSource(t, f.store, sources.Greenhouse, "a", true)
	f.run(t, rg.Normal)
	jobID := jobs.NewID(src.SourceID, "1")
	before, err := f.store.GetJob(t.Context(), jobID)
	if err != nil {
		t.Fatal(err)
	}
	redue(t, f.store, src.SourceID, f.now)
	changed := notifyPosting("1", "https://jobs.example/1")
	changed.Description = ptr("Build different things.")
	provider.postings = []jobs.Posting{changed}
	f.run(t, rg.Normal)
	after, err := f.store.GetJob(t.Context(), jobID)
	if err != nil {
		t.Fatal(err)
	}
	if after.ContentHash == before.ContentHash {
		t.Fatalf("job content not updated")
	}
	if outboxCount(t, f.store, f.now) != 1 {
		t.Fatalf("changed job re-notified: %d", outboxCount(t, f.store, f.now))
	}
	if eventCount(t, f.store, events.JobUpdated) != 1 {
		t.Fatalf("updated events: %d", eventCount(t, f.store, events.JobUpdated))
	}
}

func TestClosing(t *testing.T) {
	for _, tc := range []struct {
		name       string
		second     func(p *fakeProvider)
		wantClosed bool
	}{
		{"complete absence closes", func(p *fakeProvider) { p.postings = nil }, true},
		{"error does not close", func(p *fakeProvider) { p.err = errors.New("boom") }, false},
		{"not modified does not close", func(p *fakeProvider) { p.notModified = true }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider := &fakeProvider{postings: []jobs.Posting{notifyPosting("1", "https://jobs.example/1")}}
			f := newFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, notifyProfile(), notifyPrefs())
			src := seedSource(t, f.store, sources.Greenhouse, "a", true)
			f.run(t, rg.Normal)
			jobID := jobs.NewID(src.SourceID, "1")
			redue(t, f.store, src.SourceID, f.now)
			tc.second(provider)
			f.run(t, rg.Normal)
			assertClosingOutcome(t, f, src.SourceID, jobID, tc.wantClosed)
		})
	}
}

func assertClosingOutcome(t *testing.T, f fixture, sourceID, jobID string, wantClosed bool) {
	t.Helper()
	member := membership(t, f.store, sourceID, "1")
	job, err := f.store.GetJob(t.Context(), jobID)
	if wantClosed {
		if err != nil || member.State != "expired" || job.Status != jobs.Expired {
			t.Fatalf("not closed: member %+v job %+v err %v", member, job, err)
		}
		if eventCount(t, f.store, events.JobExpired) != 1 {
			t.Fatalf("closed events: %d", eventCount(t, f.store, events.JobExpired))
		}
		return
	}
	if err != nil || member.State != "active" || job.Status != jobs.Active {
		t.Fatalf("closed unexpectedly: member %+v job %+v err %v", member, job, err)
	}
}

func TestProviderErrorBackoffAndOtherSources(t *testing.T) {
	failing := &fakeProvider{err: &fetcherr.Error{Provider: "greenhouse", Kind: httpfetch.Transient, Err: errors.New("boom")}}
	ok := &fakeProvider{postings: []jobs.Posting{notifyPosting("1", "https://jobs.example/1")}}
	f := newFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: failing, sources.Lever: ok}, notifyProfile(), notifyPrefs())
	bad := seedSource(t, f.store, sources.Greenhouse, "a", true)
	good := seedSource(t, f.store, sources.Lever, "b", true)
	f.run(t, rg.Normal)
	failed, err := f.store.GetSource(t.Context(), bad.SourceID)
	if err != nil {
		t.Fatal(err)
	}
	if failed.FailureCount != 1 || failed.State != sources.Backoff {
		t.Fatalf("backoff not applied: %+v", failed)
	}
	if failed.NextScheduledAt == nil || !failed.NextScheduledAt.After(f.now) {
		t.Fatalf("next schedule not deferred: %+v", failed.NextScheduledAt)
	}
	if eventCount(t, f.store, events.SourceFailed) != 1 {
		t.Fatalf("source.failed events: %d", eventCount(t, f.store, events.SourceFailed))
	}
	if len(memberJobIDs(t, f.store, good.SourceID)) != 1 {
		t.Fatalf("other source not processed")
	}
}

func TestBreakerOpenNotFetched(t *testing.T) {
	provider := &fakeProvider{postings: []jobs.Posting{notifyPosting("1", "https://jobs.example/1")}}
	f := newFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, notifyProfile(), notifyPrefs())
	seedSource(t, f.store, sources.Greenhouse, "a", true)
	src, err := f.store.GetSource(t.Context(), "greenhouse:a")
	if err != nil {
		t.Fatal(err)
	}
	src.State = sources.Open
	src.FailureCount = 5
	src.LastAttemptedAt = ptr(f.now)
	if err := f.store.PutSource(t.Context(), src, src.Version); err != nil {
		t.Fatal(err)
	}
	f.run(t, rg.Normal)
	if provider.calls != 0 {
		t.Fatalf("open source fetched: %d", provider.calls)
	}
}

func TestDeadlineLeavesSourcesDue(t *testing.T) {
	provider := &fakeProvider{postings: []jobs.Posting{notifyPosting("1", "https://jobs.example/1")}}
	f := newFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, notifyProfile(), notifyPrefs())
	a := seedSource(t, f.store, sources.Greenhouse, "a", true)
	b := seedSource(t, f.store, sources.Greenhouse, "b", true)
	f.cfg.SourceBudget = time.Hour
	step := discovery.New(f.deps, f.cfg)
	if err := step.Run(t.Context(), &tick.Run{Mode: rg.Normal}); err != nil {
		t.Fatal(err)
	}
	if provider.calls != 0 {
		t.Fatalf("fetched past deadline: %d", provider.calls)
	}
	for _, id := range []string{a.SourceID, b.SourceID} {
		s, err := f.store.GetSource(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		if s.NextScheduledAt != nil || s.LastAttemptedAt != nil {
			t.Fatalf("source touched: %+v", s)
		}
	}
}

func TestDuplicateAcrossBoards(t *testing.T) {
	shared := "https://jobs.example/1"
	greenhouse := &fakeProvider{postings: []jobs.Posting{notifyPosting("1", shared)}}
	lever := &fakeProvider{postings: []jobs.Posting{notifyPosting("9", shared)}}
	f := newFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: greenhouse, sources.Lever: lever}, notifyProfile(), notifyPrefs())
	a := seedSource(t, f.store, sources.Greenhouse, "a", true)
	b := seedSource(t, f.store, sources.Lever, "b", true)
	f.run(t, rg.Normal)
	if got := len(memberJobIDs(t, f.store, a.SourceID, b.SourceID)); got != 1 {
		t.Fatalf("canonical jobs: %d", got)
	}
	if outboxCount(t, f.store, f.now) != 1 {
		t.Fatalf("notifications: %d", outboxCount(t, f.store, f.now))
	}
}

func TestNotNotified(t *testing.T) {
	for _, tc := range []struct {
		name    string
		profile candidates.CandidateProfile
		posting jobs.Posting
	}{
		{
			name:    "below threshold",
			profile: notifyProfile(),
			posting: jobs.Posting{ExternalID: "1", Title: ptr("Engineer"), Description: ptr("Build things."), ApplyURL: ptr("https://jobs.example/1")},
		},
		{
			name:    "hard incompatibility",
			profile: candidates.CandidateProfile{UserID: userID, AcceptedSeniorityLevels: []string{"junior"}},
			posting: jobs.Posting{ExternalID: "1", Title: ptr("Senior Engineer"), Description: ptr("Build things."), ApplyURL: ptr("https://jobs.example/1"), Locations: &[]string{"Paris"}, Remote: ptr(true)},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider := &fakeProvider{postings: []jobs.Posting{tc.posting}}
			f := newFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, tc.profile, notifyPrefs())
			src := seedSource(t, f.store, sources.Greenhouse, "a", true)
			f.run(t, rg.Normal)
			if len(memberJobIDs(t, f.store, src.SourceID)) != 1 {
				t.Fatalf("job not stored")
			}
			if matchCount(t, f.store) != 1 {
				t.Fatalf("match not stored")
			}
			if outboxCount(t, f.store, f.now) != 0 {
				t.Fatalf("notified despite ineligible: %d", outboxCount(t, f.store, f.now))
			}
		})
	}
}

func TestMalformedPostingDoesNotStopRest(t *testing.T) {
	malformed := jobs.Posting{ExternalID: ""}
	provider := &fakeProvider{postings: []jobs.Posting{malformed, notifyPosting("2", "https://jobs.example/2")}}
	f := newFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, notifyProfile(), notifyPrefs())
	src := seedSource(t, f.store, sources.Greenhouse, "a", true)
	f.run(t, rg.Normal)
	if len(memberJobIDs(t, f.store, src.SourceID)) != 1 {
		t.Fatalf("good posting not processed")
	}
	if outboxCount(t, f.store, f.now) != 1 {
		t.Fatalf("good posting not notified: %d", outboxCount(t, f.store, f.now))
	}
}

func TestCountersReported(t *testing.T) {
	provider := &fakeProvider{
		postings: []jobs.Posting{notifyPosting("1", "https://jobs.example/1")},
		stats:    app.FetchStats{Requests: 2, BytesIn: 100, BytesOut: 10},
	}
	f := newFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, notifyProfile(), notifyPrefs())
	seedSource(t, f.store, sources.Greenhouse, "a", true)
	run := f.run(t, rg.Normal)
	counts := run.Counters.Snapshot()
	if counts.Requests != 2 || counts.BytesIn != 100 || counts.BytesOut != 10 || counts.Items < 1 {
		t.Fatalf("counters: %+v", counts)
	}
}

func TestUnregisteredProviderFails(t *testing.T) {
	f := newFixture(t, map[sources.Provider]app.Provider{}, notifyProfile(), notifyPrefs())
	src := seedSource(t, f.store, sources.Greenhouse, "a", true)
	f.run(t, rg.Normal)
	failed, err := f.store.GetSource(t.Context(), src.SourceID)
	if err != nil {
		t.Fatal(err)
	}
	if failed.FailureCount != 1 {
		t.Fatalf("unregistered provider not recorded as failure: %+v", failed)
	}
	if eventCount(t, f.store, events.SourceFailed) != 1 {
		t.Fatalf("source.failed events: %d", eventCount(t, f.store, events.SourceFailed))
	}
}

func TestPausedFetchesNothing(t *testing.T) {
	provider := &fakeProvider{postings: []jobs.Posting{notifyPosting("1", "https://jobs.example/1")}}
	f := newFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, notifyProfile(), notifyPrefs())
	seedSource(t, f.store, sources.Greenhouse, "a", true)
	f.run(t, rg.Paused)
	if provider.calls != 0 {
		t.Fatalf("paused mode fetched: %d", provider.calls)
	}
}

func TestBecomesNotifyWorthyFirstTime(t *testing.T) {
	below := jobs.Posting{ExternalID: "1", Title: ptr("Engineer"), Description: ptr("Build things."), ApplyURL: ptr("https://jobs.example/1")}
	provider := &fakeProvider{postings: []jobs.Posting{below}}
	f := newFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, notifyProfile(), notifyPrefs())
	src := seedSource(t, f.store, sources.Greenhouse, "a", true)
	f.run(t, rg.Normal)
	if outboxCount(t, f.store, f.now) != 0 {
		t.Fatalf("below-threshold job notified: %d", outboxCount(t, f.store, f.now))
	}
	redue(t, f.store, src.SourceID, f.now)
	provider.postings = []jobs.Posting{notifyPosting("1", "https://jobs.example/1")}
	f.run(t, rg.Normal)
	if outboxCount(t, f.store, f.now) != 1 {
		t.Fatalf("job becoming notify-worthy was not notified: %d", outboxCount(t, f.store, f.now))
	}
}

type blockingProvider struct{ calls int }

func (b *blockingProvider) Fetch(ctx context.Context, _ sources.Source, cache sources.CacheState) ([]jobs.Posting, sources.CacheState, bool, app.FetchStats, error) {
	b.calls++
	<-ctx.Done()
	return nil, cache, false, app.FetchStats{}, ctx.Err()
}

func TestContextDeadlineDoesNotRecordFailure(t *testing.T) {
	provider := &blockingProvider{}
	f := newFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, notifyProfile(), notifyPrefs())
	src := seedSource(t, f.store, sources.Greenhouse, "a", true)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	step := discovery.New(f.deps, f.cfg)
	err := step.Run(ctx, &tick.Run{Mode: rg.Normal})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline, got %v", err)
	}
	stored, err := f.store.GetSource(t.Context(), src.SourceID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.FailureCount != 0 || stored.LastAttemptedAt != nil {
		t.Fatalf("cut-off source recorded as failure: %+v", stored)
	}
}

func TestOldPostingIsStoredAndMatchedWithoutNotification(t *testing.T) {
	for _, tc := range []struct {
		name       string
		maxAgeDays int
		ageDays    int
		wantOutbox int
	}{
		{"older than max age", 30, 31, 0},
		{"within max age", 30, 30, 1},
		{"zero disables max age", 0, 90, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, nil, notifyProfile(), notifyPrefs())
			f.cfg.MaxPostingAgeDays = tc.maxAgeDays
			p := notifyPosting("1", "https://jobs.example/1")
			pub := f.now.Add(-time.Duration(tc.ageDays) * 24 * time.Hour)
			p.PublishedAt = &pub
			f.deps.Providers = map[sources.Provider]app.Provider{sources.Greenhouse: &fakeProvider{postings: []jobs.Posting{p}}}
			seedSource(t, f.store, sources.Greenhouse, "a", true)
			f.run(t, rg.Normal)
			if outboxCount(t, f.store, f.now) != tc.wantOutbox {
				t.Fatalf("outbox = %d, want %d", outboxCount(t, f.store, f.now), tc.wantOutbox)
			}
			matches, err := f.store.ListMatches(t.Context(), "u1", 10, "")
			if err != nil {
				t.Fatal(err)
			}
			if len(matches.Items) != 1 {
				t.Fatalf("matches = %d, want 1", len(matches.Items))
			}
		})
	}
}
