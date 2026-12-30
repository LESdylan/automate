package metrics

import (
	"fmt"
	"math"
	"slices"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

const (
	defaultMaxSeries      = 200
	defaultMaxValueBytes  = 64
	defaultCollectTimeout = 2 * time.Second
	defaultScrapeTimeout  = 5 * time.Second
	overflowLabelValue    = "other"
	overflowMetricName    = "jobradar_metrics_overflow_total"
	overflowMetricHelp    = "Samples redirected to an overflow series after a family reached its label-combination limit."
	bucketLabel           = "le"
)

type kind uint8

const (
	counterKind kind = iota
	gaugeKind
	histogramKind
)

func (k kind) String() string {
	switch k {
	case counterKind:
		return "counter"
	case gaugeKind:
		return "gauge"
	default:
		return "histogram"
	}
}

type Option func(*Registry)

func MaxSeries(n int) Option {
	return func(r *Registry) {
		if n > 0 {
			r.maxSeries = n
		}
	}
}

func MaxLabelValueBytes(n int) Option {
	return func(r *Registry) {
		if n > 0 {
			r.maxValueBytes = n
		}
	}
}

func CollectTimeout(d time.Duration) Option {
	return func(r *Registry) {
		if d > 0 {
			r.collectTimeout = d
		}
	}
}

func ScrapeTimeout(d time.Duration) Option {
	return func(r *Registry) {
		if d > 0 {
			r.scrapeTimeout = d
		}
	}
}

type Registry struct {
	mu             sync.RWMutex
	families       map[string]*family
	maxSeries      int
	maxValueBytes  int
	collectTimeout time.Duration
	scrapeTimeout  time.Duration
	collectMu      sync.Mutex
	collect        func()
	overflow       *series
}

func NewRegistry(opts ...Option) *Registry {
	r := &Registry{
		families:       make(map[string]*family),
		maxSeries:      defaultMaxSeries,
		maxValueBytes:  defaultMaxValueBytes,
		collectTimeout: defaultCollectTimeout,
		scrapeTimeout:  defaultScrapeTimeout,
	}
	for _, opt := range opts {
		opt(r)
	}
	f := &family{
		name:          overflowMetricName,
		help:          overflowMetricHelp,
		kind:          counterKind,
		maxSeries:     1,
		maxValueBytes: r.maxValueBytes,
	}
	f.root.series = newSeries(nil, 0, nil)
	r.families[overflowMetricName] = f
	r.overflow = f.root.series
	return r
}

func (r *Registry) Counter(name, help string, labelNames ...string) (Counter, error) {
	f, err := r.register(counterKind, name, help, nil, labelNames)
	return Counter{f: f}, err
}

func (r *Registry) Gauge(name, help string, labelNames ...string) (Gauge, error) {
	f, err := r.register(gaugeKind, name, help, nil, labelNames)
	return Gauge{f: f}, err
}

func (r *Registry) Histogram(name, help string, buckets []float64, labelNames ...string) (Histogram, error) {
	f, err := r.register(histogramKind, name, help, buckets, labelNames)
	return Histogram{f: f}, err
}

func (r *Registry) Collect(fn func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.collect = fn
}

func (r *Registry) register(k kind, name, help string, buckets []float64, labels []string) (*family, error) {
	bounds, err := validateRegistration(k, name, buckets, labels)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if existing, ok := r.families[name]; ok {
		if existing.kind != k || !slices.Equal(existing.labels, labels) || !slices.Equal(existing.buckets, bounds) {
			return nil, fmt.Errorf("metrics: %s is already registered with a different type, label set or buckets", name)
		}
		return existing, nil
	}
	f := &family{
		name:          name,
		help:          help,
		kind:          k,
		labels:        slices.Clone(labels),
		buckets:       bounds,
		maxSeries:     r.maxSeries,
		maxValueBytes: r.maxValueBytes,
		redirect:      r.overflow,
	}
	if len(f.labels) == 0 {
		f.root.series = newSeries(nil, len(bounds), nil)
	}
	r.families[name] = f
	return f, nil
}

func validateRegistration(k kind, name string, buckets []float64, labels []string) ([]float64, error) {
	if !validMetricName(name) {
		return nil, fmt.Errorf("metrics: invalid metric name %q", name)
	}
	seen := make(map[string]bool, len(labels))
	for _, l := range labels {
		if !validLabelName(l) {
			return nil, fmt.Errorf("metrics: invalid label name %q for %s", l, name)
		}
		if seen[l] {
			return nil, fmt.Errorf("metrics: duplicate label name %q for %s", l, name)
		}
		seen[l] = true
		if k == histogramKind && l == bucketLabel {
			return nil, fmt.Errorf("metrics: label name %q is reserved for histogram buckets", l)
		}
	}
	if k != histogramKind {
		return nil, nil
	}
	bounds, err := normalizeBuckets(buckets)
	if err != nil {
		return nil, fmt.Errorf("metrics: %s: %w", name, err)
	}
	return bounds, nil
}

type family struct {
	name          string
	help          string
	kind          kind
	labels        []string
	buckets       []float64
	maxSeries     int
	maxValueBytes int
	redirect      *series
	mu            sync.RWMutex
	root          node
	count         int
	overflow      *series
}

type node struct {
	children map[string]*node
	series   *series
}

type series struct {
	values   []string
	redirect *series
	bits     atomic.Uint64
	buckets  []atomic.Uint64
	sum      atomic.Uint64
	count    atomic.Uint64
}

func newSeries(values []string, buckets int, redirect *series) *series {
	s := &series{values: values, redirect: redirect}
	if buckets > 0 {
		s.buckets = make([]atomic.Uint64, buckets+1)
	}
	return s
}

func (f *family) lookup(values []string) *series {
	if len(f.labels) == 0 {
		return f.root.series
	}
	if len(values) != len(f.labels) {
		return f.overflowSeries()
	}
	f.mu.RLock()
	n := &f.root
	for _, v := range values {
		child, ok := n.children[clampValue(v, f.maxValueBytes)]
		if !ok {
			n = nil
			break
		}
		n = child
	}
	var s *series
	if n != nil {
		s = n.series
	}
	f.mu.RUnlock()
	if s != nil {
		return s
	}
	return f.insert(values)
}

func (f *family) insert(values []string) *series {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := &f.root
	for _, v := range values {
		child, ok := n.children[clampValue(v, f.maxValueBytes)]
		if !ok {
			n = nil
			break
		}
		n = child
	}
	if n != nil && n.series != nil {
		return n.series
	}
	if f.count >= f.maxSeries {
		return f.overflowLocked()
	}
	stored := make([]string, len(values))
	n = &f.root
	for i, v := range values {
		v = clampValue(v, f.maxValueBytes)
		stored[i] = v
		if n.children == nil {
			n.children = make(map[string]*node)
		}
		child, ok := n.children[v]
		if !ok {
			child = &node{}
			n.children[v] = child
		}
		n = child
	}
	if n.series == nil {
		n.series = newSeries(stored, len(f.buckets), nil)
		f.count++
	}
	return n.series
}

func (f *family) overflowSeries() *series {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.overflowLocked()
}

func (f *family) overflowLocked() *series {
	if f.overflow == nil {
		values := make([]string, len(f.labels))
		for i := range values {
			values[i] = overflowLabelValue
		}
		f.overflow = newSeries(values, len(f.buckets), f.redirect)
	}
	return f.overflow
}

func clampValue(v string, limit int) string {
	if len(v) <= limit {
		return v
	}
	v = v[:limit]
	for len(v) > 0 {
		r, size := utf8.DecodeLastRuneInString(v)
		if r != utf8.RuneError || size > 1 {
			break
		}
		v = v[:len(v)-1]
	}
	return v
}

func (s *series) add(v float64) {
	if s == nil {
		return
	}
	if s.redirect != nil {
		s.redirect.add(1)
	}
	addFloat(&s.bits, v)
}

func (s *series) set(v float64) {
	if s == nil {
		return
	}
	if s.redirect != nil {
		s.redirect.add(1)
	}
	s.bits.Store(math.Float64bits(v))
}

func (s *series) observe(v float64, bounds []float64) {
	if s == nil {
		return
	}
	if s.redirect != nil {
		s.redirect.add(1)
	}
	i, _ := slices.BinarySearch(bounds, v)
	if math.IsNaN(v) {
		i = len(bounds)
	}
	s.buckets[i].Add(1)
	s.count.Add(1)
	addFloat(&s.sum, v)
}

func addFloat(dst *atomic.Uint64, v float64) {
	for {
		old := dst.Load()
		if dst.CompareAndSwap(old, math.Float64bits(math.Float64frombits(old)+v)) {
			return
		}
	}
}

type Counter struct{ f *family }

func (c Counter) With(labelValues ...string) CounterSeries {
	if c.f == nil {
		return CounterSeries{}
	}
	return CounterSeries{s: c.f.lookup(labelValues)}
}

type CounterSeries struct{ s *series }

func (s CounterSeries) Inc() { s.s.add(1) }

func (s CounterSeries) Add(v float64) { s.s.add(v) }

type Gauge struct{ f *family }

func (g Gauge) With(labelValues ...string) GaugeSeries {
	if g.f == nil {
		return GaugeSeries{}
	}
	return GaugeSeries{s: g.f.lookup(labelValues)}
}

type GaugeSeries struct{ s *series }

func (s GaugeSeries) Set(v float64) { s.s.set(v) }

type Histogram struct{ f *family }

func (h Histogram) With(labelValues ...string) HistogramSeries {
	if h.f == nil {
		return HistogramSeries{}
	}
	return HistogramSeries{s: h.f.lookup(labelValues), bounds: h.f.buckets}
}

type HistogramSeries struct {
	s      *series
	bounds []float64
}

func (s HistogramSeries) Observe(v float64) { s.s.observe(v, s.bounds) }

func defaultBuckets() []float64 {
	return []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}
}

func normalizeBuckets(buckets []float64) ([]float64, error) {
	if len(buckets) == 0 {
		return defaultBuckets(), nil
	}
	out := make([]float64, 0, len(buckets))
	for _, b := range buckets {
		if math.IsNaN(b) || math.IsInf(b, 0) {
			return nil, fmt.Errorf("bucket bound %v is not finite", b)
		}
		out = append(out, b)
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

func validMetricName(name string) bool {
	if name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c == '_', c == ':':
		case c >= '0' && c <= '9' && i > 0:
		default:
			return false
		}
	}
	return true
}

func validLabelName(name string) bool {
	if name == "" || len(name) > 1 && name[:2] == "__" {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c == '_':
		case c >= '0' && c <= '9' && i > 0:
		default:
			return false
		}
	}
	return true
}
