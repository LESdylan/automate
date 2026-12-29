package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/univers42/jobRadar42/internal/application/automation"
	"github.com/univers42/jobRadar42/internal/domain/candidates"
	"github.com/univers42/jobRadar42/internal/domain/matching"
	"github.com/univers42/jobRadar42/internal/domain/normalize"
	"github.com/univers42/jobRadar42/internal/domain/sources"
	"github.com/univers42/jobRadar42/internal/infrastructure/memory"
	rg "github.com/univers42/jobRadar42/pkg/resourcegovernor"
	"github.com/univers42/jobRadar42/pkg/resourcegovernor/memstore"
)

const testToken = "test-token"

type stubRunner struct{}

func (stubRunner) WorstCase() rg.ResourceCost { return rg.ResourceCost{"scheduler_invocations": 1} }
func (stubRunner) RequestRun(context.Context, string) (string, error) {
	return "run-test", nil
}

func testLimits() []rg.Limit {
	return []rg.Limit{
		{Resource: "scheduler_invocations", Period: "month", Class: "billing", Limit: 14000000},
		{Resource: "http_requests", Period: "month", Class: "application", Limit: 3214080},
		{Resource: "dynamodb_read_units", Period: "month", Class: "application", Limit: 26784000},
		{Resource: "dynamodb_write_units", Period: "month", Class: "application", Limit: 40176000},
	}
}

func testConfig() Config {
	return Config{
		Token: testToken, MaxBodyBytes: 256 * 1024, MaxQueryBytes: 8 * 1024, MaxHeaderBytes: 8 * 1024,
		MaxInFlight: 8, AuthRateLimit: 5, RetryAfterSeconds: 30,
		ReadTimeout: 10 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: 60 * time.Second, ReadHeaderTimeout: 10 * time.Second,
	}
}

type httpFixture struct {
	api   *API
	svc   *automation.Service
	store *memory.Store
	gov   *rg.Governor
	clock memory.FixedClock
	jobID string
}

func newHTTPFixture(t *testing.T) *httpFixture {
	t.Helper()
	clock := memory.FixedClock{Time: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	store := memory.New(clock)
	gov, err := rg.New(memstore.New(), clock.Now, rg.Policy{Limits: testLimits()})
	if err != nil {
		t.Fatal(err)
	}
	svc, err := automation.New(automation.Deps{
		State: store, Sources: store, Jobs: store, Matches: store,
		Applications: store, Events: store, Governor: gov, Clock: clock, Runner: stubRunner{},
	}, automation.Config{UserID: "u1", UserIDs: []string{"u1"}, Lexicon: normalize.DefaultLexicon(), Matching: matching.DefaultConfig(), Limits: testLimits()})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	source := sources.Source{
		SourceID: "greenhouse:orbit", Provider: sources.Greenhouse, Token: "orbit", CompanyID: "c1", CompanyName: "Orbit",
		Host: "boards-api.greenhouse.io", Enabled: true, State: sources.Active, Priority: sources.High,
	}
	if err := store.PutSource(ctx, source, 0); err != nil {
		t.Fatal(err)
	}
	if err := store.PutUser(ctx, candidates.User{UserID: "u1", TelegramUserID: "1001", Enabled: true}, 0); err != nil {
		t.Fatal(err)
	}
	if err := store.PutProfile(ctx, candidates.CandidateProfile{UserID: "u1", AcceptedSeniorityLevels: []string{"junior"}, Skills: new([]string{"go"})}, 0); err != nil {
		t.Fatal(err)
	}
	if err := store.PutPreferences(ctx, candidates.UserPreferences{UserID: "u1", Threshold: 60, AlertsEnabled: true}, 0); err != nil {
		t.Fatal(err)
	}
	ingest, err := svc.IngestJobs(ctx, "seed", automation.IngestRequest{SourceID: "greenhouse:orbit", Postings: []automation.IngestPosting{{
		ExternalID: "1", Title: "Junior Go Engineer", ListingURL: new("https://orbit.example/jobs/1"), Excerpt: new("Build tools with Go."),
	}}})
	if err != nil {
		t.Fatal(err)
	}
	api, err := New(testConfig(), svc)
	if err != nil {
		t.Fatal(err)
	}
	return &httpFixture{api: api, svc: svc, store: store, gov: gov, clock: clock, jobID: *ingest.Results[0].JobID}
}

func (f *httpFixture) apiWith(t *testing.T, svc Service) *API {
	t.Helper()
	api, err := New(testConfig(), svc)
	if err != nil {
		t.Fatal(err)
	}
	return api
}

func (f *httpFixture) do(t *testing.T, method, path, body string, auth bool) *httptest.ResponseRecorder {
	t.Helper()
	return f.doWith(t, f.api, method, path, body, auth, "key-"+path)
}

func (f *httpFixture) doWith(t *testing.T, api *API, method, path, body string, auth bool, idempotencyKey string) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequestWithContext(t.Context(), method, path, reader)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if auth {
		req.Header.Set("Authorization", "Bearer "+testToken)
	}
	if method == http.MethodPost && idempotencyKey != "" {
		req.Header.Set("Idempotency-Key", idempotencyKey)
	}
	rec := httptest.NewRecorder()
	api.Handler().ServeHTTP(rec, req)
	return rec
}

func (f *httpFixture) successBody(opID string) string {
	switch opID {
	case "acknowledgeEvents":
		return `{"consumer":"digest","after":"20260101000000.000000000#k"}`
	case "recordApplicationStatus":
		return `{"job_id":"` + f.jobID + `","to":"saved","actor":"u1"}`
	case "ingestJobs":
		return `{"source_id":"greenhouse:orbit","postings":[{"external_id":"99","title":"Senior Go Engineer","listing_url":"https://orbit.example/jobs/99","excerpt":"Go."}]}`
	case "proposeSourceCandidates":
		return `{"candidates":[{"provider":"lever","token":"acme","company_name":"Acme"}]}`
	case "submitEnrichment":
		return `{"job_id":"` + f.jobID + `","model":"approved","schema_version":1,"fields":{"seniority":"senior"}}`
	case "requestRun":
		return `{"reason":"test"}`
	default:
		return ""
	}
}

func (f *httpFixture) triggerError(t *testing.T, op operation, status int) *httptest.ResponseRecorder {
	t.Helper()
	switch status {
	case 401:
		return f.do(t, op.method, op.path, f.successBody(op.id), false)
	case 413:
		if op.method == http.MethodPost {
			return f.do(t, op.method, op.path, strings.Repeat("x", 256*1024+1), true)
		}
		return f.do(t, op.method, op.path+"?after="+strings.Repeat("x", 8*1024+1), "", true)
	default:
		stub := errorStub{code: codeForStatus(status)}
		api := f.apiWith(t, stub)
		return f.doWith(t, api, op.method, op.path, f.successBody(op.id), true, "key-"+op.id)
	}
}

func codeForStatus(status int) string {
	switch status {
	case 400:
		return automation.CodeInvalidRequest
	case 403:
		return automation.CodeForbidden
	case 404:
		return automation.CodeNotFound
	case 409:
		return automation.CodeCursorGap
	case 429:
		return automation.CodeQuotaExceeded
	case 503:
		return automation.CodePaused
	default:
		return automation.CodeUnavailable
	}
}

type errorStub struct {
	code string
}

func (s errorStub) err() error {
	return &automation.Error{Code: s.code, Message: "stub"}
}

func (s errorStub) Health(context.Context) (automation.Health, error) {
	return automation.Health{}, s.err()
}
func (s errorStub) Events(context.Context, string, int) (automation.EventPage, error) {
	return automation.EventPage{}, s.err()
}
func (s errorStub) Acknowledge(context.Context, string, automation.AckRequest) (automation.AckResult, error) {
	return automation.AckResult{}, s.err()
}
func (s errorStub) Matches(context.Context, string, string, int) (automation.MatchPage, error) {
	return automation.MatchPage{}, s.err()
}
func (s errorStub) Applications(context.Context, automation.ApplicationQuery) (automation.ApplicationPage, error) {
	return automation.ApplicationPage{}, s.err()
}
func (s errorStub) RecordApplicationStatus(context.Context, string, automation.ApplicationStatusRequest) (automation.ApplicationStatusResult, error) {
	return automation.ApplicationStatusResult{}, s.err()
}
func (s errorStub) IngestJobs(context.Context, string, automation.IngestRequest) (automation.IngestResult, error) {
	return automation.IngestResult{}, s.err()
}
func (s errorStub) ProposeSourceCandidates(context.Context, string, automation.SourceCandidatesRequest) (automation.SourceCandidatesResult, error) {
	return automation.SourceCandidatesResult{}, s.err()
}
func (s errorStub) Status(context.Context) (automation.StatusReport, error) {
	return automation.StatusReport{}, s.err()
}
func (s errorStub) SubmitEnrichment(context.Context, string, automation.EnrichmentRequest) (automation.EnrichmentResult, error) {
	return automation.EnrichmentResult{}, s.err()
}
func (s errorStub) RequestRun(context.Context, string, automation.RunRequest) (automation.RunResult, error) {
	return automation.RunResult{}, s.err()
}

func newRequest(t *testing.T, method, path, body string) *http.Request {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequestWithContext(t.Context(), method, path, reader)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	return req
}

func serve(api *API, req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	api.Handler().ServeHTTP(rec, req)
	return rec
}

func assertShape(t *testing.T, opID string, body []byte) {
	t.Helper()
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(body, &obj); err != nil {
		t.Fatalf("%s: invalid JSON: %v: %s", opID, err, body)
	}
	required := map[string][]string{
		"getHealth":               {"status", "paused", "mode"},
		"listEvents":              {"events", "next_cursor"},
		"acknowledgeEvents":       {"consumer", "after"},
		"listMatches":             {"matches", "next_cursor"},
		"listApplications":        {"applications", "next_cursor"},
		"recordApplicationStatus": {"user_id", "job_id", "state", "changed_at"},
		"ingestJobs":              {"results"},
		"proposeSourceCandidates": {"candidates"},
		"getStatus":               {"mode", "paused", "manual_pause", "resources"},
		"submitEnrichment":        {"job_id", "status", "reason"},
		"requestRun":              {"status", "run_id"},
	}
	for _, key := range required[opID] {
		if _, ok := obj[key]; !ok {
			t.Errorf("%s: missing required field %q in %s", opID, key, body)
		}
	}
}

func assertErrorShape(t *testing.T, body []byte) {
	t.Helper()
	var obj struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &obj); err != nil {
		t.Fatalf("invalid error JSON: %v: %s", err, body)
	}
	if obj.Error.Code == "" || obj.Error.Message == "" {
		t.Fatalf("error missing code or message: %s", body)
	}
}
