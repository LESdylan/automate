package automation_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/univers42/jobRadar42/internal/application/automation"
	"github.com/univers42/jobRadar42/internal/domain/candidates"
	"github.com/univers42/jobRadar42/internal/domain/events"
	"github.com/univers42/jobRadar42/internal/domain/matching"
	"github.com/univers42/jobRadar42/internal/domain/normalize"
	"github.com/univers42/jobRadar42/internal/domain/sources"
	"github.com/univers42/jobRadar42/internal/infrastructure/memory"
	rg "github.com/univers42/jobRadar42/pkg/resourcegovernor"
	"github.com/univers42/jobRadar42/pkg/resourcegovernor/memstore"
)

type fakeRunner struct {
	mu    sync.Mutex
	cost  rg.ResourceCost
	calls int
	err   error
}

func (f *fakeRunner) WorstCase() rg.ResourceCost { return f.cost }

func (f *fakeRunner) RequestRun(context.Context, string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return "", f.err
	}
	return fmt.Sprintf("run-%d", f.calls), nil
}

type fixture struct {
	now     time.Time
	clock   memory.FixedClock
	store   *memory.Store
	gov     *rg.Governor
	runner  *fakeRunner
	service *automation.Service
}

func limits() []rg.Limit {
	return []rg.Limit{
		{Resource: "scheduler_invocations", Period: "month", Class: "billing", Limit: 14000000},
		{Resource: "http_requests", Period: "month", Class: "application", Limit: 3214080},
		{Resource: "dynamodb_read_units", Period: "month", Class: "application", Limit: 26784000},
		{Resource: "dynamodb_write_units", Period: "month", Class: "application", Limit: 40176000},
	}
}

func newService(t *testing.T, store *memory.Store, gov *rg.Governor, clock memory.FixedClock, runner *fakeRunner) *automation.Service {
	t.Helper()
	svc, err := automation.New(automation.Deps{
		State: store, Sources: store, Jobs: store, Matches: store,
		Applications: store, Events: store, Governor: gov, Clock: clock, Runner: runner,
	}, automation.Config{
		UserID: "u1", UserIDs: []string{"u1"}, Lexicon: normalize.DefaultLexicon(),
		Matching: matching.DefaultConfig(), Limits: limits(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return svc
}

func setup(t *testing.T) fixture {
	t.Helper()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	clock := memory.FixedClock{Time: now}
	store := memory.New(clock)
	gov, err := rg.New(memstore.New(), clock.Now, rg.Policy{Limits: limits()})
	if err != nil {
		t.Fatal(err)
	}
	runner := &fakeRunner{cost: rg.ResourceCost{"scheduler_invocations": 1}}
	return fixture{now: now, clock: clock, store: store, gov: gov, runner: runner, service: newService(t, store, gov, clock, runner)}
}

func seedSource(t *testing.T, f fixture, id string) {
	t.Helper()
	provider, token, _ := splitSource(id)
	src := sources.Source{
		SourceID: id, Provider: provider, Token: token, CompanyID: "c1", CompanyName: "Orbit",
		Host: "boards-api.greenhouse.io", Enabled: true, State: sources.Active, Priority: sources.High,
	}
	if err := f.store.PutSource(t.Context(), src, 0); err != nil {
		t.Fatal(err)
	}
}

func splitSource(id string) (sources.Provider, string, bool) {
	for i := range id {
		if id[i] == ':' {
			return sources.Provider(id[:i]), id[i+1:], true
		}
	}
	return "", "", false
}

func seedCandidate(t *testing.T, f fixture) {
	t.Helper()
	ctx := t.Context()
	if err := f.store.PutUser(ctx, candidates.User{UserID: "u1", TelegramUserID: "1001", Enabled: true}, 0); err != nil {
		t.Fatal(err)
	}
	profile := candidates.CandidateProfile{UserID: "u1", AcceptedSeniorityLevels: []string{"junior"}, Skills: new([]string{"go"})}
	if err := f.store.PutProfile(ctx, profile, 0); err != nil {
		t.Fatal(err)
	}
	prefs := candidates.UserPreferences{UserID: "u1", Threshold: 60, AlertsEnabled: true}
	if err := f.store.PutPreferences(ctx, prefs, 0); err != nil {
		t.Fatal(err)
	}
}

func eventID(at time.Time, key string) string {
	return at.UTC().Format("20060102150405.000000000") + "#" + key
}

func appendEvent(t *testing.T, f fixture, at time.Time, key string) events.Envelope {
	t.Helper()
	e := events.Envelope{
		ID: eventID(at, key), Type: events.JobDiscovered, SchemaVersion: 1, OccurredAt: at,
		CorrelationID: "tick", IdempotencyKey: key, Payload: []byte(`{"job_id":"00000000000000000000000000000001"}`),
	}
	if err := f.store.AppendEvent(t.Context(), e); err != nil {
		t.Fatal(err)
	}
	return e
}

func codeOf(err error) string {
	var e *automation.Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

func onePosting(id, title, url string) automation.IngestRequest {
	return automation.IngestRequest{SourceID: "greenhouse:orbit", Postings: []automation.IngestPosting{{
		ExternalID: id, Title: title, ListingURL: new(url), Excerpt: new("Build tools with Go."),
	}}}
}

func TestEventsPaging(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	var ids []string
	for i := range 5 {
		e := appendEvent(t, f, f.now.Add(time.Duration(i)*time.Second), fmt.Sprintf("k%d", i))
		ids = append(ids, e.ID)
	}
	page, err := f.service.Events(ctx, "", 2)
	if err != nil || len(page.Events) != 2 || page.NextCursor == nil || *page.NextCursor != ids[1] {
		t.Fatalf("first page: %+v %v", page, err)
	}
	page, err = f.service.Events(ctx, *page.NextCursor, 2)
	if err != nil || len(page.Events) != 2 || page.NextCursor == nil || *page.NextCursor != ids[3] {
		t.Fatalf("second page: %+v %v", page, err)
	}
	page, err = f.service.Events(ctx, *page.NextCursor, 2)
	if err != nil || len(page.Events) != 1 || page.NextCursor != nil {
		t.Fatalf("last page: %+v %v", page, err)
	}
	if page.Events[0].ID != ids[4] {
		t.Fatalf("last event = %s", page.Events[0].ID)
	}
}

func TestEventsAcknowledgement(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	e := appendEvent(t, f, f.now, "k0")
	if _, err := f.service.Acknowledge(ctx, "ack-1", automation.AckRequest{Consumer: "digest", After: e.ID}); err != nil {
		t.Fatal(err)
	}
	cursor, err := f.store.GetCursor(ctx, "digest")
	if err != nil || cursor.After == nil || *cursor.After != e.ID {
		t.Fatalf("cursor: %+v %v", cursor, err)
	}
	if _, err := f.service.Acknowledge(ctx, "ack-2", automation.AckRequest{Consumer: "digest", After: e.ID}); err != nil {
		t.Fatalf("replay ack: %v", err)
	}
	older := eventID(f.now.Add(-time.Hour), "older")
	if _, err := f.service.Acknowledge(ctx, "ack-3", automation.AckRequest{Consumer: "digest", After: older}); codeOf(err) != automation.CodeCursorRegression {
		t.Fatalf("regression: %v", err)
	}
}

func TestEventsConcurrentAcknowledgement(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	e := appendEvent(t, f, f.now, "k0")
	newer := appendEvent(t, f, f.now.Add(time.Second), "k1")
	var wg sync.WaitGroup
	results := make([]error, 2)
	for i, after := range []string{e.ID, newer.ID} {
		wg.Add(1)
		go func(i int, after string) {
			defer wg.Done()
			_, results[i] = f.service.Acknowledge(ctx, fmt.Sprintf("ack-%d", i), automation.AckRequest{Consumer: "digest", After: after})
		}(i, after)
	}
	wg.Wait()
	cursor, err := f.store.GetCursor(ctx, "digest")
	if err != nil || cursor.After == nil {
		t.Fatalf("cursor: %+v %v", cursor, err)
	}
	for _, err := range results {
		if err != nil && codeOf(err) != automation.CodeCursorRegression {
			t.Fatalf("unexpected concurrent error: %v", err)
		}
	}
	if *cursor.After != newer.ID && *cursor.After != e.ID {
		t.Fatalf("cursor moved backwards: %s", *cursor.After)
	}
}

func TestEventsCursorGap(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	first := appendEvent(t, f, f.now, "k00000")
	for i := 1; i <= 10001; i++ {
		appendEvent(t, f, f.now.Add(time.Duration(i)*time.Second), fmt.Sprintf("k%05d", i))
	}
	if _, err := f.service.Events(ctx, first.ID, 10); codeOf(err) != automation.CodeCursorGap {
		t.Fatalf("gap: %v", err)
	}
	page, err := f.service.Events(ctx, "", 100)
	if err != nil || len(page.Events) != 100 {
		t.Fatalf("reset read: %+v %v", page, err)
	}
}

func TestEventStoreBounded(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	for i := range 10005 {
		appendEvent(t, f, f.now.Add(time.Duration(i)*time.Second), fmt.Sprintf("k%05d", i))
	}
	count := 0
	after := ""
	for {
		page, err := f.service.Events(ctx, after, 100)
		if err != nil {
			t.Fatal(err)
		}
		count += len(page.Events)
		if page.NextCursor == nil {
			break
		}
		after = *page.NextCursor
	}
	if count != 10000 {
		t.Fatalf("retained events = %d, want the 10000 cap", count)
	}
	old := appendEvent(t, f, f.now.Add(-8*24*time.Hour), "expired")
	page, err := f.service.Events(ctx, "", 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range page.Events {
		if e.ID == old.ID {
			t.Fatal("an event past its retention was retained")
		}
	}
}

func TestIngestReplayAndValidation(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	seedSource(t, f, "greenhouse:orbit")
	seedCandidate(t, f)
	req := onePosting("7", "Junior Go Engineer", "https://orbit.example/jobs/7")
	first, err := f.service.IngestJobs(ctx, "key-1", req)
	if err != nil || len(first.Results) != 1 || first.Results[0].Status != "created" || first.Results[0].JobID == nil {
		t.Fatalf("ingest: %+v %v", first, err)
	}
	replay, err := f.service.IngestJobs(ctx, "key-1", req)
	if err != nil || !reflect.DeepEqual(replay, first) {
		t.Fatalf("replay: %+v %v", replay, err)
	}
	changed := onePosting("8", "Other", "https://orbit.example/jobs/8")
	if _, err := f.service.IngestJobs(ctx, "key-1", changed); codeOf(err) != automation.CodeIdempotencyConflict {
		t.Fatalf("conflict: %v", err)
	}
	job, err := f.store.GetJob(ctx, *first.Results[0].JobID)
	if err != nil || job.SourceID != "greenhouse:orbit" {
		t.Fatalf("stored job: %+v %v", job, err)
	}
	if _, err := f.store.GetMatchByJob(ctx, "u1", job.JobID); err != nil {
		t.Fatalf("ingested job was not matched: %v", err)
	}
	page, err := f.service.Events(ctx, "", 100)
	if err != nil || len(page.Events) == 0 {
		t.Fatalf("ingest emitted no event: %+v %v", page, err)
	}
	last := page.Events[len(page.Events)-1]
	if !strings.HasPrefix(last.CorrelationID, "automation/") {
		t.Fatalf("ingested job is not marked with its origin: %q", last.CorrelationID)
	}
}

func TestIngestValidationFailures(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	seedSource(t, f, "greenhouse:orbit")
	badURL := "ftp://x.example/1"
	for _, tc := range []struct {
		name string
		req  automation.IngestRequest
		want string
	}{
		{"unknown source", automation.IngestRequest{SourceID: "lever:absent", Postings: []automation.IngestPosting{{ExternalID: "1", Title: "T"}}}, automation.CodeSourceNotFound},
		{"empty postings", automation.IngestRequest{SourceID: "greenhouse:orbit"}, automation.CodeInvalidRequest},
		{"bad url", automation.IngestRequest{SourceID: "greenhouse:orbit", Postings: []automation.IngestPosting{{ExternalID: "1", Title: "T", ListingURL: &badURL}}}, automation.CodeInvalidRequest},
		{"empty title", automation.IngestRequest{SourceID: "greenhouse:orbit", Postings: []automation.IngestPosting{{ExternalID: "1"}}}, automation.CodeInvalidRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := f.service.IngestJobs(ctx, "key-"+tc.name, tc.req); codeOf(err) != tc.want {
				t.Fatalf("%s: %v", tc.name, err)
			}
		})
	}
}

func TestWritesPausedAndRefused(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	seedSource(t, f, "greenhouse:orbit")
	req := onePosting("1", "Junior Go Engineer", "https://orbit.example/jobs/1")
	if err := f.gov.Pause(ctx, "maintenance", "operator"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.IngestJobs(ctx, "paused", req); codeOf(err) != automation.CodePaused {
		t.Fatalf("paused: %v", err)
	}
	if _, err := f.service.Events(ctx, "", 10); err != nil {
		t.Fatalf("reads must survive a pause: %v", err)
	}
	if err := f.gov.Resume(ctx, "operator"); err != nil {
		t.Fatal(err)
	}
	small, err := rg.New(memstore.New(), f.clock.Now, rg.Policy{Limits: []rg.Limit{
		{Resource: "http_requests", Period: "month", Limit: 1},
		{Resource: "dynamodb_read_units", Period: "month", Limit: 1},
		{Resource: "dynamodb_write_units", Period: "month", Limit: 1},
	}})
	if err != nil {
		t.Fatal(err)
	}
	svc := newService(t, f.store, small, f.clock, f.runner)
	if _, err := svc.IngestJobs(ctx, "refused", req); codeOf(err) != automation.CodeQuotaExceeded {
		t.Fatalf("refused: %v", err)
	}
}

func TestSourceCandidatesPending(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	req := automation.SourceCandidatesRequest{Candidates: []automation.SourceCandidate{{Provider: "lever", Token: "newboard", CompanyName: "New Board"}}}
	first, err := f.service.ProposeSourceCandidates(ctx, "cand-1", req)
	if err != nil || len(first.Candidates) != 1 || first.Candidates[0].ValidationResult != "pending" || first.Candidates[0].State != "pending" {
		t.Fatalf("candidates: %+v %v", first, err)
	}
	src, err := f.store.GetSource(ctx, "lever:newboard")
	if err != nil || src.Enabled || src.State != sources.Pending {
		t.Fatalf("candidate must stay pending and disabled: %+v %v", src, err)
	}
	replay, err := f.service.ProposeSourceCandidates(ctx, "cand-1", req)
	if err != nil || !reflect.DeepEqual(replay, first) {
		t.Fatalf("replay: %+v %v", replay, err)
	}
}

func TestApplicationStatusTransition(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	seedSource(t, f, "greenhouse:orbit")
	seedCandidate(t, f)
	ingest, err := f.service.IngestJobs(ctx, "seed-job", onePosting("1", "Junior Go Engineer", "https://orbit.example/jobs/1"))
	if err != nil {
		t.Fatal(err)
	}
	jobID := *ingest.Results[0].JobID
	saved, err := f.service.RecordApplicationStatus(ctx, "app-1", automation.ApplicationStatusRequest{UserID: "u1", JobID: jobID, To: "saved", Actor: "u1"})
	if err != nil || saved.State != "saved" {
		t.Fatalf("saved: %+v %v", saved, err)
	}
	applied, err := f.service.RecordApplicationStatus(ctx, "app-2", automation.ApplicationStatusRequest{UserID: "u1", JobID: jobID, To: "applied", Actor: "u1"})
	if err != nil || applied.State != "applied" {
		t.Fatalf("applied: %+v %v", applied, err)
	}
	if _, err := f.service.RecordApplicationStatus(ctx, "app-3", automation.ApplicationStatusRequest{UserID: "u1", JobID: jobID, To: "ignored", Actor: "u1"}); codeOf(err) != automation.CodeForbiddenTransition {
		t.Fatalf("forbidden transition: %v", err)
	}
	replay, err := f.service.RecordApplicationStatus(ctx, "app-2", automation.ApplicationStatusRequest{UserID: "u1", JobID: jobID, To: "applied", Actor: "u1"})
	if err != nil || !reflect.DeepEqual(replay, applied) {
		t.Fatalf("replay: %+v %v", replay, err)
	}
	if _, err := f.service.RecordApplicationStatus(ctx, "app-4", automation.ApplicationStatusRequest{UserID: "other", JobID: jobID, To: "saved", Actor: "u1"}); codeOf(err) != automation.CodeForbidden {
		t.Fatalf("foreign candidate: %v", err)
	}
	page, err := f.service.Applications(ctx, automation.ApplicationQuery{Limit: 10})
	if err != nil || len(page.Applications) != 1 || page.Applications[0].State != "applied" {
		t.Fatalf("applications: %+v %v", page, err)
	}
}

func TestRequestRunUsesRunner(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	result, err := f.service.RequestRun(ctx, "run-1", automation.RunRequest{Reason: "smoke"})
	if err != nil || result.Status != "accepted" || result.RunID == "" || f.runner.calls != 1 {
		t.Fatalf("run: %+v %v calls=%d", result, err, f.runner.calls)
	}
	replay, err := f.service.RequestRun(ctx, "run-1", automation.RunRequest{Reason: "smoke"})
	if err != nil || !reflect.DeepEqual(replay, result) || f.runner.calls != 1 {
		t.Fatalf("run replay: %+v %v calls=%d", replay, err, f.runner.calls)
	}
	f.runner.err = rg.ErrQuotaExceeded
	if _, err := f.service.RequestRun(ctx, "run-2", automation.RunRequest{Reason: "smoke"}); codeOf(err) != automation.CodeQuotaExceeded {
		t.Fatalf("refused run: %v", err)
	}
}

func TestRequestCounted(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	health, err := f.service.Health(ctx)
	if err != nil || health.Status != "ok" {
		t.Fatalf("health: %+v %v", health, err)
	}
	usage, err := f.gov.GetUsage(ctx)
	if err != nil || usage.Used["http_requests"] != 0 {
		t.Fatalf("health must reserve no cost: %+v %v", usage, err)
	}
	if _, err := f.service.Status(ctx); err != nil {
		t.Fatal(err)
	}
	usage, err = f.gov.GetUsage(ctx)
	if err != nil || usage.Used["http_requests"] != 1 {
		t.Fatalf("request counter: %+v %v", usage, err)
	}
}

func TestEnrichment(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	seedSource(t, f, "greenhouse:orbit")
	seedCandidate(t, f)
	ingest, err := f.service.IngestJobs(ctx, "seed-job", onePosting("1", "Junior Go Engineer", "https://orbit.example/jobs/1"))
	if err != nil {
		t.Fatal(err)
	}
	jobID := *ingest.Results[0].JobID
	fields := automation.EnrichmentFields{Seniority: new("senior"), RequiredSkills: new([]string{"go", "sql"})}
	req := automation.EnrichmentRequest{JobID: jobID, Model: "approved", SchemaVersion: 1, Fields: fields}
	first, err := f.service.SubmitEnrichment(ctx, "enr-1", req)
	if err != nil || first.Status != "applied" || first.JobID != jobID {
		t.Fatalf("enrichment: %+v %v", first, err)
	}
	replay, err := f.service.SubmitEnrichment(ctx, "enr-1", req)
	if err != nil || !reflect.DeepEqual(replay, first) {
		t.Fatalf("replay: %+v %v", replay, err)
	}
	skipped, err := f.service.SubmitEnrichment(ctx, "enr-2", req)
	if err != nil || skipped.Status != "skipped" {
		t.Fatalf("skip: %+v %v", skipped, err)
	}
	conflict := req
	conflict.Fields = automation.EnrichmentFields{Seniority: new("lead")}
	if _, err := f.service.SubmitEnrichment(ctx, "enr-3", conflict); codeOf(err) != automation.CodeAlreadyEnriched {
		t.Fatalf("already enriched: %v", err)
	}
	job, err := f.store.GetJob(ctx, jobID)
	if err != nil || job.Seniority == nil || string(*job.Seniority) != "senior" {
		t.Fatalf("enriched job: %+v %v", job, err)
	}
}

func TestMatchesAndApplicationsScope(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	if _, err := f.service.Matches(ctx, "other", "", 10); codeOf(err) != automation.CodeForbidden {
		t.Fatalf("foreign matches: %v", err)
	}
	if _, err := f.service.Applications(ctx, automation.ApplicationQuery{UserID: "other", Limit: 10}); codeOf(err) != automation.CodeForbidden {
		t.Fatalf("foreign applications: %v", err)
	}
	page, err := f.service.Matches(ctx, "", "", 10)
	if err != nil || page.NextCursor != nil {
		t.Fatalf("matches: %+v %v", page, err)
	}
}

func TestStatusReport(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	report, err := f.service.Status(ctx)
	if err != nil || report.Mode == "" || len(report.Resources) == 0 {
		t.Fatalf("status: %+v %v", report, err)
	}
	for _, q := range report.Resources {
		if q.Limit <= 0 || q.Cutoff <= 0 || q.Cutoff > q.Limit || q.Utilization < 0 || q.Utilization > 100 {
			t.Fatalf("resource: %+v", q)
		}
	}
}
