package metrics

import (
	"math"
	"strconv"
	"strings"
	"sync"
	"testing"
)

const overflowBlock = "# HELP jobradar_metrics_overflow_total Samples redirected to an overflow series after a family reached its label-combination limit.\n" +
	"# TYPE jobradar_metrics_overflow_total counter\n" +
	"jobradar_metrics_overflow_total 0\n"

func exposition(t *testing.T, r *Registry) string {
	t.Helper()
	var b strings.Builder
	if _, err := r.WriteTo(&b); err != nil {
		t.Fatalf("write exposition: %v", err)
	}
	return b.String()
}

func mustCounter(t *testing.T, r *Registry, name, help string, labels ...string) Counter {
	t.Helper()
	h, err := r.Counter(name, help, labels...)
	if err != nil {
		t.Fatalf("register counter: %v", err)
	}
	return h
}

func mustGauge(t *testing.T, r *Registry, name, help string, labels ...string) Gauge {
	t.Helper()
	h, err := r.Gauge(name, help, labels...)
	if err != nil {
		t.Fatalf("register gauge: %v", err)
	}
	return h
}

func mustHistogram(t *testing.T, r *Registry, name, help string, buckets []float64, labels ...string) Histogram {
	t.Helper()
	h, err := r.Histogram(name, help, buckets, labels...)
	if err != nil {
		t.Fatalf("register histogram: %v", err)
	}
	return h
}

func TestExpositionGolden(t *testing.T) {
	for _, c := range []struct {
		name  string
		build func(t *testing.T, r *Registry)
		want  string
	}{
		{
			name: "empty registry",
			build: func(*testing.T, *Registry) {
			},
			want: overflowBlock,
		},
		{
			name: "counter without labels",
			build: func(t *testing.T, r *Registry) {
				mustCounter(t, r, "jobradar_outbox_drained_total", "Outbox messages drained.").With().Add(3)
			},
			want: overflowBlock +
				"# HELP jobradar_outbox_drained_total Outbox messages drained.\n" +
				"# TYPE jobradar_outbox_drained_total counter\n" +
				"jobradar_outbox_drained_total 3\n",
		},
		{
			name: "counter with labels sorted by value",
			build: func(t *testing.T, r *Registry) {
				h := mustCounter(t, r, "jobradar_ticks_total", "Ticks by outcome.", "outcome")
				h.With("ok").Add(2)
				h.With("error").Inc()
				h.With("ok").Inc()
			},
			want: overflowBlock +
				"# HELP jobradar_ticks_total Ticks by outcome.\n" +
				"# TYPE jobradar_ticks_total counter\n" +
				"jobradar_ticks_total{outcome=\"error\"} 1\n" +
				"jobradar_ticks_total{outcome=\"ok\"} 3\n",
		},
		{
			name: "counter with two labels",
			build: func(t *testing.T, r *Registry) {
				h := mustCounter(t, r, "jobradar_fetches_total", "Fetches by provider and outcome.", "provider", "outcome")
				h.With("lever", "ok").Add(4)
				h.With("ashby", "error").Inc()
				h.With("ashby", "ok").Add(2)
			},
			want: "# HELP jobradar_fetches_total Fetches by provider and outcome.\n" +
				"# TYPE jobradar_fetches_total counter\n" +
				"jobradar_fetches_total{provider=\"ashby\",outcome=\"error\"} 1\n" +
				"jobradar_fetches_total{provider=\"ashby\",outcome=\"ok\"} 2\n" +
				"jobradar_fetches_total{provider=\"lever\",outcome=\"ok\"} 4\n" +
				overflowBlock,
		},
		{
			name: "gauge with fractional and negative values",
			build: func(t *testing.T, r *Registry) {
				h := mustGauge(t, r, "jobradar_governor_used", "Governor used units.", "resource", "period")
				h.With("gb_seconds", "month").Set(1234.5)
				h.With("requests", "day").Set(-2)
				h.With("requests", "month").Set(0)
			},
			want: "# HELP jobradar_governor_used Governor used units.\n" +
				"# TYPE jobradar_governor_used gauge\n" +
				"jobradar_governor_used{resource=\"gb_seconds\",period=\"month\"} 1234.5\n" +
				"jobradar_governor_used{resource=\"requests\",period=\"day\"} -2\n" +
				"jobradar_governor_used{resource=\"requests\",period=\"month\"} 0\n" +
				overflowBlock,
		},
		{
			name: "histogram buckets sum and count",
			build: func(t *testing.T, r *Registry) {
				h := mustHistogram(t, r, "jobradar_tick_duration_seconds", "Tick duration in seconds.", []float64{0.5, 1, 2}, "outcome")
				h.With("ok").Observe(0.25)
				h.With("ok").Observe(1)
				h.With("ok").Observe(5)
			},
			want: overflowBlock +
				"# HELP jobradar_tick_duration_seconds Tick duration in seconds.\n" +
				"# TYPE jobradar_tick_duration_seconds histogram\n" +
				"jobradar_tick_duration_seconds_bucket{outcome=\"ok\",le=\"0.5\"} 1\n" +
				"jobradar_tick_duration_seconds_bucket{outcome=\"ok\",le=\"1\"} 2\n" +
				"jobradar_tick_duration_seconds_bucket{outcome=\"ok\",le=\"2\"} 2\n" +
				"jobradar_tick_duration_seconds_bucket{outcome=\"ok\",le=\"+Inf\"} 3\n" +
				"jobradar_tick_duration_seconds_sum{outcome=\"ok\"} 6.25\n" +
				"jobradar_tick_duration_seconds_count{outcome=\"ok\"} 3\n",
		},
		{
			name: "family without samples",
			build: func(t *testing.T, r *Registry) {
				mustHistogram(t, r, "jobradar_step_duration_seconds", "Step duration in seconds.", []float64{1}, "step")
			},
			want: overflowBlock +
				"# HELP jobradar_step_duration_seconds Step duration in seconds.\n" +
				"# TYPE jobradar_step_duration_seconds histogram\n",
		},
		{
			name: "label value escaping",
			build: func(t *testing.T, r *Registry) {
				mustCounter(t, r, "jobradar_ticks_total", "Ticks by outcome.", "outcome").With("a\\b\"c\nd").Inc()
			},
			want: overflowBlock +
				"# HELP jobradar_ticks_total Ticks by outcome.\n" +
				"# TYPE jobradar_ticks_total counter\n" +
				`jobradar_ticks_total{outcome="a\\b\"c\nd"} 1` + "\n",
		},
		{
			name: "help escaping",
			build: func(t *testing.T, r *Registry) {
				mustCounter(t, r, "jobradar_ticks_total", "Ticks by \\ outcome.\nSecond line.", "outcome").With("ok").Inc()
			},
			want: overflowBlock +
				`# HELP jobradar_ticks_total Ticks by \\ outcome.\nSecond line.` + "\n" +
				"# TYPE jobradar_ticks_total counter\n" +
				"jobradar_ticks_total{outcome=\"ok\"} 1\n",
		},
		{
			name: "families sorted by name",
			build: func(t *testing.T, r *Registry) {
				mustGauge(t, r, "jobradar_zulu", "Last family registered first.").With().Set(7)
				mustCounter(t, r, "jobradar_alpha_total", "First family registered last.").With().Inc()
			},
			want: "# HELP jobradar_alpha_total First family registered last.\n" +
				"# TYPE jobradar_alpha_total counter\n" +
				"jobradar_alpha_total 1\n" +
				overflowBlock +
				"# HELP jobradar_zulu Last family registered first.\n" +
				"# TYPE jobradar_zulu gauge\n" +
				"jobradar_zulu 7\n",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := NewRegistry()
			c.build(t, r)
			if got := exposition(t, r); got != c.want {
				t.Fatalf("exposition mismatch\ngot:\n%s\nwant:\n%s", got, c.want)
			}
		})
	}
}

func TestHistogramWithoutLabelsExposition(t *testing.T) {
	r := NewRegistry()
	h, err := r.Histogram("jobradar_tick_duration_seconds", "Tick duration in seconds.", []float64{1, 4})
	if err != nil {
		t.Fatalf("register histogram: %v", err)
	}
	h.With().Observe(2)
	want := overflowBlock +
		"# HELP jobradar_tick_duration_seconds Tick duration in seconds.\n" +
		"# TYPE jobradar_tick_duration_seconds histogram\n" +
		"jobradar_tick_duration_seconds_bucket{le=\"1\"} 0\n" +
		"jobradar_tick_duration_seconds_bucket{le=\"4\"} 1\n" +
		"jobradar_tick_duration_seconds_bucket{le=\"+Inf\"} 1\n" +
		"jobradar_tick_duration_seconds_sum 2\n" +
		"jobradar_tick_duration_seconds_count 1\n"
	if got := exposition(t, r); got != want {
		t.Fatalf("exposition mismatch\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func TestExpositionDeterminism(t *testing.T) {
	build := func(reverse bool) *Registry {
		r := NewRegistry()
		fetches, err := r.Counter("jobradar_fetches_total", "Fetches.", "provider", "outcome")
		if err != nil {
			t.Fatalf("register counter: %v", err)
		}
		mode, err := r.Gauge("jobradar_operating_mode", "Operating mode.", "mode")
		if err != nil {
			t.Fatalf("register gauge: %v", err)
		}
		duration, err := r.Histogram("jobradar_tick_duration_seconds", "Duration.", []float64{0.5, 2}, "outcome")
		if err != nil {
			t.Fatalf("register histogram: %v", err)
		}
		providers := []string{"greenhouse", "lever", "ashby"}
		modes := []string{"NORMAL", "PAUSED", "CRITICAL"}
		if reverse {
			providers = []string{"ashby", "lever", "greenhouse"}
			modes = []string{"CRITICAL", "PAUSED", "NORMAL"}
		}
		values := map[string]float64{"NORMAL": 0, "PAUSED": 1, "CRITICAL": 2}
		for _, p := range providers {
			fetches.With(p, "ok").Add(2)
			fetches.With(p, "error").Inc()
		}
		for _, m := range modes {
			mode.With(m).Set(values[m])
			duration.With(strings.ToLower(m)).Observe(values[m] + 0.5)
		}
		return r
	}
	first := exposition(t, build(false))
	second := exposition(t, build(true))
	if first != second {
		t.Fatalf("insertion order changed the exposition\nfirst:\n%s\nsecond:\n%s", first, second)
	}
	r := build(false)
	if again := exposition(t, r); again != first {
		t.Fatalf("repeated scrape changed the exposition\nfirst:\n%s\nagain:\n%s", first, again)
	}
}

func TestRegistrationConflicts(t *testing.T) {
	for _, c := range []struct {
		name    string
		first   func(r *Registry) error
		second  func(r *Registry) error
		wantErr bool
	}{
		{
			name: "counter then gauge",
			first: func(r *Registry) error {
				_, err := r.Counter("jobradar_ticks_total", "Ticks.", "outcome")
				return err
			},
			second: func(r *Registry) error {
				_, err := r.Gauge("jobradar_ticks_total", "Ticks.", "outcome")
				return err
			},
			wantErr: true,
		},
		{
			name: "counter then histogram",
			first: func(r *Registry) error {
				_, err := r.Counter("jobradar_tick_duration_seconds", "Duration.", "outcome")
				return err
			},
			second: func(r *Registry) error {
				_, err := r.Histogram("jobradar_tick_duration_seconds", "Duration.", []float64{1}, "outcome")
				return err
			},
			wantErr: true,
		},
		{
			name: "different label names",
			first: func(r *Registry) error {
				_, err := r.Counter("jobradar_fetches_total", "Fetches.", "provider")
				return err
			},
			second: func(r *Registry) error {
				_, err := r.Counter("jobradar_fetches_total", "Fetches.", "outcome")
				return err
			},
			wantErr: true,
		},
		{
			name: "different label order",
			first: func(r *Registry) error {
				_, err := r.Counter("jobradar_fetches_total", "Fetches.", "provider", "outcome")
				return err
			},
			second: func(r *Registry) error {
				_, err := r.Counter("jobradar_fetches_total", "Fetches.", "outcome", "provider")
				return err
			},
			wantErr: true,
		},
		{
			name: "different label count",
			first: func(r *Registry) error {
				_, err := r.Counter("jobradar_fetches_total", "Fetches.", "provider")
				return err
			},
			second: func(r *Registry) error {
				_, err := r.Counter("jobradar_fetches_total", "Fetches.", "provider", "outcome")
				return err
			},
			wantErr: true,
		},
		{
			name: "different buckets",
			first: func(r *Registry) error {
				_, err := r.Histogram("jobradar_tick_duration_seconds", "Duration.", []float64{1, 2})
				return err
			},
			second: func(r *Registry) error {
				_, err := r.Histogram("jobradar_tick_duration_seconds", "Duration.", []float64{1, 3})
				return err
			},
			wantErr: true,
		},
		{
			name: "identical counter",
			first: func(r *Registry) error {
				_, err := r.Counter("jobradar_ticks_total", "Ticks.", "outcome")
				return err
			},
			second: func(r *Registry) error {
				_, err := r.Counter("jobradar_ticks_total", "Ticks.", "outcome")
				return err
			},
		},
		{
			name: "identical histogram with unsorted buckets",
			first: func(r *Registry) error {
				_, err := r.Histogram("jobradar_tick_duration_seconds", "Duration.", []float64{1, 2})
				return err
			},
			second: func(r *Registry) error {
				_, err := r.Histogram("jobradar_tick_duration_seconds", "Duration.", []float64{2, 1, 2})
				return err
			},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := NewRegistry()
			if err := c.first(r); err != nil {
				t.Fatalf("first registration: %v", err)
			}
			err := c.second(r)
			if c.wantErr && err == nil {
				t.Fatal("second registration succeeded, want an error")
			}
			if !c.wantErr && err != nil {
				t.Fatalf("second registration: %v", err)
			}
		})
	}
}

func TestRegistrationInvalidNames(t *testing.T) {
	for _, c := range []struct {
		name      string
		metric    string
		labels    []string
		buckets   []float64
		histogram bool
	}{
		{name: "empty metric name", metric: ""},
		{name: "metric name with a dash", metric: "jobradar-ticks"},
		{name: "metric name starting with a digit", metric: "42ticks"},
		{name: "metric name with a dot", metric: "jobradar.ticks"},
		{name: "empty label name", metric: "jobradar_ticks_total", labels: []string{""}},
		{name: "label name with a dash", metric: "jobradar_ticks_total", labels: []string{"status-class"}},
		{name: "label name starting with a digit", metric: "jobradar_ticks_total", labels: []string{"1outcome"}},
		{name: "duplicate label name", metric: "jobradar_ticks_total", labels: []string{"outcome", "outcome"}},
		{name: "reserved le label", metric: "jobradar_tick_duration_seconds", labels: []string{"le"}, histogram: true},
		{name: "nan bucket", metric: "jobradar_tick_duration_seconds", buckets: []float64{math.NaN()}, histogram: true},
		{name: "infinite bucket", metric: "jobradar_tick_duration_seconds", buckets: []float64{math.Inf(1)}, histogram: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := NewRegistry()
			var err error
			if c.histogram {
				_, err = r.Histogram(c.metric, "Help.", c.buckets, c.labels...)
			} else {
				_, err = r.Counter(c.metric, "Help.", c.labels...)
			}
			if err == nil {
				t.Fatal("registration succeeded, want an error")
			}
		})
	}
}

func TestRepeatedRegistrationSharesSeries(t *testing.T) {
	r := NewRegistry()
	first, err := r.Counter("jobradar_ticks_total", "Ticks.", "outcome")
	if err != nil {
		t.Fatalf("register counter: %v", err)
	}
	second, err := r.Counter("jobradar_ticks_total", "Ticks.", "outcome")
	if err != nil {
		t.Fatalf("register counter again: %v", err)
	}
	first.With("ok").Inc()
	second.With("ok").Add(2)
	want := overflowBlock +
		"# HELP jobradar_ticks_total Ticks.\n" +
		"# TYPE jobradar_ticks_total counter\n" +
		"jobradar_ticks_total{outcome=\"ok\"} 3\n"
	if got := exposition(t, r); got != want {
		t.Fatalf("exposition mismatch\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func assertOverflowExposition(t *testing.T, out, firstLabel string) {
	t.Helper()
	if strings.Contains(out, firstLabel+`="c"`) {
		t.Fatalf("third combination kept its own series:\n%s", out)
	}
	if !strings.Contains(out, `"other"`) {
		t.Fatalf("overflow series missing:\n%s", out)
	}
	if !strings.Contains(out, "jobradar_metrics_overflow_total 2\n") {
		t.Fatalf("overflow counter does not count the two redirected samples:\n%s", out)
	}
}

func TestCardinalityOverflow(t *testing.T) {
	for _, c := range []struct {
		name       string
		firstLabel string
		observe    func(t *testing.T, r *Registry) func(values ...string)
	}{
		{
			name:       "counter",
			firstLabel: "provider",
			observe: func(t *testing.T, r *Registry) func(values ...string) {
				h := mustCounter(t, r, "jobradar_fetches_total", "Fetches.", "provider", "outcome")
				return func(values ...string) { h.With(values...).Inc() }
			},
		},
		{
			name:       "gauge",
			firstLabel: "resource",
			observe: func(t *testing.T, r *Registry) func(values ...string) {
				h := mustGauge(t, r, "jobradar_governor_used", "Used.", "resource", "period")
				return func(values ...string) { h.With(values...).Set(1) }
			},
		},
		{
			name:       "histogram",
			firstLabel: "step",
			observe: func(t *testing.T, r *Registry) func(values ...string) {
				h := mustHistogram(t, r, "jobradar_step_duration_seconds", "Duration.", []float64{1}, "step", "outcome")
				return func(values ...string) { h.With(values...).Observe(0.5) }
			},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := NewRegistry(MaxSeries(2))
			observe := c.observe(t, r)
			observe("a", "ok")
			observe("b", "ok")
			observe("c", "ok")
			observe("d", "error")
			observe("a", "ok")
			assertOverflowExposition(t, exposition(t, r), c.firstLabel)
		})
	}
}

func TestOverflowSeriesCount(t *testing.T) {
	r := NewRegistry(MaxSeries(1))
	h, err := r.Counter("jobradar_fetches_total", "Fetches.", "provider")
	if err != nil {
		t.Fatalf("register counter: %v", err)
	}
	for _, p := range []string{"ashby", "lever", "greenhouse", "lever"} {
		h.With(p).Inc()
	}
	want := "# HELP jobradar_fetches_total Fetches.\n" +
		"# TYPE jobradar_fetches_total counter\n" +
		"jobradar_fetches_total{provider=\"ashby\"} 1\n" +
		"jobradar_fetches_total{provider=\"other\"} 3\n" +
		"# HELP jobradar_metrics_overflow_total Samples redirected to an overflow series after a family reached its label-combination limit.\n" +
		"# TYPE jobradar_metrics_overflow_total counter\n" +
		"jobradar_metrics_overflow_total 3\n"
	if got := exposition(t, r); got != want {
		t.Fatalf("exposition mismatch\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func TestLabelValueLengthLimit(t *testing.T) {
	r := NewRegistry(MaxLabelValueBytes(8))
	h, err := r.Counter("jobradar_fetches_total", "Fetches.", "provider")
	if err != nil {
		t.Fatalf("register counter: %v", err)
	}
	h.With("abcdefgh_first").Inc()
	h.With("abcdefgh_second").Inc()
	h.With("short").Inc()
	want := "# HELP jobradar_fetches_total Fetches.\n" +
		"# TYPE jobradar_fetches_total counter\n" +
		"jobradar_fetches_total{provider=\"abcdefgh\"} 2\n" +
		"jobradar_fetches_total{provider=\"short\"} 1\n" +
		overflowBlock
	if got := exposition(t, r); got != want {
		t.Fatalf("exposition mismatch\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func TestLabelValueTruncationKeepsUTF8(t *testing.T) {
	r := NewRegistry(MaxLabelValueBytes(2))
	h, err := r.Counter("jobradar_fetches_total", "Fetches.", "provider")
	if err != nil {
		t.Fatalf("register counter: %v", err)
	}
	h.With("aébc").Inc()
	out := exposition(t, r)
	if !strings.Contains(out, "jobradar_fetches_total{provider=\"a\"} 1\n") {
		t.Fatalf("truncation split a rune:\n%s", out)
	}
}

func TestWrongLabelCountGoesToOverflow(t *testing.T) {
	r := NewRegistry()
	h, err := r.Counter("jobradar_fetches_total", "Fetches.", "provider", "outcome")
	if err != nil {
		t.Fatalf("register counter: %v", err)
	}
	h.With("ashby").Inc()
	out := exposition(t, r)
	if !strings.Contains(out, "jobradar_fetches_total{provider=\"other\",outcome=\"other\"} 1\n") {
		t.Fatalf("short label list did not reach the overflow series:\n%s", out)
	}
	if !strings.Contains(out, "jobradar_metrics_overflow_total 1\n") {
		t.Fatalf("overflow counter missing:\n%s", out)
	}
}

func TestZeroHandleIsInert(t *testing.T) {
	var c Counter
	var g Gauge
	var h Histogram
	c.With("ok").Inc()
	c.With("ok").Add(2)
	g.With("ok").Set(1)
	h.With("ok").Observe(1)
	r := NewRegistry()
	if got := exposition(t, r); got != overflowBlock {
		t.Fatalf("zero handles registered something:\n%s", got)
	}
}

func TestConcurrentIncrements(t *testing.T) {
	r := NewRegistry()
	ticks, err := r.Counter("jobradar_ticks_total", "Ticks.", "outcome")
	if err != nil {
		t.Fatalf("register counter: %v", err)
	}
	depth, err := r.Gauge("jobradar_outbox_depth", "Outbox depth.")
	if err != nil {
		t.Fatalf("register gauge: %v", err)
	}
	duration, err := r.Histogram("jobradar_tick_duration_seconds", "Duration.", []float64{1, 2})
	if err != nil {
		t.Fatalf("register histogram: %v", err)
	}
	const workers, rounds = 8, 500
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range rounds {
				ticks.With("ok").Inc()
				ticks.With("error").Add(2)
				depth.With().Set(1)
				duration.With().Observe(0.5)
			}
		}()
	}
	wg.Wait()
	out := exposition(t, r)
	for _, want := range []string{
		"jobradar_ticks_total{outcome=\"ok\"} 4000\n",
		"jobradar_ticks_total{outcome=\"error\"} 8000\n",
		"jobradar_outbox_depth 1\n",
		"jobradar_tick_duration_seconds_count 4000\n",
		"jobradar_tick_duration_seconds_sum 2000\n",
		"jobradar_tick_duration_seconds_bucket{le=\"1\"} 4000\n",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in:\n%s", want, out)
		}
	}
}

func registerAndIncWorker(t *testing.T, r *Registry, id, rounds int) {
	t.Helper()
	h, err := r.Counter("jobradar_fetches_total", "Fetches.", "provider")
	if err != nil {
		t.Errorf("register counter: %v", err)
		return
	}
	for range rounds {
		h.With("p" + strconv.Itoa(id)).Inc()
	}
}

func scrapeWorker(t *testing.T, r *Registry, rounds int) {
	t.Helper()
	for range rounds {
		var b strings.Builder
		if _, err := r.WriteTo(&b); err != nil {
			t.Errorf("write exposition: %v", err)
			return
		}
	}
}

func TestConcurrentRegistrationAndScrape(t *testing.T) {
	r := NewRegistry(MaxSeries(4))
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			registerAndIncWorker(t, r, id, 50)
		}(i)
	}
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			scrapeWorker(t, r, 20)
		}()
	}
	wg.Wait()
	out := exposition(t, r)
	if !strings.Contains(out, "jobradar_metrics_overflow_total 200\n") {
		t.Fatalf("overflow total wrong:\n%s", out)
	}
}

func TestHotPathAllocations(t *testing.T) {
	r := NewRegistry()
	counter, err := r.Counter("jobradar_fetches_total", "Fetches.", "provider", "outcome")
	if err != nil {
		t.Fatalf("register counter: %v", err)
	}
	gauge, err := r.Gauge("jobradar_governor_used", "Used.", "resource", "period")
	if err != nil {
		t.Fatalf("register gauge: %v", err)
	}
	histogram, err := r.Histogram("jobradar_step_duration_seconds", "Duration.", []float64{0.1, 0.5, 1, 2}, "step")
	if err != nil {
		t.Fatalf("register histogram: %v", err)
	}
	counter.With("ashby", "ok").Inc()
	gauge.With("requests", "day").Set(0)
	histogram.With("fetch").Observe(0.2)
	for _, c := range []struct {
		name string
		run  func()
	}{
		{name: "counter with", run: func() { counter.With("ashby", "ok").Inc() }},
		{name: "counter add", run: func() { counter.With("ashby", "ok").Add(3) }},
		{name: "gauge set", run: func() { gauge.With("requests", "day").Set(7) }},
		{name: "histogram observe", run: func() { histogram.With("fetch").Observe(0.2) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			if n := testing.AllocsPerRun(1000, c.run); n != 0 {
				t.Fatalf("%s allocates %.1f times per operation, want 0", c.name, n)
			}
		})
	}
}
