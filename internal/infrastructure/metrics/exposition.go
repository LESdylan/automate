package metrics

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

const contentType = "text/plain; version=0.0.4; charset=utf-8"

var _ io.WriterTo = (*Registry)(nil)

func (r *Registry) WriteTo(w io.Writer) (int64, error) {
	r.runCollect()
	var buf bytes.Buffer
	r.encode(&buf)
	n, err := w.Write(buf.Bytes())
	if err != nil {
		return int64(n), fmt.Errorf("metrics: write exposition: %w", err)
	}
	return int64(n), nil
}

func (r *Registry) runCollect() {
	r.collectMu.Lock()
	defer r.collectMu.Unlock()
	r.mu.RLock()
	fn := r.collect
	timeout := r.collectTimeout
	r.mu.RUnlock()
	if fn == nil {
		return
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
	}
}

func (r *Registry) encode(buf *bytes.Buffer) {
	r.mu.RLock()
	families := make([]*family, 0, len(r.families))
	for _, f := range r.families {
		families = append(families, f)
	}
	r.mu.RUnlock()
	slices.SortFunc(families, func(a, b *family) int { return strings.Compare(a.name, b.name) })
	for _, f := range families {
		f.encode(buf)
	}
}

func (f *family) encode(buf *bytes.Buffer) {
	f.mu.RLock()
	list := make([]*series, 0, f.count+1)
	appendSeries(&f.root, &list)
	if f.overflow != nil {
		list = append(list, f.overflow)
	}
	f.mu.RUnlock()
	slices.SortFunc(list, func(a, b *series) int { return slices.Compare(a.values, b.values) })

	buf.WriteString("# HELP ")
	buf.WriteString(f.name)
	buf.WriteByte(' ')
	writeEscaped(buf, f.help, false)
	buf.WriteByte('\n')
	buf.WriteString("# TYPE ")
	buf.WriteString(f.name)
	buf.WriteByte(' ')
	buf.WriteString(f.kind.String())
	buf.WriteByte('\n')
	for _, s := range list {
		f.encodeSeries(buf, s)
	}
}

func appendSeries(n *node, list *[]*series) {
	if n.series != nil {
		*list = append(*list, n.series)
	}
	for _, child := range n.children {
		appendSeries(child, list)
	}
}

func (f *family) encodeSeries(buf *bytes.Buffer, s *series) {
	if f.kind != histogramKind {
		buf.WriteString(f.name)
		writeLabels(buf, f.labels, s.values, "", "")
		buf.WriteByte(' ')
		writeFloat(buf, math.Float64frombits(s.bits.Load()))
		buf.WriteByte('\n')
		return
	}
	count := s.count.Load()
	var cumulative uint64
	for i, bound := range f.buckets {
		cumulative += s.buckets[i].Load()
		f.writeBucket(buf, s, formatFloat(bound), cumulative)
	}
	f.writeBucket(buf, s, "+Inf", count)
	buf.WriteString(f.name)
	buf.WriteString("_sum")
	writeLabels(buf, f.labels, s.values, "", "")
	buf.WriteByte(' ')
	writeFloat(buf, math.Float64frombits(s.sum.Load()))
	buf.WriteByte('\n')
	buf.WriteString(f.name)
	buf.WriteString("_count")
	writeLabels(buf, f.labels, s.values, "", "")
	buf.WriteByte(' ')
	writeFloat(buf, float64(count))
	buf.WriteByte('\n')
}

func (f *family) writeBucket(buf *bytes.Buffer, s *series, bound string, value uint64) {
	buf.WriteString(f.name)
	buf.WriteString("_bucket")
	writeLabels(buf, f.labels, s.values, bucketLabel, bound)
	buf.WriteByte(' ')
	writeFloat(buf, float64(value))
	buf.WriteByte('\n')
}

func writeLabels(buf *bytes.Buffer, names, values []string, extraName, extraValue string) {
	if len(names) == 0 && extraName == "" {
		return
	}
	buf.WriteByte('{')
	for i, name := range names {
		if i > 0 {
			buf.WriteByte(',')
		}
		buf.WriteString(name)
		buf.WriteString(`="`)
		writeEscaped(buf, values[i], true)
		buf.WriteByte('"')
	}
	if extraName != "" {
		if len(names) > 0 {
			buf.WriteByte(',')
		}
		buf.WriteString(extraName)
		buf.WriteString(`="`)
		writeEscaped(buf, extraValue, true)
		buf.WriteByte('"')
	}
	buf.WriteByte('}')
}

func writeEscaped(buf *bytes.Buffer, s string, quotes bool) {
	start := 0
	for i := 0; i < len(s); i++ {
		var replacement string
		switch s[i] {
		case '\\':
			replacement = `\\`
		case '\n':
			replacement = `\n`
		case '"':
			if !quotes {
				continue
			}
			replacement = `\"`
		default:
			continue
		}
		buf.WriteString(s[start:i])
		buf.WriteString(replacement)
		start = i + 1
	}
	buf.WriteString(s[start:])
}

func writeFloat(buf *bytes.Buffer, v float64) {
	buf.WriteString(formatFloat(v))
}

func formatFloat(v float64) string {
	return strconv.FormatFloat(v, 'g', -1, 64)
}

type scrape struct {
	body []byte
	err  error
}

func (r *Registry) Handler() http.Handler {
	return http.HandlerFunc(r.serve)
}

func (r *Registry) serve(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	ctx, cancel := context.WithTimeout(req.Context(), r.scrapeTimeout)
	defer cancel()
	done := make(chan scrape, 1)
	go func() {
		var buf bytes.Buffer
		_, err := r.WriteTo(&buf)
		done <- scrape{body: buf.Bytes(), err: err}
	}()
	select {
	case s := <-done:
		if s.err != nil {
			http.Error(w, "metrics collection failed", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Content-Length", strconv.Itoa(len(s.body)))
		_, _ = w.Write(s.body)
	case <-ctx.Done():
		http.Error(w, "metrics scrape timed out", http.StatusServiceUnavailable)
	}
}
