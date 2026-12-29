package runtime

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/univers42/jobRadar42/internal/config"
	"github.com/univers42/jobRadar42/internal/domain/events"
	"github.com/univers42/jobRadar42/internal/domain/events/schematest"
	"github.com/univers42/jobRadar42/internal/infrastructure/mock"
	rg "github.com/univers42/jobRadar42/pkg/resourcegovernor"
)

func storedEvents(t *testing.T, r *Runtime, kinds ...events.Type) []events.Envelope {
	t.Helper()
	var out []events.Envelope
	cursor := ""
	for {
		page, err := r.events.ListEvents(t.Context(), "", 100, cursor)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range page.Items {
			if len(kinds) == 0 || slices.Contains(kinds, e.Type) {
				out = append(out, e)
			}
		}
		if page.Cursor == "" {
			return out
		}
		cursor = page.Cursor
	}
}

func decodePayload(t *testing.T, e events.Envelope) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(e.Payload, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func holdQuota(t *testing.T, r *Runtime, amount int64) {
	t.Helper()
	if _, err := r.Governor.Reserve(t.Context(), "load", rg.ResourceCost{"scheduler_invocations": amount}); err != nil {
		t.Fatal(err)
	}
}

func matchedScenario(t *testing.T) *Runtime {
	t.Helper()
	srv := httptest.NewServer(mock.New())
	t.Cleanup(srv.Close)
	r := newWiredRuntime(t, telegramConfig(t, srv.URL))
	runTick(t, r)
	if got := storedEvents(t, r, events.JobMatched); len(got) != 0 {
		t.Fatalf("the silent baseline appended %d job.matched events", len(got))
	}
	publishTitledJob(t, srv.URL, "3", "Junior Go Engineer")
	redueSource(t, r, "greenhouse:orbit")
	runTick(t, r)
	return r
}

func quotaScenario(amount int64) func(t *testing.T) *Runtime {
	return func(t *testing.T) *Runtime {
		t.Helper()
		r := newWiredRuntime(t, config.Default())
		holdQuota(t, r, amount)
		runTick(t, r)
		return r
	}
}

func TestWorkflowEventTypesHaveAnEmitter(t *testing.T) {
	for _, tc := range []struct {
		workflow string
		kind     events.Type
		scenario func(t *testing.T) *Runtime
	}{
		{"01-job-digest.json", events.JobMatched, matchedScenario},
		{"05-budget-alert.json", events.QuotaWarning, quotaScenario(7_700_000)},
		{"05-budget-alert.json", events.QuotaCritical, quotaScenario(10_500_000)},
		{"06-optional-ai-enrichment.json", events.JobMatched, matchedScenario},
	} {
		t.Run(tc.workflow+" "+string(tc.kind), func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join("..", "..", "automation", "n8n", "workflows", tc.workflow))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(raw), string(tc.kind)) {
				t.Fatalf("%s does not consume %s", tc.workflow, tc.kind)
			}
			got := storedEvents(t, tc.scenario(t), tc.kind)
			if len(got) != 1 {
				t.Fatalf("%s events = %d, want one", tc.kind, len(got))
			}
			schematest.Check(t, got...)
		})
	}
}

func TestIdleTickAppendsNoEvent(t *testing.T) {
	srv := httptest.NewServer(mock.New())
	t.Cleanup(srv.Close)
	r := newWiredRuntime(t, telegramConfig(t, srv.URL))
	runTick(t, r)
	before := len(storedEvents(t, r))
	redueSource(t, r, "greenhouse:orbit")
	runTick(t, r)
	runTick(t, r)
	if after := len(storedEvents(t, r)); after != before {
		t.Fatalf("idle ticks appended %d events", after-before)
	}
}

func TestDegradedTicksReportAQuotaOnce(t *testing.T) {
	r := quotaScenario(7_700_000)(t)
	runTick(t, r)
	runTick(t, r)
	if got := storedEvents(t, r, events.QuotaWarning, events.QuotaCritical); len(got) != 1 {
		t.Fatalf("quota events after three ticks = %d, want one", len(got))
	}
}

func TestPausedTickStillReportsQuota(t *testing.T) {
	r := newWiredRuntime(t, config.Default())
	holdQuota(t, r, 7_700_000)
	if err := r.Control.Pause(t.Context(), "maintenance", "admin"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := storedEvents(t, r, events.QuotaWarning); len(got) != 1 {
		t.Fatalf("quota.warning events while paused = %d, want one", len(got))
	}
}

func TestAIResultChangeEmitsMatched(t *testing.T) {
	srv, _ := aiServer(t)
	r := newWiredRuntime(t, aiConfig(t, srv.URL))
	runTick(t, r)
	publishTitledJob(t, srv.URL, "3", "Junior Go Engineer")
	redueSource(t, r, "greenhouse:orbit")
	runTick(t, r)
	got := storedEvents(t, r, events.JobMatched)
	if len(got) != 2 {
		t.Fatalf("job.matched events = %d, want the deterministic and the enriched result", len(got))
	}
	schematest.Check(t, got...)
	byScore := map[float64]map[string]any{}
	for _, e := range got {
		payload := decodePayload(t, e)
		score, _ := payload["score"].(float64)
		byScore[score] = payload
	}
	if byScore[50] == nil || byScore[50]["notified"] != false || byScore[100] == nil || byScore[100]["notified"] != true {
		t.Fatalf("payloads = %v", byScore)
	}
	redueSource(t, r, "greenhouse:orbit")
	runTick(t, r)
	if again := storedEvents(t, r, events.JobMatched); len(again) != 2 {
		t.Fatalf("an unchanged result appended events: %d", len(again))
	}
}

func TestAIWithdrawalIsNotReportedAsNotified(t *testing.T) {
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
	got := storedEvents(t, r, events.JobMatched)
	if len(got) != 2 {
		t.Fatalf("job.matched events = %d, want two", len(got))
	}
	for _, e := range got {
		payload := decodePayload(t, e)
		score, _ := payload["score"].(float64)
		if payload["notified"] != (score >= 60) {
			t.Fatalf("score %v reported notified %v", score, payload["notified"])
		}
	}
}

func TestAISilentJobEmitsNothing(t *testing.T) {
	srv, rec := aiServer(t)
	publishTitledJob(t, srv.URL, "3", "Junior Go Engineer")
	r := newWiredRuntime(t, aiConfig(t, srv.URL))
	runTick(t, r)
	if rec.calls.Load() == 0 {
		t.Fatal("the scenario needs an analysed baseline job")
	}
	if got := storedEvents(t, r, events.JobMatched); len(got) != 0 {
		t.Fatalf("a silent job appended %d job.matched events", len(got))
	}
	if sent := mockSentMessages(t, srv.URL); len(sent) != 0 {
		t.Fatalf("a silent job was notified %d times after analysis", len(sent))
	}
}
