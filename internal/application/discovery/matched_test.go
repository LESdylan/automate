package discovery_test

import (
	"errors"
	"strings"
	"testing"

	app "github.com/univers42/jobRadar42/internal/application"
	"github.com/univers42/jobRadar42/internal/domain/candidates"
	"github.com/univers42/jobRadar42/internal/domain/events"
	"github.com/univers42/jobRadar42/internal/domain/events/schematest"
	"github.com/univers42/jobRadar42/internal/domain/jobs"
	"github.com/univers42/jobRadar42/internal/domain/sources"
	rg "github.com/univers42/jobRadar42/pkg/resourcegovernor"
)

func TestMatchedOncePerUserAndVersion(t *testing.T) {
	provider := &fakeProvider{postings: []jobs.Posting{notifyPosting("1", "https://jobs.example/1")}}
	f := newFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, notifyProfile(), notifyPrefs())
	ctx := t.Context()
	profile, prefs := notifyProfile(), notifyPrefs()
	profile.UserID, prefs.UserID, prefs.AlertsEnabled = "u2", "u2", false
	if err := f.store.PutUser(ctx, candidates.User{UserID: "u2", TelegramUserID: "456", ChatID: ptr("456"), Enabled: true}, 0); err != nil {
		t.Fatal(err)
	}
	if err := f.store.PutProfile(ctx, profile, 0); err != nil {
		t.Fatal(err)
	}
	if err := f.store.PutPreferences(ctx, prefs, 0); err != nil {
		t.Fatal(err)
	}
	f.cfg.UserIDs = []string{userID, "u2"}
	src := seedSource(t, f.store, sources.Greenhouse, "a", true)
	f.run(t, rg.Normal)
	got := emitted(t, f, events.JobMatched)
	if len(got) != 2 {
		t.Fatalf("events = %d, want one per user", len(got))
	}
	schematest.Check(t, got...)
	job, err := f.store.GetJob(ctx, jobs.NewID(src.SourceID, "1"))
	if err != nil {
		t.Fatal(err)
	}
	users := map[string]any{}
	for _, e := range got {
		if e.UserID == nil || !strings.HasPrefix(e.IdempotencyKey, "job.matched/"+*e.UserID+"/"+job.JobID+"/"+job.ContentHash+"/") || e.CorrelationID != src.SourceID || e.ID != events.NewID(f.now, e.IdempotencyKey) {
			t.Fatalf("identity: %+v", e)
		}
		users[*e.UserID] = payloadOf(t, e)["notified"]
	}
	if users[userID] != true || users["u2"] != false {
		t.Fatalf("notified = %v", users)
	}
	redue(t, f.store, src.SourceID, f.now)
	f.run(t, rg.Normal)
	if again := emitted(t, f, events.JobMatched); len(again) != 2 {
		t.Fatalf("an unchanged posting appended events: %d", len(again))
	}
}

func TestMatchedOnlyWhenTheResultChanges(t *testing.T) {
	provider := &fakeProvider{postings: []jobs.Posting{notifyPosting("1", "https://jobs.example/1")}}
	f := newFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, notifyProfile(), notifyPrefs())
	src := seedSource(t, f.store, sources.Greenhouse, "a", true)
	f.run(t, rg.Normal)
	same := notifyPosting("1", "https://jobs.example/1")
	same.Description = ptr("Build different things.")
	provider.postings = []jobs.Posting{same}
	redue(t, f.store, src.SourceID, f.now)
	f.run(t, rg.Normal)
	if eventCount(t, f.store, events.JobUpdated) != 1 || eventCount(t, f.store, events.JobMatched) != 1 {
		t.Fatalf("updated %d, matched %d", eventCount(t, f.store, events.JobUpdated), eventCount(t, f.store, events.JobMatched))
	}
	profile, err := f.store.GetProfile(t.Context(), userID)
	if err != nil {
		t.Fatal(err)
	}
	profile.Skills = ptr([]string{"go"})
	if err := f.store.PutProfile(t.Context(), profile, profile.Version); err != nil {
		t.Fatal(err)
	}
	changed := notifyPosting("1", "https://jobs.example/1")
	changed.Description = ptr("Requirements: Go and Kubernetes required.")
	provider.postings = []jobs.Posting{changed}
	redue(t, f.store, src.SourceID, f.now)
	f.run(t, rg.Normal)
	got := emitted(t, f, events.JobMatched)
	if len(got) != 2 {
		t.Fatalf("events = %d, want one more for the new result", len(got))
	}
	schematest.Check(t, got...)
	if payloadOf(t, got[1])["notified"] != true {
		t.Fatal("the earlier notification intent was not reported")
	}
}

func TestMatchedSilentBaselineAndRejection(t *testing.T) {
	strict := notifyPrefs()
	strict.Locations, strict.RemotePolicies = &[]string{"lisbon"}, &[]string{"onsite"}
	for name, tc := range map[string]struct {
		prefs    candidates.UserPreferences
		baseline bool
	}{"silent baseline": {notifyPrefs(), false}, "rejected": {strict, true}} {
		t.Run(name, func(t *testing.T) {
			provider := &fakeProvider{postings: []jobs.Posting{notifyPosting("1", "https://jobs.example/1")}}
			f := newFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, notifyProfile(), tc.prefs)
			seedSource(t, f.store, sources.Greenhouse, "a", tc.baseline)
			f.run(t, rg.Normal)
			if matchCount(t, f.store) != 1 || eventCount(t, f.store, events.JobMatched) != 0 {
				t.Fatalf("matches %d, events %d", matchCount(t, f.store), eventCount(t, f.store, events.JobMatched))
			}
			page, err := f.store.ListMatches(t.Context(), userID, 10, "")
			if err != nil || page.Items[0].Rejected != (name == "rejected") {
				t.Fatalf("match = %+v, err = %v", page.Items, err)
			}
		})
	}
}

func TestMatchedSurvivesInterruption(t *testing.T) {
	for _, call := range []string{"AppendEvent", "PutMembership"} {
		t.Run(call, func(t *testing.T) {
			provider := &fakeProvider{postings: []jobs.Posting{notifyPosting("1", "https://jobs.example/1")}}
			log := newCallLog()
			f := guardedFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, log)
			src := seedSource(t, f.store, sources.Greenhouse, "a", true)
			log.hook = func(method string, _ int) error {
				if method == call {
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
			got := emitted(t, f, events.JobMatched)
			if len(got) != 1 || payloadOf(t, got[0])["notified"] != true {
				t.Fatalf("events after the replay = %+v", got)
			}
		})
	}
}
