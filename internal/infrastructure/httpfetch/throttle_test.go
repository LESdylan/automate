package httpfetch

import (
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestTokenBucketPacing(t *testing.T) {
	for _, c := range []struct {
		name       string
		rate       float64
		burst      int
		calls      int
		wantSleeps []time.Duration
	}{
		{"no initial burst", 2, 1, 3, []time.Duration{500 * time.Millisecond, 500 * time.Millisecond}},
		{"burst absorbs the first calls", 2, 4, 4, nil},
		{"burst then pace", 2, 4, 6, []time.Duration{500 * time.Millisecond, 500 * time.Millisecond}},
		{"one per second", 1, 1, 3, []time.Duration{time.Second, time.Second}},
		{"ten per second", 10, 1, 2, []time.Duration{100 * time.Millisecond}},
	} {
		t.Run(c.name, func(t *testing.T) {
			var hits atomic.Int64
			srv := newServer(t, func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				_, _ = io.WriteString(w, "ok")
			})
			cfg := serverConfig(t, srv.URL)
			cfg.PerHostRate = c.rate
			cfg.PerHostBurst = c.burst
			r := newRecorder()
			cl := newTestClient(t, cfg, r)
			for range c.calls {
				if _, err := cl.Get(context.Background(), Request{URL: srv.URL + "/"}); err != nil {
					t.Fatalf("Get: %v", err)
				}
			}
			if int(hits.Load()) != c.calls {
				t.Errorf("server hits = %d, want %d", hits.Load(), c.calls)
			}
			if got := r.recordedSleeps(); !slices.Equal(got, c.wantSleeps) {
				t.Errorf("sleeps = %v, want %v", got, c.wantSleeps)
			}
		})
	}
}

func TestTokenBucketRefillsWithTheClock(t *testing.T) {
	srv := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "ok")
	})
	cfg := serverConfig(t, srv.URL)
	cfg.PerHostRate = 2
	cfg.PerHostBurst = 2
	r := newRecorder()
	cl := newTestClient(t, cfg, r)
	for range 2 {
		if _, err := cl.Get(context.Background(), Request{URL: srv.URL + "/"}); err != nil {
			t.Fatalf("Get: %v", err)
		}
	}
	r.advance(time.Second)
	for range 2 {
		if _, err := cl.Get(context.Background(), Request{URL: srv.URL + "/"}); err != nil {
			t.Fatalf("Get: %v", err)
		}
	}
	if got := r.recordedSleeps(); len(got) != 0 {
		t.Errorf("sleeps = %v, want none", got)
	}
}

func TestTokenBucketIsPerHost(t *testing.T) {
	handler := func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "ok") }
	first := newServer(t, handler)
	second := newServer(t, handler)
	cfg := serverConfig(t, first.URL)
	cfg.AllowedHosts = []string{"127.0.0.1", "localhost"}
	cfg.PerHostRate = 1
	cfg.PerHostBurst = 1
	r := newRecorder()
	cl := newTestClient(t, cfg, r)
	secondURL := "http://localhost:" + portOf(t, second.URL) + "/"
	for _, rawURL := range []string{first.URL + "/", secondURL} {
		if _, err := cl.Get(context.Background(), Request{URL: rawURL}); err != nil {
			t.Fatalf("Get %s: %v", rawURL, err)
		}
	}
	if got := r.recordedSleeps(); len(got) != 0 {
		t.Fatalf("sleeps after one call per host = %v, want none", got)
	}
	if _, err := cl.Get(context.Background(), Request{URL: first.URL + "/"}); err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got := r.recordedSleeps(); !slices.Equal(got, []time.Duration{time.Second}) {
		t.Errorf("sleeps = %v, want [1s]", got)
	}
}

type concurrencyLimitCase struct {
	name  string
	hosts int
	limit int
	calls int
}

func TestConcurrencyLimit(t *testing.T) {
	for _, c := range []concurrencyLimitCase{
		{"single host", 1, 3, 24},
		{"two hosts share the global limit", 2, 3, 24},
		{"limit of one", 1, 1, 6},
	} {
		t.Run(c.name, func(t *testing.T) {
			runConcurrencyLimitCase(t, c)
		})
	}
}

func runConcurrencyLimitCase(t *testing.T, c concurrencyLimitCase) {
	t.Helper()
	var inFlight, peak atomic.Int64
	handler := func(w http.ResponseWriter, r *http.Request) {
		recordPeak(&inFlight, &peak)
		time.Sleep(5 * time.Millisecond)
		inFlight.Add(-1)
		_, _ = io.WriteString(w, "ok")
	}
	var urls []string
	first := newServer(t, handler)
	urls = append(urls, first.URL+"/")
	if c.hosts == 2 {
		second := newServer(t, handler)
		urls = append(urls, "http://localhost:"+portOf(t, second.URL)+"/")
	}
	cfg := serverConfig(t, first.URL)
	cfg.AllowedHosts = []string{"127.0.0.1", "localhost"}
	cfg.MaxConcurrency = c.limit
	cfg.PerHostRate = 100000
	cfg.PerHostBurst = 100000
	cl := newTestClient(t, cfg, newRecorder())

	var wg sync.WaitGroup
	errs := make(chan error, c.calls)
	for i := range c.calls {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := cl.Get(context.Background(), Request{URL: urls[i%len(urls)]}); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("Get: %v", err)
	}
	if got := peak.Load(); got > int64(c.limit) {
		t.Errorf("peak in-flight = %d, limit %d", got, c.limit)
	}
	if peak.Load() == 0 {
		t.Error("no request reached the server")
	}
}

func recordPeak(inFlight, peak *atomic.Int64) {
	cur := inFlight.Add(1)
	for {
		old := peak.Load()
		if cur <= old || peak.CompareAndSwap(old, cur) {
			return
		}
	}
}

type retryAfterCooldownCase struct {
	name      string
	status    int
	header    string
	wantDelay time.Duration
	wantHits  int
}

func TestRetryAfterCooldown(t *testing.T) {
	for _, c := range []retryAfterCooldownCase{
		{"429 seconds", 429, "2", 2 * time.Second, 1},
		{"503 seconds", 503, "5", 5 * time.Second, 1},
		{"429 http date", 429, epoch().Add(3 * time.Second).Format(http.TimeFormat), 3 * time.Second, 1},
		{"503 http date", 503, epoch().Add(4 * time.Second).Format(http.TimeFormat), 4 * time.Second, 1},
		{"429 past date", 429, epoch().Add(-time.Second).Format(http.TimeFormat), 0, 1},
		{"429 zero seconds", 429, "0", 0, 1},
		{"429 garbage", 429, "soon", 0, 1},
		{"429 negative seconds", 429, "-3", 0, 1},
		{"429 without the header", 429, "", 0, 1},
		{"503 without the header", 503, "", 0, 3},
		{"503 garbage", 503, "later", 0, 3},
	} {
		t.Run(c.name, func(t *testing.T) {
			runRetryAfterCooldownCase(t, c)
		})
	}
}

func runRetryAfterCooldownCase(t *testing.T, c retryAfterCooldownCase) {
	t.Helper()
	var hits atomic.Int64
	var failing atomic.Bool
	failing.Store(true)
	srv := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if !failing.Load() {
			_, _ = io.WriteString(w, "ok")
			return
		}
		if c.header != "" {
			w.Header().Set("Retry-After", c.header)
		}
		w.WriteHeader(c.status)
	})
	cfg := serverConfig(t, srv.URL)
	cfg.MaxRetries = 2
	r := newRecorder()
	cl := newTestClient(t, cfg, r)
	host := "127.0.0.1"

	_, err := cl.Get(context.Background(), Request{URL: srv.URL + "/"})
	if err == nil {
		t.Fatal("expected an error")
	}
	if int(hits.Load()) != c.wantHits {
		t.Errorf("server hits = %d, want %d", hits.Load(), c.wantHits)
	}
	wantCooldown := time.Time{}
	if c.wantDelay > 0 {
		wantCooldown = epoch().Add(c.wantDelay)
	}
	if got := cl.HostCooldown(host); !got.Equal(wantCooldown) {
		t.Errorf("HostCooldown = %v, want %v", got, wantCooldown)
	}

	if c.wantDelay > 0 {
		assertCooldownBlocks(t, cl, r, &hits, srv.URL+"/", c.wantDelay)
	}

	failing.Store(false)
	got, err := cl.Get(context.Background(), Request{URL: srv.URL + "/"})
	if err != nil {
		t.Fatalf("Get after cooldown: %v", err)
	}
	if string(got.Body) != "ok" {
		t.Errorf("body = %q", got.Body)
	}
	if got := cl.HostCooldown(host); got.After(r.clock()) {
		t.Errorf("cooldown %v is still in the future at %v", got, r.clock())
	}
}

func assertCooldownBlocks(t *testing.T, cl *Client, r *recorder, hits *atomic.Int64, rawURL string, wantDelay time.Duration) {
	t.Helper()
	before := hits.Load()
	_, err := cl.Get(context.Background(), Request{URL: rawURL})
	fe := errorOf(t, err)
	if fe.Kind != RateLimited {
		t.Errorf("kind during cooldown = %v, want rate_limited", fe.Kind)
	}
	if fe.RetryAfter != wantDelay {
		t.Errorf("RetryAfter = %v, want %v", fe.RetryAfter, wantDelay)
	}
	if hits.Load() != before {
		t.Errorf("cooldown made a network call: hits %d -> %d", before, hits.Load())
	}
	if got := r.recordedSleeps(); len(got) != 0 {
		t.Errorf("cooldown slept %v", got)
	}
	r.advance(wantDelay)
}

func TestRetryAfterIsIgnoredOnOtherStatuses(t *testing.T) {
	srv := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "30")
		w.WriteHeader(http.StatusInternalServerError)
	})
	cl := newTestClient(t, serverConfig(t, srv.URL), newRecorder())
	_, err := cl.Get(context.Background(), Request{URL: srv.URL + "/"})
	if errorOf(t, err).Kind != Transient {
		t.Errorf("kind = %v, want transient", errorOf(t, err).Kind)
	}
	if got := cl.HostCooldown("127.0.0.1"); !got.IsZero() {
		t.Errorf("HostCooldown = %v, want zero", got)
	}
}

func TestCooldownIsPerHost(t *testing.T) {
	var cooledHits, otherHits atomic.Int64
	cooled := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		cooledHits.Add(1)
		w.Header().Set("Retry-After", "10")
		w.WriteHeader(http.StatusTooManyRequests)
	})
	other := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		otherHits.Add(1)
		_, _ = io.WriteString(w, "ok")
	})
	cfg := serverConfig(t, cooled.URL)
	cfg.AllowedHosts = []string{"127.0.0.1", "localhost"}
	cl := newTestClient(t, cfg, newRecorder())

	_, err := cl.Get(context.Background(), Request{URL: cooled.URL + "/"})
	if errorOf(t, err).Kind != RateLimited {
		t.Fatalf("kind = %v, want rate_limited", errorOf(t, err).Kind)
	}
	otherURL := "http://localhost:" + portOf(t, other.URL) + "/"
	if _, err := cl.Get(context.Background(), Request{URL: otherURL}); err != nil {
		t.Fatalf("other host: %v", err)
	}
	if otherHits.Load() != 1 {
		t.Errorf("other host hits = %d, want 1", otherHits.Load())
	}
	if got := cl.HostCooldown("localhost"); !got.IsZero() {
		t.Errorf("other host cooldown = %v, want zero", got)
	}
	if got := cl.HostCooldown("127.0.0.1"); !got.Equal(epoch().Add(10 * time.Second)) {
		t.Errorf("cooled host cooldown = %v", got)
	}
}

func TestHostCooldownUnknownHost(t *testing.T) {
	cl := newTestClient(t, Config{}, newRecorder())
	if got := cl.HostCooldown("boards.example.test"); !got.IsZero() {
		t.Errorf("HostCooldown = %v, want zero", got)
	}
}

func TestAcquireAndWaitForSlot(t *testing.T) {
	cl := newTestClient(t, Config{MaxConcurrency: 1}, newRecorder())
	if err := cl.acquire(context.Background()); err != nil {
		t.Fatalf("acquire: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- cl.acquire(ctx) }()
	time.Sleep(5 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("acquire = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("acquire ignored cancellation while the slot was held")
	}
	cl.release()
	if err := cl.acquire(context.Background()); err != nil {
		t.Errorf("acquire after release: %v", err)
	}
	cl.release()
}

func TestParseRetryAfter(t *testing.T) {
	now := epoch()
	for _, c := range []struct {
		value string
		want  time.Duration
		ok    bool
	}{
		{"2", 2 * time.Second, true},
		{"0", 0, true},
		{" 7 ", 7 * time.Second, true},
		{"-1", 0, false},
		{"", 0, false},
		{"abc", 0, false},
		{now.Add(5 * time.Second).Format(http.TimeFormat), 5 * time.Second, true},
		{now.Add(-5 * time.Second).Format(http.TimeFormat), 0, true},
		{"99999999999999999999", 0, false},
	} {
		t.Run(c.value, func(t *testing.T) {
			got, ok := parseRetryAfter(c.value, now)
			if ok != c.ok || got != c.want {
				t.Errorf("parseRetryAfter(%q) = %v %v, want %v %v", c.value, got, ok, c.want, c.ok)
			}
		})
	}
}
