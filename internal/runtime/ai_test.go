package runtime

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/LESdylan/automate/internal/application/enrichment"
	"github.com/LESdylan/automate/internal/config"
	"github.com/LESdylan/automate/internal/domain/candidates"
	"github.com/LESdylan/automate/internal/domain/matching"
	"github.com/LESdylan/automate/internal/infrastructure/mock"
	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
)

type generateRecorder struct {
	inner   http.Handler
	calls   atomic.Int64
	status  atomic.Int64
	verdict atomic.Pointer[string]
}

func (g *generateRecorder) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/api/generate" {
		g.inner.ServeHTTP(w, r)
		return
	}
	g.calls.Add(1)
	if status := g.status.Load(); status != 0 {
		w.WriteHeader(int(status))
		return
	}
	if verdict := g.verdict.Load(); verdict != nil {
		g.answer(w, r, *verdict)
		return
	}
	g.inner.ServeHTTP(w, r)
}

func (g *generateRecorder) answer(w http.ResponseWriter, r *http.Request, verdict string) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	var request struct {
		Model  string `json:"model"`
		Prompt string `json:"prompt"`
	}
	if json.Unmarshal(body, &request) != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	openIdx := strings.Index(request.Prompt, "<<<JOB_DATA")
	closeIdx := strings.Index(request.Prompt, "JOB_DATA>>>")
	if openIdx < 0 || closeIdx < openIdx {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	var payload struct {
		Match struct {
			Unknown []string `json:"unknown"`
		} `json:"match"`
	}
	if json.Unmarshal([]byte(strings.TrimSpace(request.Prompt[openIdx+len("<<<JOB_DATA"):closeIdx])), &payload) != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	verdicts := make([]map[string]any, 0, len(payload.Match.Unknown))
	for _, dimension := range payload.Match.Unknown {
		verdicts = append(verdicts, map[string]any{"dimension": dimension, "verdict": verdict, "reason": "scripted evidence"})
	}
	answer, _ := json.Marshal(map[string]any{"verdicts": verdicts, "requirements": []string{"go"}, "confidence": 0.9})
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"model": request.Model, "response": string(answer), "done": true})
}

func aiServer(t *testing.T) (*httptest.Server, *generateRecorder) {
	t.Helper()
	rec := &generateRecorder{inner: mock.New()}
	srv := httptest.NewServer(rec)
	t.Cleanup(srv.Close)
	return srv, rec
}

func aiConfig(t *testing.T, url string) config.Config {
	t.Helper()
	c := telegramConfig(t, url)
	c.Candidate.Titles = []string{"go engineer"}
	c.Candidate.AcceptedSeniorityLevels = nil
	c.AI.Enabled = true
	c.AI.BaseURL = url
	c.AI.Model = "mock-model"
	c.AI.Timeout = "3s"
	c.Governor.Limits = append(c.Governor.Limits, config.Limit{Resource: "inference_operations", Period: "month", Class: "application", Limit: 1860, CutoffBasisPoints: 9000})
	return c
}

func publishTitledJob(t *testing.T, base, id, title string) {
	t.Helper()
	patch, err := json.Marshal(map[string]string{"title": title})
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPut, base+"/_mock/jobs/greenhouse/orbit/"+id, strings.NewReader(string(patch)))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("publish job: status %d", resp.StatusCode)
	}
}

func matchByJob(t *testing.T, r *Runtime, jobID string) candidates.JobMatch {
	t.Helper()
	page, err := r.matches.ListMatches(t.Context(), "u1", 100, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range page.Items {
		if m.JobID == jobID {
			return m
		}
	}
	t.Fatalf("no match for %s in %+v", jobID, page.Items)
	return candidates.JobMatch{}
}

func jobIDFor(t *testing.T, r *Runtime, externalID string) string {
	t.Helper()
	page, err := r.jobs.ListMemberships(t.Context(), "greenhouse:orbit", 100, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range page.Items {
		if m.ExternalID == externalID {
			return m.JobID
		}
	}
	t.Fatalf("no membership for %s", externalID)
	return ""
}

func runTick(t *testing.T, r *Runtime) {
	t.Helper()
	report, err := r.Run(t.Context())
	if err != nil || report.Outcome != "completed" {
		t.Fatalf("tick: %+v %v", report, err)
	}
}

func TestAIBandSelection(t *testing.T) {
	c := config.Default()
	c.AI.Enabled = true
	c.AI.BaseURL = "http://127.0.0.1:11434"
	c.AI.Model = "m"
	cfg := aiEnrichmentConfig(c)
	for _, tc := range []struct {
		name     string
		unknown  int
		score    int
		rejected bool
		mode     rg.OperatingMode
		enabled  bool
		want     bool
	}{
		{name: "two unknowns", unknown: 2, score: 50, mode: rg.Normal, enabled: true, want: true},
		{name: "one unknown below high value", unknown: 1, score: 74, mode: rg.Normal, enabled: true},
		{name: "one unknown at high value", unknown: 1, score: 75, mode: rg.Normal, enabled: true, want: true},
		{name: "no unknowns high value", unknown: 0, score: 100, mode: rg.Normal, enabled: true, want: true},
		{name: "rejected", unknown: 5, score: 90, rejected: true, mode: rg.Normal, enabled: true},
		{name: "optimized", unknown: 3, score: 50, mode: rg.Optimized, enabled: true, want: true},
		{name: "restricted", unknown: 3, score: 50, mode: rg.Restricted, enabled: true},
		{name: "critical", unknown: 3, score: 50, mode: rg.Critical, enabled: true},
		{name: "paused", unknown: 3, score: 50, mode: rg.Paused, enabled: true},
		{name: "disabled", unknown: 3, score: 50, mode: rg.Normal},
	} {
		t.Run(tc.name, func(t *testing.T) {
			local := cfg
			local.Enabled = tc.enabled
			if got := enrichment.Select(local, bandMatch(tc.score, tc.unknown, tc.rejected), tc.mode); got != tc.want {
				t.Fatalf("Select = %v, want %v", got, tc.want)
			}
		})
	}
}

func bandMatch(score, unknown int, rejected bool) matching.Result {
	dimensions := []matching.Dimension{matching.Category, matching.Seniority, matching.EmploymentType, matching.Geography, matching.Skills, matching.Experience, matching.Languages}
	out := make([]matching.DimensionResult, 0, len(dimensions))
	for i, d := range dimensions {
		verdict, value := candidates.Compatible, 1.0
		if i < unknown {
			verdict, value = candidates.Unknown, 0.5
		}
		out = append(out, matching.DimensionResult{Dimension: d, Verdict: verdict, Score: value})
	}
	return matching.Result{Score: score, Rejected: rejected, Dimensions: out, Notify: !rejected && score >= 60}
}

func TestAIAnalysesOnceAndCaches(t *testing.T) {
	srv, rec := aiServer(t)
	c := aiConfig(t, srv.URL)
	r := newWiredRuntime(t, c)
	runTick(t, r)
	if got := rec.calls.Load(); got != 0 {
		t.Fatalf("the silent baseline analysed %d jobs", got)
	}
	publishTitledJob(t, srv.URL, "3", "Junior Go Engineer")
	redueSource(t, r, "greenhouse:orbit")
	runTick(t, r)
	if got := rec.calls.Load(); got != 1 {
		t.Fatalf("analysis requests = %d, want exactly one", got)
	}
	jobID := jobIDFor(t, r, "3")
	match := matchByJob(t, r, jobID)
	if match.Score != 100 || match.IntentID == nil || !strings.Contains(match.Explanation, "ai mock-model") {
		t.Fatalf("match not enriched: %+v", match)
	}
	if got := len(mockSentMessages(t, srv.URL)); got != 1 {
		t.Fatalf("messages = %d, want one", got)
	}
	redueSource(t, r, "greenhouse:orbit")
	runTick(t, r)
	if got := rec.calls.Load(); got != 1 {
		t.Fatalf("a cached description was analysed again: %d requests", got)
	}
	if again := matchByJob(t, r, jobID); again.Score != 100 {
		t.Fatalf("cached apply changed the score: %+v", again)
	}
	if got := len(mockSentMessages(t, srv.URL)); got != 1 {
		t.Fatalf("messages after the cached tick = %d, want still one", got)
	}
	usage, err := r.Governor.GetUsage(t.Context())
	if err != nil || usage.Used["inference_operations"] != 1 {
		t.Fatalf("inference accounting: %+v %v", usage, err)
	}
}

func TestAICaps(t *testing.T) {
	for _, tc := range []struct {
		name       string
		perTick    int
		perDay     int
		wantFirst  int64
		wantSecond int64
	}{
		{name: "per-tick cap", perTick: 1, perDay: 60, wantFirst: 1, wantSecond: 2},
		{name: "per-day cap", perTick: 5, perDay: 1, wantFirst: 1, wantSecond: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, rec := aiServer(t)
			c := aiConfig(t, srv.URL)
			c.AI.MaxPerTick = tc.perTick
			c.AI.MaxPerDay = tc.perDay
			r := newWiredRuntime(t, c)
			runTick(t, r)
			publishTitledJob(t, srv.URL, "3", "Junior Go Engineer")
			publishTitledJob(t, srv.URL, "4", "Junior Go Engineer")
			redueSource(t, r, "greenhouse:orbit")
			runTick(t, r)
			if got := rec.calls.Load(); got != tc.wantFirst {
				t.Fatalf("first tick analyses = %d, want %d", got, tc.wantFirst)
			}
			redueSource(t, r, "greenhouse:orbit")
			runTick(t, r)
			if got := rec.calls.Load(); got != tc.wantSecond {
				t.Fatalf("second tick analyses = %d, want %d", got, tc.wantSecond)
			}
		})
	}
}

func TestAIFailureKeepsTheDeterministicResult(t *testing.T) {
	srv, rec := aiServer(t)
	rec.status.Store(http.StatusInternalServerError)
	c := aiConfig(t, srv.URL)
	r := newWiredRuntime(t, c)
	runTick(t, r)
	publishTitledJob(t, srv.URL, "3", "Junior Go Engineer")
	redueSource(t, r, "greenhouse:orbit")
	runTick(t, r)
	if got := rec.calls.Load(); got != 1 {
		t.Fatalf("analysis requests = %d, want one", got)
	}
	match := matchByJob(t, r, jobIDFor(t, r, "3"))
	if match.Score != 50 || strings.Contains(match.Explanation, "ai ") {
		t.Fatalf("a failed analysis changed the match: %+v", match)
	}
	if !strings.Contains(match.Explanation, "score 50, threshold 60, notify false") {
		t.Fatalf("deterministic explanation lost: %s", match.Explanation)
	}
	if got := len(mockSentMessages(t, srv.URL)); got != 0 {
		t.Fatalf("messages = %d, want none", got)
	}
	usage, err := r.Governor.GetUsage(t.Context())
	if err != nil || usage.Used["inference_operations"] != 1 {
		t.Fatalf("a dispatched failure must be charged: %+v %v", usage, err)
	}
}

func TestAILowersTheNotifyDecision(t *testing.T) {
	srv, rec := aiServer(t)
	verdict := "incompatible"
	rec.verdict.Store(&verdict)
	c := aiConfig(t, srv.URL)
	c.Candidate.AcceptedSeniorityLevels = []string{"junior"}
	r := newWiredRuntime(t, c)
	runTick(t, r)
	publishTitledJob(t, srv.URL, "3", "Junior Go Engineer")
	redueSource(t, r, "greenhouse:orbit")
	runTick(t, r)
	match := matchByJob(t, r, jobIDFor(t, r, "3"))
	if match.Score >= 60 || match.Rejected || !strings.Contains(match.Explanation, "ai mock-model") {
		t.Fatalf("the lowered decision was not stored: %+v", match)
	}
	if match.Notification == nil || match.Notification.Status != "failed" {
		t.Fatalf("the pending notification was not withdrawn: %+v", match.Notification)
	}
	if got := len(mockSentMessages(t, srv.URL)); got != 0 {
		t.Fatalf("messages = %d, want none", got)
	}
}

func TestAIRefusesARemoteHostByDefault(t *testing.T) {
	srv, _ := aiServer(t)
	c := aiConfig(t, srv.URL)
	c.AI.BaseURL = "https://inference.example"
	if _, err := New(t.Context(), c, slog.New(slog.DiscardHandler)); err == nil {
		t.Fatal("a remote analyzer must be refused without ai.allow_remote")
	}
	c.AI.AllowRemote = true
	r, err := New(t.Context(), c, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
}

func TestAIOffByDefault(t *testing.T) {
	srv, rec := aiServer(t)
	c := telegramConfig(t, srv.URL)
	r := newWiredRuntime(t, c)
	runTick(t, r)
	publishTitledJob(t, srv.URL, "3", "Junior Go Engineer")
	redueSource(t, r, "greenhouse:orbit")
	runTick(t, r)
	if got := rec.calls.Load(); got != 0 {
		t.Fatalf("the disabled stage sent %d requests", got)
	}
	report, err := r.Run(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range report.Steps {
		if step.Name == "ai" {
			t.Fatal("the ai step must not be registered while disabled")
		}
	}
}
