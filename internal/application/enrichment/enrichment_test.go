package enrichment

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/LESdylan/automate/internal/domain/candidates"
	"github.com/LESdylan/automate/internal/domain/matching"
	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
)

func allDimensions() []matching.Dimension {
	return []matching.Dimension{
		matching.Category,
		matching.Seniority,
		matching.EmploymentType,
		matching.Geography,
		matching.Skills,
		matching.Experience,
		matching.Languages,
	}
}

func baseMatch(score int, rejected bool, verdicts map[matching.Dimension]candidates.Result) matching.Result {
	m := matching.Result{Score: score, Rejected: rejected, Notify: !rejected && score >= 60}
	if rejected {
		m.RejectedBy = []matching.Dimension{matching.Geography}
	}
	for _, d := range allDimensions() {
		verdict, ok := verdicts[d]
		if !ok {
			verdict = candidates.Unknown
		}
		value := 0.5
		switch verdict {
		case candidates.Compatible:
			value = 1
		case candidates.Incompatible:
			value = 0
		}
		reason := "deterministic " + string(d)
		m.Dimensions = append(m.Dimensions, matching.DimensionResult{Dimension: d, Verdict: verdict, Score: value, Reason: reason})
		m.Explanation = append(m.Explanation, fmt.Sprintf("%s: %s (%.2f): %s", d, verdict, value, reason))
	}
	m.Explanation = append(m.Explanation, fmt.Sprintf("score %d, threshold %d, notify %t", m.Score, 60, m.Notify))
	return m
}

func unknownMatch(count, score int, rejected bool) matching.Result {
	verdicts := map[matching.Dimension]candidates.Result{}
	for i, d := range allDimensions() {
		if i < count {
			verdicts[d] = candidates.Unknown
			continue
		}
		verdicts[d] = candidates.Compatible
	}
	return baseMatch(score, rejected, verdicts)
}

func enabledConfig() Config {
	cfg := DefaultConfig()
	cfg.Enabled = true
	return cfg
}

func TestSelect(t *testing.T) {
	for _, tc := range []struct {
		name     string
		enabled  bool
		minKnown int
		mode     rg.OperatingMode
		unknown  int
		score    int
		rejected bool
		want     bool
	}{
		{"disabled", false, 2, rg.Normal, 3, 90, false, false},
		{"ambiguous", true, 2, rg.Normal, 2, 50, false, true},
		{"below ambiguity", true, 2, rg.Normal, 1, 50, false, false},
		{"high value", true, 2, rg.Normal, 0, 75, false, true},
		{"below high value", true, 2, rg.Normal, 0, 74, false, false},
		{"optimized", true, 2, rg.Optimized, 2, 50, false, true},
		{"restricted", true, 2, rg.Restricted, 3, 90, false, false},
		{"critical", true, 2, rg.Critical, 3, 90, false, false},
		{"paused", true, 2, rg.Paused, 3, 90, false, false},
		{"unknown mode", true, 2, rg.OperatingMode(""), 3, 90, false, false},
		{"rejected", true, 2, rg.Normal, 3, 90, true, false},
		{"invalid config", true, 0, rg.Normal, 3, 90, false, false},
		{"top score", true, 2, rg.Normal, 1, 100, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := enabledConfig()
			cfg.Enabled = tc.enabled
			cfg.MinUnknown = tc.minKnown
			got := Select(cfg, unknownMatch(tc.unknown, tc.score, tc.rejected), tc.mode)
			if got != tc.want {
				t.Fatalf("Select = %t, want %t", got, tc.want)
			}
		})
	}
}

func TestBudgetCaps(t *testing.T) {
	day := time.Date(2026, 3, 4, 10, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name       string
		perTick    int
		perDay     int
		admissions []time.Time
		want       []bool
	}{
		{"tick cap", 2, 10, []time.Time{day, day, day}, []bool{true, true, false}},
		{"day cap", 5, 2, []time.Time{day, day, day}, []bool{true, true, false}},
		{"new tick", 1, 10, []time.Time{day, day, day}, []bool{true, false, true}},
		{"new day", 5, 1, []time.Time{day, day.Add(24 * time.Hour), day.Add(24 * time.Hour)}, []bool{true, true, false}},
		{"zero cap", 0, 10, []time.Time{day}, []bool{false}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := enabledConfig()
			cfg.MaxPerTick, cfg.MaxPerDay = tc.perTick, tc.perDay
			b := NewBudget(cfg)
			match := unknownMatch(3, 50, false)
			for i, at := range tc.admissions {
				if tc.name == "new tick" && i == 2 {
					b.BeginTick()
				}
				if got := b.Admit(match, rg.Normal, at); got != tc.want[i] {
					t.Fatalf("admission %d = %t, want %t", i, got, tc.want[i])
				}
			}
		})
	}
}

func TestBudgetRejectsIneligible(t *testing.T) {
	cfg := enabledConfig()
	b := NewBudget(cfg)
	now := time.Date(2026, 3, 4, 10, 0, 0, 0, time.UTC)
	if b.Admit(unknownMatch(3, 90, false), rg.Restricted, now) {
		t.Fatal("admitted in RESTRICTED")
	}
	if tick, day := b.Counts(); tick != 0 || day != 0 {
		t.Fatalf("counts = %d/%d, want 0/0", tick, day)
	}
	if !b.Admit(unknownMatch(3, 50, false), rg.Normal, now) {
		t.Fatal("eligible job refused")
	}
	if tick, day := b.Counts(); tick != 1 || day != 1 {
		t.Fatalf("counts = %d/%d, want 1/1", tick, day)
	}
}

type applyCase struct {
	name        string
	confidence  float64
	verdicts    []Verdict
	base        map[matching.Dimension]candidates.Result
	rejected    bool
	wantScore   int
	wantNotify  bool
	wantVerdict map[matching.Dimension]candidates.Result
	unchanged   bool
}

func TestApply(t *testing.T) {
	confirmed := map[matching.Dimension]candidates.Result{matching.Skills: candidates.Compatible}
	for _, tc := range []applyCase{
		{
			name:        "fills unknown",
			confidence:  0.9,
			verdicts:    []Verdict{{Dimension: matching.Seniority, Verdict: candidates.Compatible, Reason: "mid level stated"}},
			base:        confirmed,
			wantScore:   78,
			wantNotify:  true,
			wantVerdict: map[matching.Dimension]candidates.Result{matching.Seniority: candidates.Compatible},
		},
		{
			name:        "incompatible lowers score without rejecting",
			confidence:  0.9,
			verdicts:    []Verdict{{Dimension: matching.Geography, Verdict: candidates.Incompatible, Reason: "onsite only"}},
			base:        confirmed,
			wantScore:   55,
			wantNotify:  false,
			wantVerdict: map[matching.Dimension]candidates.Result{matching.Geography: candidates.Incompatible},
		},
		{
			name:       "below confidence floor",
			confidence: 0.79,
			verdicts:   []Verdict{{Dimension: matching.Seniority, Verdict: candidates.Compatible, Reason: "guess"}},
			base:       confirmed,
			unchanged:  true,
		},
		{
			name:       "cannot override confirmed compatible",
			confidence: 0.99,
			verdicts:   []Verdict{{Dimension: matching.Skills, Verdict: candidates.Incompatible, Reason: "no go"}},
			base:       confirmed,
			unchanged:  true,
		},
		{
			name:       "cannot override confirmed incompatible",
			confidence: 0.99,
			verdicts:   []Verdict{{Dimension: matching.Skills, Verdict: candidates.Compatible, Reason: "go present"}},
			base:       map[matching.Dimension]candidates.Result{matching.Skills: candidates.Incompatible},
			unchanged:  true,
		},
		{
			name:       "unknown verdict changes nothing",
			confidence: 0.95,
			verdicts:   []Verdict{{Dimension: matching.Seniority, Verdict: candidates.Unknown, Reason: "no evidence"}},
			base:       confirmed,
			unchanged:  true,
		},
		{
			name:       "empty result",
			confidence: 0,
			base:       confirmed,
			unchanged:  true,
		},
		{
			name:        "rejection is preserved",
			confidence:  0.95,
			verdicts:    []Verdict{{Dimension: matching.Seniority, Verdict: candidates.Compatible, Reason: "mid level stated"}},
			base:        confirmed,
			rejected:    true,
			wantScore:   78,
			wantNotify:  false,
			wantVerdict: map[matching.Dimension]candidates.Result{matching.Seniority: candidates.Compatible},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := enabledConfig()
			before := baseMatch(65, tc.rejected, tc.base)
			original := baseMatch(65, tc.rejected, tc.base)
			result := Result{Verdicts: tc.verdicts, Confidence: tc.confidence, Model: "local-test", InputHash: "hash"}
			got := Apply(cfg, before, result)
			defer func() {
				if !reflect.DeepEqual(before, original) {
					t.Error("Apply mutated the input match")
				}
			}()
			if tc.unchanged {
				if !reflect.DeepEqual(got, before) {
					t.Fatalf("match changed: %+v", got)
				}
				return
			}
			assertApplyOutcome(t, before, got, tc)
		})
	}
}

func assertApplyOutcome(t *testing.T, before, got matching.Result, tc applyCase) {
	t.Helper()
	if got.Score != tc.wantScore {
		t.Errorf("score = %d, want %d", got.Score, tc.wantScore)
	}
	if got.Notify != tc.wantNotify {
		t.Errorf("notify = %t, want %t", got.Notify, tc.wantNotify)
	}
	if got.Rejected != before.Rejected || !reflect.DeepEqual(got.RejectedBy, before.RejectedBy) {
		t.Errorf("rejection changed: %t %v", got.Rejected, got.RejectedBy)
	}
	for d, want := range tc.wantVerdict {
		dr := dimensionOf(t, got, d)
		if dr.Verdict != want {
			t.Errorf("%s verdict = %s, want %s", d, dr.Verdict, want)
		}
		if !strings.Contains(dr.Reason, "ai") || !strings.Contains(dr.Reason, "local-test") {
			t.Errorf("%s reason %q is not marked AI-derived", d, dr.Reason)
		}
	}
	for d, want := range tc.base {
		if dr := dimensionOf(t, got, d); dr.Verdict != want {
			t.Errorf("confirmed %s changed to %s", d, dr.Verdict)
		}
	}
	line := explanationLine(t, got, tc.verdicts[0].Dimension)
	if !strings.Contains(line, "ai") || !strings.Contains(line, "local-test") {
		t.Errorf("explanation line %q is not marked AI-derived", line)
	}
}

func TestApplyBoundsScore(t *testing.T) {
	cfg := enabledConfig()
	before := baseMatch(0, false, map[matching.Dimension]candidates.Result{})
	result := Result{
		Confidence: 1,
		Model:      "local-test",
		Verdicts: []Verdict{
			{Dimension: matching.Skills, Verdict: candidates.Compatible, Reason: "ok"},
			{Dimension: matching.Seniority, Verdict: candidates.Compatible, Reason: "ok"},
			{Dimension: matching.Geography, Verdict: candidates.Compatible, Reason: "ok"},
			{Dimension: matching.Experience, Verdict: candidates.Compatible, Reason: "ok"},
			{Dimension: matching.Languages, Verdict: candidates.Compatible, Reason: "ok"},
		},
	}
	got := Apply(cfg, before, result)
	if got.Score != 100 {
		t.Fatalf("score = %d, want 100", got.Score)
	}
	for _, dr := range got.Dimensions {
		if dr.Score < 0 || dr.Score > 1 {
			t.Fatalf("%s score %v out of range", dr.Dimension, dr.Score)
		}
	}
}

func TestApplyRejectsInvalidConfig(t *testing.T) {
	cfg := enabledConfig()
	cfg.MinConfidence = 2
	before := baseMatch(65, false, nil)
	result := Result{Confidence: 1, Verdicts: []Verdict{{Dimension: matching.Seniority, Verdict: candidates.Compatible, Reason: "ok"}}}
	if got := Apply(cfg, before, result); !reflect.DeepEqual(got, before) {
		t.Fatal("invalid configuration changed the match")
	}
}

func TestNoop(t *testing.T) {
	var a Analyzer = Noop{}
	got, err := a.Analyze(context.Background(), Request{JobID: "j"})
	if err != nil {
		t.Fatalf("noop: %v", err)
	}
	if !reflect.DeepEqual(got, Result{}) {
		t.Fatalf("noop result = %+v, want empty", got)
	}
}

func dimensionOf(t *testing.T, m matching.Result, d matching.Dimension) matching.DimensionResult {
	t.Helper()
	for _, dr := range m.Dimensions {
		if dr.Dimension == d {
			return dr
		}
	}
	t.Fatalf("dimension %s missing", d)
	return matching.DimensionResult{}
}

func explanationLine(t *testing.T, m matching.Result, d matching.Dimension) string {
	t.Helper()
	for _, line := range m.Explanation {
		if strings.HasPrefix(line, string(d)+": ") {
			return line
		}
	}
	t.Fatalf("no explanation line for %s", d)
	return ""
}
