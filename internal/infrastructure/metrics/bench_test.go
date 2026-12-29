package metrics

import "testing"

func BenchmarkCounterWithInc(b *testing.B) {
	r := NewRegistry()
	c, err := r.Counter("jobradar_fetches_total", "Fetches.", "provider", "outcome")
	if err != nil {
		b.Fatalf("register counter: %v", err)
	}
	c.With("ashby", "ok").Inc()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		c.With("ashby", "ok").Inc()
	}
}

func BenchmarkCounterSeriesInc(b *testing.B) {
	r := NewRegistry()
	c, err := r.Counter("jobradar_fetches_total", "Fetches.", "provider", "outcome")
	if err != nil {
		b.Fatalf("register counter: %v", err)
	}
	s := c.With("ashby", "ok")
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		s.Inc()
	}
}

func BenchmarkGaugeWithSet(b *testing.B) {
	r := NewRegistry()
	g, err := r.Gauge("jobradar_governor_used", "Used.", "resource", "period")
	if err != nil {
		b.Fatalf("register gauge: %v", err)
	}
	g.With("requests", "day").Set(0)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		g.With("requests", "day").Set(7)
	}
}

func BenchmarkHistogramWithObserve(b *testing.B) {
	r := NewRegistry()
	h, err := r.Histogram("jobradar_step_duration_seconds", "Duration.", []float64{0.1, 0.5, 1, 2, 5}, "step")
	if err != nil {
		b.Fatalf("register histogram: %v", err)
	}
	h.With("fetch").Observe(0.2)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		h.With("fetch").Observe(0.2)
	}
}

func BenchmarkOverflowWithInc(b *testing.B) {
	r := NewRegistry(MaxSeries(1))
	c, err := r.Counter("jobradar_fetches_total", "Fetches.", "provider")
	if err != nil {
		b.Fatalf("register counter: %v", err)
	}
	c.With("ashby").Inc()
	c.With("lever").Inc()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		c.With("greenhouse").Inc()
	}
}
