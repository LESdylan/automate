package httpfetch

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func epoch() time.Time {
	return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
}

type recorder struct {
	mu      sync.Mutex
	now     time.Time
	sleeps  []time.Duration
	jitters []time.Duration
}

func newRecorder() *recorder {
	return &recorder{now: epoch()}
}

func (r *recorder) clock() time.Time {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.now
}

func (r *recorder) sleep(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.now = r.now.Add(d)
	r.sleeps = append(r.sleeps, d)
	return nil
}

func (r *recorder) jitter(limit time.Duration) time.Duration {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.jitters = append(r.jitters, limit)
	return limit
}

func (r *recorder) advance(d time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.now = r.now.Add(d)
}

func (r *recorder) recordedSleeps() []time.Duration {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]time.Duration(nil), r.sleeps...)
}

func (r *recorder) recordedJitters() []time.Duration {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]time.Duration(nil), r.jitters...)
}

func newServer(t *testing.T, h http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv
}

func serverConfig(t *testing.T, rawURL string) Config {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatal(err)
	}
	return Config{
		AllowedHosts:         []string{u.Hostname()},
		AllowPrivateNetworks: true,
		RequestTimeout:       5 * time.Second,
		PerHostRate:          1000,
		PerHostBurst:         1000,
	}
}

func newTestClient(t *testing.T, cfg Config, r *recorder) *Client {
	t.Helper()
	c, err := New(cfg, r.clock, r.sleep, r.jitter)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return c
}

func errorOf(t *testing.T, err error) Error {
	t.Helper()
	var fe Error
	if !errors.As(err, &fe) {
		t.Fatalf("error is not an httpfetch.Error: %v", err)
	}
	return fe
}

func TestConfigWithDefaults(t *testing.T) {
	for _, c := range []struct {
		name string
		in   Config
		want Config
	}{
		{
			name: "empty",
			in:   Config{},
			want: Config{
				RequestTimeout: 10 * time.Second,
				MaxBodyBytes:   8 << 20,
				MaxRedirects:   3,
				MaxRetries:     2,
				PerHostRate:    2,
				PerHostBurst:   4,
				MaxConcurrency: 8,
			},
		},
		{
			name: "explicit",
			in: Config{
				AllowedHosts:         []string{"boards.example.test"},
				AllowPrivateNetworks: true,
				RequestTimeout:       time.Second,
				MaxBodyBytes:         32,
				MaxRedirects:         1,
				MaxRetries:           5,
				PerHostRate:          9,
				PerHostBurst:         2,
				MaxConcurrency:       3,
				UserAgent:            "jobradar",
			},
			want: Config{
				AllowedHosts:         []string{"boards.example.test"},
				AllowPrivateNetworks: true,
				RequestTimeout:       time.Second,
				MaxBodyBytes:         32,
				MaxRedirects:         1,
				MaxRetries:           5,
				PerHostRate:          9,
				PerHostBurst:         2,
				MaxConcurrency:       3,
				UserAgent:            "jobradar",
			},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := c.in.withDefaults(); !reflect.DeepEqual(got, c.want) {
				t.Errorf("withDefaults() = %+v, want %+v", got, c.want)
			}
		})
	}
}

func TestNewRejectsInvalidConfig(t *testing.T) {
	for _, c := range []struct {
		name string
		cfg  Config
	}{
		{"negative timeout", Config{RequestTimeout: -time.Second}},
		{"negative body cap", Config{MaxBodyBytes: -1}},
		{"negative redirects", Config{MaxRedirects: -1}},
		{"negative retries", Config{MaxRetries: -1}},
		{"negative rate", Config{PerHostRate: -1}},
		{"negative burst", Config{PerHostBurst: -1}},
		{"negative concurrency", Config{MaxConcurrency: -1}},
		{"empty allowed host", Config{AllowedHosts: []string{" "}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if _, err := New(c.cfg, nil, nil, nil); err == nil {
				t.Error("New accepted an invalid config")
			}
		})
	}
	if _, err := New(Config{}, nil, nil, nil); err != nil {
		t.Errorf("New with defaults: %v", err)
	}
}

func TestGetSuccess(t *testing.T) {
	srv := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("method = %q", r.Method)
		}
		if r.URL.Path != "/jobs" {
			t.Errorf("path = %q", r.URL.Path)
		}
		w.Header().Set("ETag", `"v1"`)
		w.Header().Set("Last-Modified", "Wed, 31 Dec 2025 23:59:59 GMT")
		_, _ = io.WriteString(w, `{"jobs":[]}`)
	})
	r := newRecorder()
	c := newTestClient(t, serverConfig(t, srv.URL), r)

	got, err := c.Get(context.Background(), Request{URL: srv.URL + "/jobs"})
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	want := Response{
		Status:       http.StatusOK,
		Body:         []byte(`{"jobs":[]}`),
		ETag:         `"v1"`,
		LastModified: "Wed, 31 Dec 2025 23:59:59 GMT",
		Bytes:        11,
		Attempts:     1,
		Sent:         requestLineBytes(t, srv.URL+"/jobs", nil),
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Get() = %+v, want %+v", got, want)
	}
	if len(r.recordedSleeps()) != 0 {
		t.Errorf("unexpected sleeps %v", r.recordedSleeps())
	}
}

func TestGetUserAgent(t *testing.T) {
	var seen atomic.Value
	srv := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		seen.Store(r.Header.Get("User-Agent"))
	})
	cfg := serverConfig(t, srv.URL)
	cfg.UserAgent = "jobradar42/1.0"
	c := newTestClient(t, cfg, newRecorder())
	if _, err := c.Get(context.Background(), Request{URL: srv.URL + "/"}); err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got := seen.Load(); got != "jobradar42/1.0" {
		t.Errorf("User-Agent = %v", got)
	}
}

type conditionalGetCase struct {
	name             string
	etag, lastMod    string
	responseETag     string
	wantNotModified  bool
	wantETag         string
	wantLastModified string
	wantBody         string
}

func TestConditionalGet(t *testing.T) {
	for _, c := range []conditionalGetCase{
		{
			name:             "304 keeps previous validators",
			etag:             `"v1"`,
			lastMod:          "Wed, 31 Dec 2025 23:59:59 GMT",
			wantNotModified:  true,
			wantETag:         `"v1"`,
			wantLastModified: "Wed, 31 Dec 2025 23:59:59 GMT",
		},
		{
			name:             "304 with a refreshed etag",
			etag:             `"v1"`,
			responseETag:     `"v2"`,
			wantNotModified:  true,
			wantETag:         `"v2"`,
			wantLastModified: "",
		},
		{
			name:     "200 without validators",
			wantBody: "fresh",
			wantETag: "",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			runConditionalGetCase(t, c)
		})
	}
}

func runConditionalGetCase(t *testing.T, c conditionalGetCase) {
	t.Helper()
	var gotETag, gotLastMod atomic.Value
	gotETag.Store("")
	gotLastMod.Store("")
	srv := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		gotETag.Store(r.Header.Get("If-None-Match"))
		gotLastMod.Store(r.Header.Get("If-Modified-Since"))
		if c.responseETag != "" {
			w.Header().Set("ETag", c.responseETag)
		}
		if r.Header.Get("If-None-Match") != "" || r.Header.Get("If-Modified-Since") != "" {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		_, _ = io.WriteString(w, "fresh")
	})
	cl := newTestClient(t, serverConfig(t, srv.URL), newRecorder())
	got, err := cl.Get(context.Background(), Request{URL: srv.URL + "/", ETag: c.etag, LastModified: c.lastMod})
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.NotModified != c.wantNotModified || string(got.Body) != c.wantBody {
		t.Errorf("NotModified = %v, body = %q", got.NotModified, got.Body)
	}
	if got.ETag != c.wantETag || got.LastModified != c.wantLastModified {
		t.Errorf("validators = %q %q, want %q %q", got.ETag, got.LastModified, c.wantETag, c.wantLastModified)
	}
	if gotETag.Load() != c.etag || gotLastMod.Load() != c.lastMod {
		t.Errorf("sent validators %v %v, want %q %q", gotETag.Load(), gotLastMod.Load(), c.etag, c.lastMod)
	}
	if got.NotModified && got.Bytes != 0 {
		t.Errorf("Bytes = %d on 304", got.Bytes)
	}
}

func TestBodyCap(t *testing.T) {
	for _, c := range []struct {
		name    string
		size    int
		wantErr bool
	}{
		{"at the cap", 16, false},
		{"one byte over", 17, true},
		{"far over", 4096, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv := newServer(t, func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.WriteString(w, strings.Repeat("x", c.size))
			})
			cfg := serverConfig(t, srv.URL)
			cfg.MaxBodyBytes = 16
			cl := newTestClient(t, cfg, newRecorder())
			got, err := cl.Get(context.Background(), Request{URL: srv.URL + "/"})
			if c.wantErr {
				if errorOf(t, err).Kind != TooLarge {
					t.Errorf("kind = %v, want too_large", errorOf(t, err).Kind)
				}
				return
			}
			if err != nil {
				t.Fatalf("Get: %v", err)
			}
			if got.Bytes != int64(c.size) || len(got.Body) != c.size {
				t.Errorf("Bytes = %d, len = %d", got.Bytes, len(got.Body))
			}
		})
	}
}

type countingReader struct {
	remaining int
	returned  int
}

func (r *countingReader) Read(p []byte) (int, error) {
	if r.remaining == 0 {
		return 0, io.EOF
	}
	n := min(len(p), r.remaining)
	for i := range n {
		p[i] = 'x'
	}
	r.remaining -= n
	r.returned += n
	return n, nil
}

func TestReadCappedNeverExceedsCapPlusOne(t *testing.T) {
	for _, c := range []struct {
		name  string
		limit int64
		size  int
		want  int
	}{
		{"under", 8, 3, 3},
		{"exact", 8, 8, 8},
		{"over", 8, 9, 9},
		{"far over", 8, 1 << 20, 9},
		{"zero limit", 0, 100, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			src := &countingReader{remaining: c.size}
			body, err := readCapped(src, c.limit)
			if err != nil {
				t.Fatalf("readCapped: %v", err)
			}
			if len(body) != c.want || src.returned > c.want {
				t.Errorf("len = %d, read = %d, want %d", len(body), src.returned, c.want)
			}
		})
	}
}

type retryCase struct {
	name        string
	statuses    []int
	maxRetries  int
	wantKind    Kind
	wantAttempt int
	wantSleeps  []time.Duration
}

func TestRetries(t *testing.T) {
	for _, c := range []retryCase{
		{
			name:        "one transient then success",
			statuses:    []int{500, 200},
			wantAttempt: 2,
			wantSleeps:  []time.Duration{500 * time.Millisecond},
		},
		{
			name:        "two transients then success",
			statuses:    []int{502, 503, 200},
			wantAttempt: 3,
			wantSleeps:  []time.Duration{500 * time.Millisecond, time.Second},
		},
		{
			name:        "retries exhausted",
			statuses:    []int{500, 500, 500},
			wantKind:    Transient,
			wantAttempt: 3,
			wantSleeps:  []time.Duration{500 * time.Millisecond, time.Second},
		},
		{
			name:        "retry budget one",
			statuses:    []int{500, 500},
			maxRetries:  1,
			wantKind:    Transient,
			wantAttempt: 2,
			wantSleeps:  []time.Duration{500 * time.Millisecond},
		},
		{
			name:        "not found is not retried",
			statuses:    []int{404},
			wantKind:    NotFound,
			wantAttempt: 1,
		},
		{
			name:        "forbidden is not retried",
			statuses:    []int{403},
			wantKind:    Forbidden,
			wantAttempt: 1,
		},
		{
			name:        "bad request is not retried",
			statuses:    []int{400},
			wantKind:    Malformed,
			wantAttempt: 1,
		},
		{
			name:        "too many requests is not retried",
			statuses:    []int{429},
			wantKind:    RateLimited,
			wantAttempt: 1,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			runRetryCase(t, c)
		})
	}
}

func runRetryCase(t *testing.T, c retryCase) {
	t.Helper()
	var hits atomic.Int64
	srv := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		n := int(hits.Add(1)) - 1
		status := c.statuses[min(n, len(c.statuses)-1)]
		w.WriteHeader(status)
		if status == http.StatusOK {
			_, _ = io.WriteString(w, "ok")
		}
	})
	cfg := serverConfig(t, srv.URL)
	if c.maxRetries != 0 {
		cfg.MaxRetries = c.maxRetries
	}
	r := newRecorder()
	cl := newTestClient(t, cfg, r)
	got, err := cl.Get(context.Background(), Request{URL: srv.URL + "/"})
	if int(hits.Load()) != c.wantAttempt {
		t.Errorf("server hits = %d, want %d", hits.Load(), c.wantAttempt)
	}
	assertRetryOutcome(t, got, err, c)
	if sleeps := r.recordedSleeps(); !slices.Equal(sleeps, c.wantSleeps) {
		t.Errorf("sleeps = %v, want %v", sleeps, c.wantSleeps)
	}
	if jitters := r.recordedJitters(); len(jitters) != len(c.wantSleeps) {
		t.Errorf("jitters = %v, want %d calls", jitters, len(c.wantSleeps))
	}
}

func assertRetryOutcome(t *testing.T, got Response, err error, c retryCase) {
	t.Helper()
	if c.wantKind == "" {
		if err != nil {
			t.Fatalf("Get: %v", err)
		}
		if got.Attempts != c.wantAttempt || string(got.Body) != "ok" {
			t.Errorf("Attempts = %d, body = %q", got.Attempts, got.Body)
		}
		return
	}
	fe := errorOf(t, err)
	if fe.Kind != c.wantKind {
		t.Errorf("kind = %v, want %v", fe.Kind, c.wantKind)
	}
	if fe.Status != c.statuses[len(c.statuses)-1] {
		t.Errorf("status = %d", fe.Status)
	}
}

func TestRetryNetworkFailure(t *testing.T) {
	var hits atomic.Int64
	srv := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Errorf("hijack: %v", err)
				return
			}
			_ = conn.Close()
			return
		}
		_, _ = io.WriteString(w, "ok")
	})
	r := newRecorder()
	cl := newTestClient(t, serverConfig(t, srv.URL), r)
	got, err := cl.Get(context.Background(), Request{URL: srv.URL + "/"})
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Attempts != 2 || string(got.Body) != "ok" {
		t.Errorf("Attempts = %d, body = %q", got.Attempts, got.Body)
	}
	if sleeps := r.recordedSleeps(); len(sleeps) != 1 || sleeps[0] != 500*time.Millisecond {
		t.Errorf("sleeps = %v", sleeps)
	}
}

func TestRetryRequestTimeout(t *testing.T) {
	var hits atomic.Int64
	srv := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			time.Sleep(30 * time.Millisecond)
			return
		}
		_, _ = io.WriteString(w, "ok")
	})
	cfg := serverConfig(t, srv.URL)
	cfg.RequestTimeout = 10 * time.Millisecond
	r := newRecorder()
	cl := newTestClient(t, cfg, r)
	got, err := cl.Get(context.Background(), Request{URL: srv.URL + "/"})
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Attempts != 2 {
		t.Errorf("Attempts = %d", got.Attempts)
	}
}

func TestConnectionReuse(t *testing.T) {
	var mu sync.Mutex
	ports := map[string]int{}
	srv := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		ports[r.RemoteAddr]++
		mu.Unlock()
		_, _ = io.WriteString(w, "ok")
	})
	cl := newTestClient(t, serverConfig(t, srv.URL), newRecorder())
	for range 4 {
		if _, err := cl.Get(context.Background(), Request{URL: srv.URL + "/"}); err != nil {
			t.Fatalf("Get: %v", err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(ports) != 1 {
		t.Errorf("distinct client addresses = %d, want 1", len(ports))
	}
}

func TestErrorResponsesKeepConnectionsUsable(t *testing.T) {
	var mu sync.Mutex
	ports := map[string]int{}
	var hits atomic.Int64
	srv := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		ports[r.RemoteAddr]++
		mu.Unlock()
		if hits.Add(1)%2 == 1 {
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, "gone")
			return
		}
		_, _ = io.WriteString(w, "ok")
	})
	cl := newTestClient(t, serverConfig(t, srv.URL), newRecorder())
	for range 4 {
		_, _ = cl.Get(context.Background(), Request{URL: srv.URL + "/"})
	}
	mu.Lock()
	defer mu.Unlock()
	if len(ports) != 1 {
		t.Errorf("distinct client addresses = %d, want 1", len(ports))
	}
}

func TestNoAssetRequests(t *testing.T) {
	var mu sync.Mutex
	var paths []string
	srv := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		if r.URL.Path != "/page" {
			t.Errorf("unexpected asset request %q", r.URL.Path)
			w.WriteHeader(http.StatusOK)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, `<html><head><link rel="stylesheet" href="/style.css">`+
			`<script src="/script.js"></script></head>`+
			`<body><img src="/image.png"><video src="/movie.mp4"></body></html>`)
	})
	cl := newTestClient(t, serverConfig(t, srv.URL), newRecorder())
	if _, err := cl.Get(context.Background(), Request{URL: srv.URL + "/page"}); err != nil {
		t.Fatalf("Get: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if !reflect.DeepEqual(paths, []string{"/page"}) {
		t.Errorf("paths = %v, want [/page]", paths)
	}
}

func TestCanceledBeforeCall(t *testing.T) {
	var hits atomic.Int64
	srv := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
	})
	cl := newTestClient(t, serverConfig(t, srv.URL), newRecorder())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := cl.Get(ctx, Request{URL: srv.URL + "/"})
	if errorOf(t, err).Kind != Canceled {
		t.Errorf("kind = %v, want canceled", errorOf(t, err).Kind)
	}
	if hits.Load() != 0 {
		t.Errorf("server hits = %d, want 0", hits.Load())
	}
}

func TestCanceledDuringBackoff(t *testing.T) {
	var hits atomic.Int64
	srv := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sleep := func(ctx context.Context, d time.Duration) error {
		cancel()
		return ctx.Err()
	}
	cfg := serverConfig(t, srv.URL)
	cl, err := New(cfg, epoch, sleep, func(limit time.Duration) time.Duration { return limit })
	if err != nil {
		t.Fatal(err)
	}
	_, err = cl.Get(ctx, Request{URL: srv.URL + "/"})
	if errorOf(t, err).Kind != Canceled {
		t.Errorf("kind = %v, want canceled", errorOf(t, err).Kind)
	}
	if hits.Load() != 1 {
		t.Errorf("server hits = %d, want 1", hits.Load())
	}
}

func TestCanceledDuringBodyRead(t *testing.T) {
	var once sync.Once
	started := make(chan struct{})
	srv := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "4096")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "partial")
		w.(http.Flusher).Flush()
		once.Do(func() { close(started) })
		<-r.Context().Done()
	})
	cl := newTestClient(t, serverConfig(t, srv.URL), newRecorder())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := cl.Get(ctx, Request{URL: srv.URL + "/"})
		done <- err
	}()
	<-started
	cancel()
	if kind := errorOf(t, <-done).Kind; kind != Canceled {
		t.Errorf("kind = %v, want canceled", kind)
	}
}

func TestCanceledWhileWaitingForConcurrencySlot(t *testing.T) {
	var once sync.Once
	entered := make(chan struct{})
	release := make(chan struct{})
	srv := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() { close(entered) })
		<-release
	})
	cfg := serverConfig(t, srv.URL)
	cfg.MaxConcurrency = 1
	cl := newTestClient(t, cfg, newRecorder())

	first := make(chan error, 1)
	go func() {
		_, err := cl.Get(context.Background(), Request{URL: srv.URL + "/"})
		first <- err
	}()
	<-entered

	ctx, cancel := context.WithCancel(context.Background())
	second := make(chan error, 1)
	go func() {
		_, err := cl.Get(ctx, Request{URL: srv.URL + "/"})
		second <- err
	}()
	cancel()
	if kind := errorOf(t, <-second).Kind; kind != Canceled {
		t.Errorf("kind = %v, want canceled", kind)
	}
	close(release)
	if err := <-first; err != nil {
		t.Errorf("first Get: %v", err)
	}
}
