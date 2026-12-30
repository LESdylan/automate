package automation_test

import (
	"testing"
	"time"

	"github.com/LESdylan/automate/internal/application/automation"
	"github.com/LESdylan/automate/internal/domain/events"
	"github.com/LESdylan/automate/internal/domain/events/schematest"
	"github.com/LESdylan/automate/internal/domain/jobs"
)

func TestEmittedEventsConform(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	seedSource(t, f, "greenhouse:orbit")
	seedCandidate(t, f)
	first, err := f.service.IngestJobs(ctx, "i1", onePosting("7", "Junior Go Engineer", "https://orbit.example/jobs/7"))
	if err != nil {
		t.Fatal(err)
	}
	jobID := *first.Results[0].JobID
	created, err := f.store.GetJob(ctx, jobID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.IngestJobs(ctx, "i2", onePosting("7", "Go Engineer", "https://orbit.example/jobs/7")); err != nil {
		t.Fatal(err)
	}
	candidates := automation.SourceCandidatesRequest{Candidates: []automation.SourceCandidate{{Provider: "lever", Token: "NewBoard", CompanyName: "New Board"}}}
	if _, err := f.service.ProposeSourceCandidates(ctx, "c1", candidates); err != nil {
		t.Fatal(err)
	}
	for key, req := range map[string]automation.ApplicationStatusRequest{
		"a1": {UserID: "u1", JobID: jobID, To: "saved", Actor: "u1"},
	} {
		if _, err := f.service.RecordApplicationStatus(ctx, key, req); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.service.RecordApplicationStatus(ctx, "a2", automation.ApplicationStatusRequest{UserID: "u1", JobID: jobID, To: "applied", Actor: "u1", Note: new("sent")}); err != nil {
		t.Fatal(err)
	}
	page, err := f.service.Events(ctx, "", 100)
	if err != nil {
		t.Fatal(err)
	}
	schematest.Check(t, page.Events...)
	want := map[events.Type]int{events.JobDiscovered: 1, events.JobUpdated: 1, events.SourceDiscovered: 1, events.ApplicationCreated: 1, events.ApplicationStatusChanged: 2}
	assertEventCounts(t, page.Events, want)
	assertEventIdentities(t, page.Events, f.now, map[string]string{
		"job.discovered/" + jobID + "/" + created.ContentHash:                 "automation/i1",
		"source.discovered/lever:newboard":                                    "automation/c1",
		"application.created/u1/" + jobID + "/automation/a1":                  "automation/automation/a1",
		"application.status_changed/u1/" + jobID + "/automation/a2":           "automation/automation/a2",
		"job.updated/" + jobID + "/" + jobs.ContentHash(mustJob(t, f, jobID)): "automation/i2",
	})
}

func assertEventCounts(t *testing.T, got []events.Envelope, want map[events.Type]int) {
	t.Helper()
	count := map[events.Type]int{}
	for _, e := range got {
		count[e.Type]++
	}
	for kind, n := range want {
		if count[kind] != n {
			t.Errorf("%s: %d events, want %d", kind, count[kind], n)
		}
	}
}

func assertEventIdentities(t *testing.T, got []events.Envelope, now time.Time, want map[string]string) {
	t.Helper()
	byKey := map[string]events.Envelope{}
	for _, e := range got {
		byKey[e.IdempotencyKey] = e
	}
	for key, correlation := range want {
		e, ok := byKey[key]
		if !ok || e.ID != events.NewID(now, key) || e.CorrelationID != correlation {
			t.Errorf("identity of %s changed: %+v", key, e)
		}
	}
}

func mustJob(t *testing.T, f fixture, id string) jobs.Job {
	t.Helper()
	job, err := f.store.GetJob(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return job
}
