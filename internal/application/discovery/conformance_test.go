package discovery_test

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/domain/events"
	"github.com/LESdylan/automate/internal/domain/events/schematest"
	"github.com/LESdylan/automate/internal/domain/jobs"
	"github.com/LESdylan/automate/internal/domain/sources"
	"github.com/LESdylan/automate/internal/infrastructure/httpfetch"
	"github.com/LESdylan/automate/internal/infrastructure/providers/fetcherr"
	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
)

func emitted(t *testing.T, f fixture, kind events.Type) []events.Envelope {
	t.Helper()
	page, err := f.store.ListEvents(t.Context(), "", 100, "")
	if err != nil {
		t.Fatal(err)
	}
	var out []events.Envelope
	for _, e := range page.Items {
		if e.Type == kind {
			out = append(out, e)
		}
	}
	return out
}

func payloadOf(t *testing.T, e events.Envelope) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(e.Payload, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func assertIdentity(t *testing.T, e events.Envelope, key, correlation string, f fixture) {
	t.Helper()
	if e.ID != events.NewID(f.now, key) || e.IdempotencyKey != key || e.CorrelationID != correlation {
		t.Fatalf("identity changed: id %q key %q correlation %q", e.ID, e.IdempotencyKey, e.CorrelationID)
	}
}

func changedFields(t *testing.T, e events.Envelope) []string {
	t.Helper()
	var out struct {
		Fields []string `json:"changed_fields"`
	}
	if err := json.Unmarshal(e.Payload, &out); err != nil {
		t.Fatal(err)
	}
	return out.Fields
}

func TestJobLifecycleEventsConform(t *testing.T) {
	first := notifyPosting("1", "https://jobs.example/1")
	provider := &fakeProvider{postings: []jobs.Posting{first}}
	f := newFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, notifyProfile(), notifyPrefs())
	src := seedSource(t, f.store, sources.Greenhouse, "a", true)
	jobID := jobs.NewID(src.SourceID, "1")
	step := func(postings ...jobs.Posting) {
		provider.postings = postings
		f.run(t, rg.Normal)
		redue(t, f.store, src.SourceID, f.now)
	}
	step(first)
	job, err := f.store.GetJob(t.Context(), jobID)
	if err != nil {
		t.Fatal(err)
	}
	discovered := emitted(t, f, events.JobDiscovered)
	schematest.Check(t, discovered...)
	assertIdentity(t, discovered[0], "job.discovered/"+jobID+"/"+job.ContentHash, src.SourceID, f)

	changed := first
	changed.Title = ptr("Staff Engineer")
	step(changed)
	updated := emitted(t, f, events.JobUpdated)
	schematest.Check(t, updated...)
	if payloadOf(t, updated[0])["previous_content_hash"] != job.ContentHash || !slices.Contains(changedFields(t, updated[0]), "title") {
		t.Fatalf("update payload = %s", updated[0].Payload)
	}

	step()
	expired := emitted(t, f, events.JobExpired)
	schematest.Check(t, expired...)

	changed.Title = ptr("Principal Engineer")
	step(changed)
	reopened := emitted(t, f, events.JobUpdated)
	if len(reopened) != 2 {
		t.Fatalf("updates = %d, want 2", len(reopened))
	}
	schematest.Check(t, reopened...)
}

func TestReactivationEventsConform(t *testing.T) {
	for name, alias := range map[string]bool{"unchanged member": false, "reappearing alias": true} {
		t.Run(name, func(t *testing.T) {
			assertReactivationConforms(t, alias)
		})
	}
}

func assertReactivationConforms(t *testing.T, alias bool) {
	t.Helper()
	posting := notifyPosting("1", "https://jobs.example/1")
	first := &fakeProvider{postings: []jobs.Posting{posting}}
	second := &fakeProvider{}
	if alias {
		second.postings = []jobs.Posting{posting}
	}
	f := newFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: first, sources.Lever: second}, notifyProfile(), notifyPrefs())
	a := seedSource(t, f.store, sources.Greenhouse, "a", true)
	b := seedSource(t, f.store, sources.Lever, "b", true)
	run := func() {
		f.run(t, rg.Normal)
		redue(t, f.store, a.SourceID, f.now)
		redue(t, f.store, b.SourceID, f.now)
	}
	run()
	if alias {
		first.postings, second.postings = nil, nil
		run()
		second.postings = []jobs.Posting{posting}
	} else {
		expireAndMarkPending(t, f, a.SourceID, jobs.NewID(a.SourceID, "1"))
	}
	run()
	updated := emitted(t, f, events.JobUpdated)
	schematest.Check(t, updated...)
	if !slices.Equal(changedFields(t, updated[0]), []string{"status"}) {
		t.Fatalf("payload = %s", updated[0].Payload)
	}
}

func expireAndMarkPending(t *testing.T, f fixture, sourceID, jobID string) {
	t.Helper()
	job, err := f.store.GetJob(t.Context(), jobID)
	if err != nil {
		t.Fatal(err)
	}
	job.Status, job.ExpiredAt = jobs.Expired, &f.now
	if err := f.store.PutJob(t.Context(), job, job.Version); err != nil {
		t.Fatal(err)
	}
	src, err := f.store.GetSource(t.Context(), sourceID)
	if err != nil {
		t.Fatal(err)
	}
	src.SyncPending = true
	if err := f.store.PutSource(t.Context(), src, src.Version); err != nil {
		t.Fatal(err)
	}
}

func TestJobEventWithoutHonestValuesIsNotEmitted(t *testing.T) {
	posting := notifyPosting("1", "https://jobs.example/1")
	posting.ApplyURL = nil
	provider := &fakeProvider{postings: []jobs.Posting{posting}}
	f := newFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, notifyProfile(), notifyPrefs())
	src := seedSource(t, f.store, sources.Greenhouse, "a", true)
	f.run(t, rg.Normal)
	if got := emitted(t, f, events.JobDiscovered); len(got) != 0 {
		t.Fatalf("discovered = %d, want none without a canonical URL", len(got))
	}
	if membership(t, f.store, src.SourceID, "1").PendingMatch {
		t.Fatal("membership left pending")
	}
}

func TestResumedMatchEvents(t *testing.T) {
	for name, version := range map[string]int{"first version is discovered": 1, "lost previous version emits nothing": 2} {
		t.Run(name, func(t *testing.T) {
			assertResumedMatchEvents(t, version)
		})
	}
}

func assertResumedMatchEvents(t *testing.T, version int) {
	t.Helper()
	posting := notifyPosting("1", "https://jobs.example/1")
	provider := &fakeProvider{postings: []jobs.Posting{posting}}
	f := newFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, notifyProfile(), notifyPrefs())
	src := seedSource(t, f.store, sources.Greenhouse, "a", false)
	f.run(t, rg.Normal)
	redue(t, f.store, src.SourceID, f.now)
	jobID := jobs.NewID(src.SourceID, "1")
	if version > 1 {
		retitleStoredJob(t, f, jobID, "Revised title")
	}
	member := membership(t, f.store, src.SourceID, "1")
	member.PendingMatch, member.Silent = true, false
	if err := f.store.PutMembership(t.Context(), member, member.Version); err != nil {
		t.Fatal(err)
	}
	f.run(t, rg.Normal)
	discovered, updated := emitted(t, f, events.JobDiscovered), emitted(t, f, events.JobUpdated)
	if len(discovered) != 2-version || len(updated) != 0 {
		t.Fatalf("discovered %d, updated %d", len(discovered), len(updated))
	}
	if version == 1 {
		schematest.Check(t, discovered...)
	}
	if membership(t, f.store, src.SourceID, "1").PendingMatch {
		t.Fatal("membership left pending")
	}
}

func retitleStoredJob(t *testing.T, f fixture, jobID, title string) {
	t.Helper()
	job, err := f.store.GetJob(t.Context(), jobID)
	if err != nil {
		t.Fatal(err)
	}
	job.Title = &title
	if err := f.store.PutJob(t.Context(), job, job.Version); err != nil {
		t.Fatal(err)
	}
}

func TestSourceFailedConforms(t *testing.T) {
	for name, tc := range map[string]struct {
		err    error
		kind   string
		status any
	}{
		"with response":    {fetcherr.Classify("greenhouse", httpfetch.Error{Kind: httpfetch.Transient, Status: 502}), "transient", float64(502)},
		"without response": {errors.New("boom"), "unknown", nil},
	} {
		t.Run(name, func(t *testing.T) {
			provider := &fakeProvider{err: tc.err}
			f := newFixture(t, map[sources.Provider]app.Provider{sources.Greenhouse: provider}, notifyProfile(), notifyPrefs())
			src := seedSource(t, f.store, sources.Greenhouse, "a", true)
			f.run(t, rg.Normal)
			failed := emitted(t, f, events.SourceFailed)
			schematest.Check(t, failed...)
			assertIdentity(t, failed[0], "source.failed/"+src.SourceID+"/"+f.now.UTC().Format("20060102150405.000000000"), src.SourceID, f)
			got := payloadOf(t, failed[0])
			if got["failure_kind"] != tc.kind || got["http_status"] != tc.status || got["failure_count"] != float64(1) || got["state"] != "backoff" {
				t.Fatalf("payload = %s", failed[0].Payload)
			}
			if interval, _ := got["polling_interval_seconds"].(float64); interval <= 0 {
				t.Fatalf("polling interval = %v", got["polling_interval_seconds"])
			}
		})
	}
}

func TestFeedSourceEventsConform(t *testing.T) {
	provider := &fakeProvider{postings: []jobs.Posting{notifyPosting("1", "https://jobs.example/1")}}
	f := newFixture(t, map[sources.Provider]app.Provider{sources.RSS: provider}, notifyProfile(), notifyPrefs())
	seedSource(t, f.store, sources.RSS, "a", true)
	f.run(t, rg.Normal)
	got := emitted(t, f, events.JobDiscovered)
	if len(got) != 1 {
		t.Fatalf("discovered = %d, want 1", len(got))
	}
	schematest.Check(t, got...)
}
