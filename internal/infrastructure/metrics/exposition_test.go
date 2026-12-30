package metrics

import (
	"math"
	"regexp"
	"strings"
	"testing"
)

type grammarPatterns struct {
	sample *regexp.Regexp
	help   *regexp.Regexp
	kind   *regexp.Regexp
	labels *regexp.Regexp
}

func newGrammarPatterns() grammarPatterns {
	return grammarPatterns{
		sample: regexp.MustCompile(`^([a-zA-Z_:][a-zA-Z0-9_:]*)(\{[a-zA-Z_][a-zA-Z0-9_]*="(\\.|[^"\\\n])*"(,[a-zA-Z_][a-zA-Z0-9_]*="(\\.|[^"\\\n])*")*\})? (\+Inf|-Inf|NaN|-?[0-9]+(\.[0-9]+)?([eE][+-]?[0-9]+)?)$`),
		help:   regexp.MustCompile(`^# HELP [a-zA-Z_:][a-zA-Z0-9_:]* .*$`),
		kind:   regexp.MustCompile(`^# TYPE [a-zA-Z_:][a-zA-Z0-9_:]* (counter|gauge|histogram)$`),
		labels: regexp.MustCompile(`([a-zA-Z_][a-zA-Z0-9_]*)="((\\.|[^"\\\n])*)"`),
	}
}

func buildGrammarProbeRegistry(t *testing.T) *Registry {
	t.Helper()
	r := NewRegistry(MaxSeries(2), MaxLabelValueBytes(12))
	families, err := Standard(r)
	if err != nil {
		t.Fatalf("register standard families: %v", err)
	}
	families.Ticks.With("ok").Add(1e6)
	families.TickDuration.With().Observe(0.0001)
	families.StepDuration.With("fetch").Observe(2.5)
	families.OperatingMode.With("NORMAL").Set(1)
	families.GovernorUsed.With("gb_seconds", "month").Set(1234.5)
	families.GovernorClaimed.With("requests", "day").Set(-1)
	families.GovernorLimit.With("requests", "day").Set(44640)
	families.Reservations.With("refused").Inc()
	families.Fetches.With("ashby", "ok").Inc()
	families.Fetches.With("lever", "error").Inc()
	families.Fetches.With("greenhouse", "timeout").Inc()
	families.FetchBytes.With("lever", "in").Add(150000)
	families.JobsProcessed.With("ashby", "new").Inc()
	families.Matches.With("notified").Inc()
	families.Notifications.With("sent").Inc()
	families.OutboxDepth.With().Set(0)
	families.TelegramUpdates.With("command", "allowed").Inc()
	families.APIRequests.With("list_jobs", "2xx").Inc()
	families.BuildInfo.With("dev").Set(1)

	escaped := mustCounter(t, r, "jobradar_escaping_total", "Escaping probe.", "outcome")
	escaped.With("a\\b\"c\nd").Inc()
	escaped.With("").Inc()
	return r
}

func validateExpositionLine(t *testing.T, line string, declared map[string]string, counts map[string]int, p grammarPatterns) {
	t.Helper()
	switch {
	case strings.HasPrefix(line, "# HELP "):
		if !p.help.MatchString(line) {
			t.Fatalf("invalid help line: %q", line)
		}
	case strings.HasPrefix(line, "# TYPE "):
		if !p.kind.MatchString(line) {
			t.Fatalf("invalid type line: %q", line)
		}
		fields := strings.Fields(line)
		declared[fields[2]] = fields[3]
	case strings.HasPrefix(line, "#"):
		t.Fatalf("unexpected comment line: %q", line)
	default:
		validateSampleLine(t, line, declared, counts, p)
	}
}

func validateSampleLine(t *testing.T, line string, declared map[string]string, counts map[string]int, p grammarPatterns) {
	t.Helper()
	m := p.sample.FindStringSubmatch(line)
	if m == nil {
		t.Fatalf("sample line does not match name{labels} value: %q", line)
	}
	name := m[1]
	base := strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(name, "_bucket"), "_sum"), "_count")
	typ, ok := declared[base]
	if !ok {
		t.Fatalf("sample %q has no preceding TYPE line", line)
	}
	if typ == "histogram" && base == name {
		t.Fatalf("histogram sample without a suffix: %q", line)
	}
	if typ != "histogram" && base != name {
		t.Fatalf("non-histogram sample with a histogram suffix: %q", line)
	}
	seen := map[string]bool{}
	for _, pair := range p.labels.FindAllStringSubmatch(m[2], -1) {
		if seen[pair[1]] {
			t.Fatalf("duplicate label %q in %q", pair[1], line)
		}
		seen[pair[1]] = true
	}
	counts[base]++
}

func assertHistogramBuckets(t *testing.T, out string, declared map[string]string, counts map[string]int) {
	t.Helper()
	for name, typ := range declared {
		if typ != "histogram" || counts[name] == 0 {
			continue
		}
		if !strings.Contains(out, name+"_bucket{") && !strings.Contains(out, name+"_bucket ") {
			t.Fatalf("histogram %s has no bucket samples", name)
		}
	}
}

func TestSampleLineGrammar(t *testing.T) {
	p := newGrammarPatterns()
	r := buildGrammarProbeRegistry(t)
	out := exposition(t, r)
	if !strings.HasSuffix(out, "\n") {
		t.Fatal("exposition does not end with a newline")
	}
	declared := map[string]string{}
	counts := map[string]int{}
	for _, line := range strings.Split(strings.TrimSuffix(out, "\n"), "\n") {
		validateExpositionLine(t, line, declared, counts, p)
	}
	assertHistogramBuckets(t, out, declared, counts)
	if !strings.Contains(out, `jobradar_escaping_total{outcome="a\\b\"c\nd"} 1`) {
		t.Fatalf("escaped sample missing:\n%s", out)
	}
}

func TestHistogramBucketInvariants(t *testing.T) {
	r := NewRegistry()
	h, err := r.Histogram("jobradar_tick_duration_seconds", "Duration.", []float64{0.1, 1, 10}, "outcome")
	if err != nil {
		t.Fatalf("register histogram: %v", err)
	}
	for _, v := range []float64{0.5, 1, 2, 4, 8, 16, 32} {
		h.With("ok").Observe(v)
	}
	out := exposition(t, r)
	for _, want := range []string{
		"jobradar_tick_duration_seconds_bucket{outcome=\"ok\",le=\"0.1\"} 0\n",
		"jobradar_tick_duration_seconds_bucket{outcome=\"ok\",le=\"1\"} 2\n",
		"jobradar_tick_duration_seconds_bucket{outcome=\"ok\",le=\"10\"} 5\n",
		"jobradar_tick_duration_seconds_bucket{outcome=\"ok\",le=\"+Inf\"} 7\n",
		"jobradar_tick_duration_seconds_count{outcome=\"ok\"} 7\n",
		"jobradar_tick_duration_seconds_sum{outcome=\"ok\"} 63.5\n",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in:\n%s", want, out)
		}
	}
}

func TestUnsortedAndDuplicateBuckets(t *testing.T) {
	r := NewRegistry()
	h, err := r.Histogram("jobradar_tick_duration_seconds", "Duration.", []float64{2, 0.5, 2, 1})
	if err != nil {
		t.Fatalf("register histogram: %v", err)
	}
	h.With().Observe(1.5)
	out := exposition(t, r)
	if strings.Count(out, "_bucket{") != 4 {
		t.Fatalf("want three finite buckets and +Inf:\n%s", out)
	}
	for _, want := range []string{"le=\"0.5\"", "le=\"1\"", "le=\"2\"", "le=\"+Inf\""} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing bucket %s in:\n%s", want, out)
		}
	}
}

func TestDefaultBuckets(t *testing.T) {
	r := NewRegistry()
	h, err := r.Histogram("jobradar_tick_duration_seconds", "Duration.", nil)
	if err != nil {
		t.Fatalf("register histogram: %v", err)
	}
	h.With().Observe(0.5)
	out := exposition(t, r)
	if !strings.Contains(out, "le=\"+Inf\"") {
		t.Fatalf("missing +Inf bucket:\n%s", out)
	}
	if strings.Count(out, "_bucket{") < 2 {
		t.Fatalf("default buckets missing:\n%s", out)
	}
}

func TestSpecialValues(t *testing.T) {
	r := NewRegistry()
	g, err := r.Gauge("jobradar_governor_limit", "Limit.", "resource")
	if err != nil {
		t.Fatalf("register gauge: %v", err)
	}
	g.With("unlimited").Set(math.Inf(1))
	g.With("unknown").Set(math.NaN())
	out := exposition(t, r)
	for _, want := range []string{
		"jobradar_governor_limit{resource=\"unlimited\"} +Inf\n",
		"jobradar_governor_limit{resource=\"unknown\"} NaN\n",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in:\n%s", want, out)
		}
	}
}
