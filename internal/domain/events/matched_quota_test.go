package events_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/univers42/jobRadar42/internal/domain"
	"github.com/univers42/jobRadar42/internal/domain/candidates"
	"github.com/univers42/jobRadar42/internal/domain/events"
	"github.com/univers42/jobRadar42/internal/domain/events/schematest"
)

func payloadMatch() candidates.JobMatch {
	verdicts := map[string]candidates.Verdict{}
	for _, name := range []string{"category", "seniority", "employment_type", "geography", "skills", "experience", "languages"} {
		verdicts[name] = candidates.Verdict{Result: candidates.Compatible, Score: 1, Evidence: new("fits")}
	}
	return candidates.JobMatch{UserID: "u1", JobID: strings.Repeat("a", 32), Verdicts: verdicts, Score: 76.6, Explanation: "fits"}
}

func payloadQuota() domain.ResourceQuota {
	return domain.ResourceQuota{Name: "scheduler_invocations", Unit: "invocations", Period: "month", Limit: 14_000_000, Cutoff: 12_600_000, EmergencyCutoff: 13_300_000, Used: 11_500_000, Claimed: 11_600_000}
}

func wire(t *testing.T, kind events.Type, userID *string, payload map[string]any) events.Envelope {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	e, err := events.NewEnvelope(events.Envelope{ID: "id", Type: kind, SchemaVersion: 1, OccurredAt: time.Unix(100, 0).UTC(), CorrelationID: "c", UserID: userID, IdempotencyKey: "k", Payload: raw})
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestJobMatchedPayloadConforms(t *testing.T) {
	long := payloadMatch()
	long.Explanation = strings.Repeat("é", 4000)
	long.Verdicts["skills"] = candidates.Verdict{Result: candidates.Unknown, Score: 0.5, Evidence: new(strings.Repeat("x", 900))}
	long.Verdicts["geography"] = candidates.Verdict{Result: candidates.Incompatible}
	long.MatchedSkills = append([]string{"", strings.Repeat("s", 90)}, strings.Split(strings.Repeat("go,", 150), ",")...)
	for name, match := range map[string]candidates.JobMatch{"plain": payloadMatch(), "clipped": long} {
		t.Run(name, func(t *testing.T) {
			payload, ok := events.JobMatchedPayload(match, 60, true)
			if !ok {
				t.Fatal("withheld")
			}
			if payload["score"] != 77 || payload["threshold"] != 60 || payload["notified"] != true {
				t.Fatalf("payload = %v", payload)
			}
			schematest.Check(t, wire(t, events.JobMatched, &match.UserID, payload))
		})
	}
}

func TestJobMatchedPayloadWithheld(t *testing.T) {
	for name, edit := range map[string]func(*candidates.JobMatch){
		"rejected":          func(m *candidates.JobMatch) { m.Rejected = true },
		"missing dimension": func(m *candidates.JobMatch) { delete(m.Verdicts, "skills") },
		"no user":           func(m *candidates.JobMatch) { m.UserID = "" },
		"long user":         func(m *candidates.JobMatch) { m.UserID = strings.Repeat("u", 65) },
		"score":             func(m *candidates.JobMatch) { m.Score = 101 },
	} {
		t.Run(name, func(t *testing.T) {
			match := payloadMatch()
			edit(&match)
			if payload, ok := events.JobMatchedPayload(match, 60, false); ok {
				t.Fatalf("emitted %v", payload)
			}
		})
	}
	if _, ok := events.JobMatchedPayload(payloadMatch(), 101, false); ok {
		t.Fatal("a threshold above 100 must be withheld")
	}
}

func TestQuotaPayloadsConform(t *testing.T) {
	warning, ok := events.QuotaWarningPayload(payloadQuota(), 13_900_000, "OPTIMIZED")
	if !ok {
		t.Fatal("warning withheld")
	}
	critical, ok := events.QuotaCriticalPayload(payloadQuota(), 13_900_000, "CRITICAL")
	if !ok {
		t.Fatal("critical withheld")
	}
	schematest.Check(t, wire(t, events.QuotaWarning, nil, warning), wire(t, events.QuotaCritical, nil, critical))
	want := map[string]any{
		"name": "scheduler_invocations", "unit": "invocations", "period": "month", "used": int64(11_500_000), "claimed": int64(11_600_000),
		"limit": int64(14_000_000), "cutoff": int64(12_600_000), "utilization": 82.14, "forecast": int64(13_900_000), "mode": "CRITICAL",
		"emergency_pool_remaining": int64(1_700_000),
	}
	if !reflect.DeepEqual(critical, want) {
		t.Fatalf("critical = %v, want %v", critical, want)
	}
	drained := payloadQuota()
	drained.Claimed = drained.Limit
	if got, _ := events.QuotaCriticalPayload(drained, 0, "PAUSED"); got["emergency_pool_remaining"] != int64(0) {
		t.Fatalf("pool = %v, want 0", got["emergency_pool_remaining"])
	}
}

func TestQuotaPayloadsWithheld(t *testing.T) {
	for name, edit := range map[string]func(*domain.ResourceQuota){
		"no limit":  func(q *domain.ResourceQuota) { q.Limit = 0 },
		"long name": func(q *domain.ResourceQuota) { q.Name = strings.Repeat("n", 65) },
	} {
		t.Run(name, func(t *testing.T) {
			quota := payloadQuota()
			edit(&quota)
			if _, ok := events.QuotaWarningPayload(quota, 0, "OPTIMIZED"); ok {
				t.Fatal("warning emitted")
			}
			if _, ok := events.QuotaCriticalPayload(quota, 0, "CRITICAL"); ok {
				t.Fatal("critical emitted")
			}
		})
	}
}

func TestQuotaPayloadReportsUseAboveTheLimit(t *testing.T) {
	quota := payloadQuota()
	quota.Used = quota.Limit + quota.Limit/4
	critical, ok := events.QuotaCriticalPayload(quota, 0, "PAUSED")
	if !ok {
		t.Fatal("use above the limit was withheld")
	}
	if critical["utilization"] != float64(125) {
		t.Fatalf("utilization = %v, want 125", critical["utilization"])
	}
	schematest.Check(t, wire(t, events.QuotaCritical, nil, critical))
}
