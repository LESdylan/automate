package discovery_test

import (
	"fmt"
	"testing"
	"time"

	app "github.com/univers42/jobRadar42/internal/application"
	"github.com/univers42/jobRadar42/internal/domain/candidates"
	"github.com/univers42/jobRadar42/internal/domain/events"
	"github.com/univers42/jobRadar42/internal/domain/jobs"
	"github.com/univers42/jobRadar42/internal/domain/sources"
	rg "github.com/univers42/jobRadar42/pkg/resourcegovernor"
)

func addUser(t *testing.T, f *fixture, id, chat string, enabled bool, titles ...string) {
	t.Helper()
	if err := f.store.PutUser(t.Context(), candidates.User{UserID: id, TelegramUserID: chat, ChatID: ptr(chat), Enabled: enabled}, 0); err != nil {
		t.Fatal(err)
	}
	profile, prefs := notifyProfile(), notifyPrefs()
	profile.UserID, prefs.UserID = id, id
	if len(titles) > 0 {
		profile.Titles = &titles
	}
	if err := f.store.PutProfile(t.Context(), profile, 0); err != nil {
		t.Fatal(err)
	}
	if err := f.store.PutPreferences(t.Context(), prefs, 0); err != nil {
		t.Fatal(err)
	}
	f.cfg.UserIDs = append(f.cfg.UserIDs, id)
	f.cfg.Prefilter = true
}

func userMatches(t *testing.T, f fixture, id string) []candidates.JobMatch {
	t.Helper()
	page, err := f.store.ListMatches(t.Context(), id, 100, "")
	if err != nil {
		t.Fatal(err)
	}
	return page.Items
}

func queuedFor(t *testing.T, f fixture, id string) int {
	t.Helper()
	page, err := f.store.ListDue(t.Context(), f.now.Add(48*time.Hour), 100, "")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, item := range page.Items {
		if item.UserID == id {
			n++
		}
	}
	return n
}

func titledPostings(n int, title string) []jobs.Posting {
	out := make([]jobs.Posting, n)
	for i := range out {
		out[i] = notifyPosting(fmt.Sprintf("%s-%d", title, i), fmt.Sprintf("https://example.com/%s/%d", title, i))
		out[i].Title = ptr(fmt.Sprintf("%s %d", title, i))
	}
	return out
}

func TestUsersShareOneFetch(t *testing.T) {
	for _, extra := range []int{0, 2} {
		provider := &fakeProvider{postings: titledPostings(2, "engineer")}
		f := newFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, notifyProfile(), notifyPrefs())
		for i := range extra {
			addUser(t, &f, fmt.Sprintf("extra%d", i), fmt.Sprintf("90%d", i), true)
		}
		seedSource(t, f.store, sources.Greenhouse, "acme", true)
		f.run(t, rg.Normal)
		if provider.calls != 1 {
			t.Errorf("%d extra users: %d fetches", extra, provider.calls)
		}
		for _, id := range f.cfg.UserIDs {
			if got := queuedFor(t, f, id); got != 2 {
				t.Errorf("%s queued %d, want 2", id, got)
			}
		}
	}
}

func TestPrefilteredPairStoresNoMatch(t *testing.T) {
	provider := &fakeProvider{postings: titledPostings(1, "engineer")}
	f := newFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, notifyProfile(), notifyPrefs())
	addUser(t, &f, "designer", "900", true, "product designer")
	seedSource(t, f.store, sources.Greenhouse, "acme", true)
	log := newCallLog()
	f.deps.Matches = &guardedStore{Store: f.store, log: log}
	f.run(t, rg.Normal)
	if got := len(userMatches(t, f, "designer")); got != 0 {
		t.Errorf("a skipped pair stored %d matches", got)
	}
	if got := log.count("GetMatchByJob"); got != 1 {
		t.Errorf("match reads = %d, want one for the interested user", got)
	}
	if got := queuedFor(t, f, userID); got != 1 {
		t.Errorf("interested user queued %d", got)
	}
}

func TestPrefilterStillWithdrawsAStaleMatch(t *testing.T) {
	provider := &fakeProvider{postings: titledPostings(1, "engineer")}
	f := newFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, notifyProfile(), notifyPrefs())
	addUser(t, &f, "builder", "900", true, "engineer")
	src := seedSource(t, f.store, sources.Greenhouse, "acme", true)
	f.run(t, rg.Normal)
	if got := userMatches(t, f, "builder"); len(got) != 1 || got[0].Rejected {
		t.Fatalf("matches = %+v", got)
	}
	provider.postings[0].Title = ptr("Office Manager")
	redue(t, f.store, src.SourceID, f.now)
	f.run(t, rg.Normal)
	if got := userMatches(t, f, "builder"); len(got) != 1 || !got[0].Rejected {
		t.Errorf("the stored match was not re-evaluated: %+v", got)
	}
}

func TestDisabledUserCostsNoMatching(t *testing.T) {
	provider := &fakeProvider{postings: titledPostings(3, "engineer")}
	f := newFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, notifyProfile(), notifyPrefs())
	addUser(t, &f, "off", "900", false)
	seedSource(t, f.store, sources.Greenhouse, "acme", true)
	log := newCallLog()
	f.deps.Matches = &guardedStore{Store: f.store, log: log}
	f.run(t, rg.Normal)
	if got := len(userMatches(t, f, "off")) + queuedFor(t, f, "off"); got != 0 {
		t.Errorf("the disabled user got %d records", got)
	}
	if got := log.count("GetProfile"); got != 1 {
		t.Errorf("profiles read = %d, want one", got)
	}
}

func TestUsersAreLoadedOncePerTick(t *testing.T) {
	provider := &fakeProvider{postings: titledPostings(2, "engineer")}
	f := newFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider, sources.Lever: provider}, notifyProfile(), notifyPrefs())
	seedSource(t, f.store, sources.Greenhouse, "acme", true)
	seedSource(t, f.store, sources.Lever, "acme", true)
	log := newCallLog()
	f.deps.Matches = &guardedStore{Store: f.store, log: log}
	f.run(t, rg.Normal)
	if got := log.count("GetUser"); got != 1 {
		t.Errorf("user reads = %d, want one for the tick", got)
	}
}

func TestMatchBudgetDefersTheRest(t *testing.T) {
	provider := &fakeProvider{postings: append(titledPostings(5, "engineer"), titledPostings(2, "designer")...)}
	f := newFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, notifyProfile(), notifyPrefs())
	addUser(t, &f, "designer", "900", true, "designer")
	f.cfg.MaxMatchesPerUser = 3
	src := seedSource(t, f.store, sources.Greenhouse, "acme", true)
	want := []int{3, 6, 7, 7}
	for i, total := range want {
		f.run(t, rg.Normal)
		if got := len(userMatches(t, f, userID)); got != total {
			t.Fatalf("tick %d: broad user has %d matches, want %d", i+1, got, total)
		}
		if got := queuedFor(t, f, userID); got != total {
			t.Fatalf("tick %d: broad user has %d notices, want %d", i+1, got, total)
		}
		if got := len(userMatches(t, f, "designer")); got != 2 {
			t.Fatalf("tick %d: the unaffected user has %d matches, want 2", i+1, got)
		}
		stored := storedSource(t, f.store, src.SourceID)
		if stored.FailureCount != 0 || stored.State != sources.Active || !stored.BaselineComplete {
			t.Fatalf("tick %d: waiting for budget counted as a failure: %+v", i+1, stored)
		}
		if pending := total < 7; stored.SyncPending != pending {
			t.Fatalf("tick %d: sync pending = %v, want %v", i+1, stored.SyncPending, pending)
		}
		redue(t, f.store, src.SourceID, f.now)
	}
	for _, match := range userMatches(t, f, userID) {
		if match.Version != 2 {
			t.Errorf("match %s was rewritten: version %d, want 2 after its notice", match.JobID, match.Version)
		}
	}
}

func TestDeferredBaselineStaysSilent(t *testing.T) {
	provider := &fakeProvider{postings: titledPostings(4, "engineer")}
	f := newFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, notifyProfile(), notifyPrefs())
	f.cfg.MaxMatchesPerUser = 3
	src := seedSource(t, f.store, sources.Greenhouse, "acme", false)
	f.run(t, rg.Normal)
	provider.postings = append(provider.postings, titledPostings(1, "analyst")...)
	redue(t, f.store, src.SourceID, f.now)
	f.run(t, rg.Normal)
	if got := len(userMatches(t, f, userID)); got != 5 {
		t.Errorf("matches = %d, want 5", got)
	}
	if got := queuedFor(t, f, userID); got != 1 {
		t.Errorf("notices = %d, want only the job published after the baseline", got)
	}
}

func TestMatchBudgetSpansSources(t *testing.T) {
	provider := &fakeProvider{postings: titledPostings(2, "engineer")}
	other := &fakeProvider{postings: titledPostings(2, "designer")}
	f := newFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider, sources.Lever: other}, notifyProfile(), notifyPrefs())
	f.cfg.MaxMatchesPerUser = 3
	seedSource(t, f.store, sources.Greenhouse, "acme", true)
	seedSource(t, f.store, sources.Lever, "acme", true)
	f.run(t, rg.Normal)
	if got := len(userMatches(t, f, userID)); got != 3 {
		t.Errorf("matches in one tick = %d, want 3", got)
	}
}

func TestEachUserHasTheirOwnThreshold(t *testing.T) {
	provider := &fakeProvider{postings: titledPostings(2, "engineer")}
	f := newFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, notifyProfile(), notifyPrefs())
	addUser(t, &f, "strict", "900", true)
	prefs, err := f.store.GetPreferences(t.Context(), "strict")
	if err != nil {
		t.Fatal(err)
	}
	prefs.Threshold = 100
	if err := f.store.PutPreferences(t.Context(), prefs, prefs.Version); err != nil {
		t.Fatal(err)
	}
	seedSource(t, f.store, sources.Greenhouse, "acme", true)
	f.run(t, rg.Normal)
	if got := queuedFor(t, f, userID); got != 2 {
		t.Errorf("default threshold queued %d, want 2", got)
	}
	if got := len(userMatches(t, f, "strict")); got != 2 {
		t.Errorf("strict user has %d matches, want 2", got)
	}
	if got := queuedFor(t, f, "strict"); got != 0 {
		t.Errorf("strict user queued %d, want 0", got)
	}
	for _, e := range emitted(t, f, events.JobMatched) {
		want := map[string]any{"threshold": float64(60), "notified": true}
		if e.UserID != nil && *e.UserID == "strict" {
			want = map[string]any{"threshold": float64(100), "notified": false}
		}
		payload := payloadOf(t, e)
		if payload["threshold"] != want["threshold"] || payload["notified"] != want["notified"] {
			t.Errorf("event for %v: threshold %v, notified %v", e.UserID, payload["threshold"], payload["notified"])
		}
	}
}
