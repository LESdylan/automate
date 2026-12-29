package ashby

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/univers42/jobRadar42/internal/application"
	"github.com/univers42/jobRadar42/internal/domain/sources"
	"github.com/univers42/jobRadar42/internal/infrastructure/httpfetch"
	"github.com/univers42/jobRadar42/internal/infrastructure/providers/fetcherr"
)

//go:embed testdata
var fixtures embed.FS

var _ application.Provider = (*Adapter)(nil)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	body, err := fixtures.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatalf("fixture %s: %v", name, err)
	}
	return body
}

func serve(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return srv
}

func testClient(t *testing.T, rawURL string, tune func(*httpfetch.Config)) *httpfetch.Client {
	t.Helper()
	target, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("parse server URL: %v", err)
	}
	cfg := httpfetch.Config{
		AllowedHosts:         []string{target.Hostname()},
		AllowPrivateNetworks: true,
		RequestTimeout:       5 * time.Second,
		PerHostRate:          1000,
		PerHostBurst:         1000,
	}
	if tune != nil {
		tune(&cfg)
	}
	cl, err := httpfetch.New(cfg, nil,
		func(ctx context.Context, _ time.Duration) error { return ctx.Err() },
		func(time.Duration) time.Duration { return 0 })
	if err != nil {
		t.Fatalf("httpfetch.New: %v", err)
	}
	return cl
}

func sourceFor(token string) sources.Source {
	return sources.Source{
		SourceID:  "ashby:" + strings.ToLower(token),
		CompanyID: "co-lumenforge",
		Provider:  sources.Ashby,
		Token:     token,
	}
}

func pageKey(base, token string) string {
	return base + "/posting-api/job-board/" + token + "?includeCompensation=true"
}

func hashOf(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

func classification(t *testing.T, err error) *fetcherr.Error {
	t.Helper()
	var failure *fetcherr.Error
	if !errors.As(err, &failure) {
		t.Fatalf("error carries no classification: %v", err)
	}
	return failure
}

func transportError(t *testing.T, err error) httpfetch.Error {
	t.Helper()
	var failure httpfetch.Error
	if !errors.As(err, &failure) {
		t.Fatalf("error chain lost the httpfetch error: %v", err)
	}
	return failure
}

func TestNewBaseURL(t *testing.T) {
	for _, c := range []struct {
		name, base, want string
	}{
		{"empty means production", "", "https://api.ashbyhq.com"},
		{"configured base", "https://boards.example.test", "https://boards.example.test"},
		{"trailing slash", "https://boards.example.test/", "https://boards.example.test"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := New(nil, c.base).baseURL; got != c.want {
				t.Errorf("baseURL = %q, want %q", got, c.want)
			}
		})
	}
}

func TestFetchRequestShape(t *testing.T) {
	var hits atomic.Int64
	var mu sync.Mutex
	var method, path, query string
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		mu.Lock()
		method, path, query = r.Method, r.URL.Path, r.URL.RawQuery
		mu.Unlock()
		_, _ = w.Write(fixture(t, "empty.json"))
	})
	a := New(testClient(t, srv.URL, nil), srv.URL)
	if _, _, _, _, err := a.Fetch(context.Background(), sourceFor("LumenForge"), sources.CacheState{}); err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if method != http.MethodGet {
		t.Errorf("method = %q, want GET", method)
	}
	if path != "/posting-api/job-board/LumenForge" {
		t.Errorf("path = %q, want the documented board path with the token spelling preserved", path)
	}
	if query != "includeCompensation=true" {
		t.Errorf("query = %q, want includeCompensation=true", query)
	}
	if hits.Load() != 1 {
		t.Errorf("requests = %d, want exactly one", hits.Load())
	}
}

func TestFetchEmptyBoard(t *testing.T) {
	body := fixture(t, "empty.json")
	srv := serve(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(body) })
	a := New(testClient(t, srv.URL, nil), srv.URL)
	postings, next, notModified, stats, err := a.Fetch(context.Background(), sourceFor("lumenforge"), sources.CacheState{})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(postings) != 0 {
		t.Errorf("postings = %+v, want an empty snapshot", postings)
	}
	if notModified {
		t.Error("notModified = true, want a complete empty snapshot reported as changed")
	}
	want := application.FetchStats{
		Requests: 1,
		BytesIn:  int64(len(body)),
		BytesOut: sentBytes(t, pageKey(srv.URL, "lumenforge"), nil),
	}
	if stats != want {
		t.Errorf("stats = %+v, want %+v", stats, want)
	}
	page := next.Pages[pageKey(srv.URL, "lumenforge")]
	if page.BodyHash == nil || *page.BodyHash != hashOf(body) {
		t.Errorf("page cache = %+v, want the body hash", page)
	}
}

func TestFetchMalformedBody(t *testing.T) {
	for _, c := range []struct{ name, body string }{
		{"fixture", string(fixture(t, "malformed.json"))},
		{"truncated object", `{"jobs":[{"id":"a"`},
		{"empty body", ``},
		{"top level array", `[{"id":"a"}]`},
		{"jobs not an array", `{"jobs":"none"}`},
		{"jobs null", `{"jobs":null}`},
		{"missing jobs", `{}`},
		{"no identity", `{"jobs":[{}]}`},
		{"blank id", `{"jobs":[{"id":"   "}]}`},
		{"job url without path", `{"jobs":[{"jobUrl":"https://jobs.lumenforge.example"}]}`},
		{"job url with empty segment", `{"jobs":[{"jobUrl":"https://jobs.lumenforge.example/"}]}`},
		{"job url with invalid escape", `{"jobs":[{"jobUrl":"https://jobs.lumenforge.example/%zz"}]}`},
		{"conflicting duplicates", `{"jobs":[{"id":"a","title":"One"},{"id":"a","title":"Two"}]}`},
		{"trailing data", `{"jobs":[]} {"jobs":[]}`},
		{"wrong field type", `{"jobs":[{"id":"a","isListed":"yes"}]}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv := serve(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, c.body) })
			a := New(testClient(t, srv.URL, nil), srv.URL)
			prior := sources.CacheState{
				Pages:        map[string]sources.PageCache{pageKey(srv.URL, "lumenforge"): {ETag: new(`"v1"`)}},
				SnapshotHash: new("prior"),
			}
			postings, next, notModified, stats, err := a.Fetch(context.Background(), sourceFor("lumenforge"), prior)
			if err == nil {
				t.Fatal("Fetch accepted a malformed board")
			}
			if kind := string(classification(t, err).Kind); kind != "malformed" {
				t.Errorf("kind = %q, want malformed", kind)
			}
			if postings != nil {
				t.Errorf("postings = %+v, want none", postings)
			}
			if notModified {
				t.Error("notModified = true on a failure")
			}
			if !reflect.DeepEqual(next, prior) {
				t.Errorf("cache = %+v, want the preserved baseline %+v", next, prior)
			}
			if stats.Requests != 1 {
				t.Errorf("stats = %+v, want the request counted", stats)
			}
		})
	}
}

func TestFetchStatusClassification(t *testing.T) {
	for _, c := range []struct {
		name       string
		status     int
		retryAfter string
		wantKind   string
		wantRetry  time.Duration
	}{
		{"missing board", http.StatusNotFound, "", "not_found", 0},
		{"forbidden", http.StatusForbidden, "", "forbidden", 0},
		{"unauthorized", http.StatusUnauthorized, "", "forbidden", 0},
		{"bad request", http.StatusBadRequest, "", "malformed", 0},
		{"rate limited", http.StatusTooManyRequests, "9", "rate_limited", 9 * time.Second},
		{"server error", http.StatusInternalServerError, "", "transient", 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv := serve(t, func(w http.ResponseWriter, _ *http.Request) {
				if c.retryAfter != "" {
					w.Header().Set("Retry-After", c.retryAfter)
				}
				w.WriteHeader(c.status)
			})
			a := New(testClient(t, srv.URL, nil), srv.URL)
			prior := sources.CacheState{
				Pages:        map[string]sources.PageCache{pageKey(srv.URL, "lumenforge"): {ETag: new(`"v1"`)}},
				SnapshotHash: new("prior"),
			}
			postings, next, notModified, _, err := a.Fetch(context.Background(), sourceFor("lumenforge"), prior)
			if err == nil {
				t.Fatalf("Fetch accepted status %d", c.status)
			}
			failure := classification(t, err)
			if string(failure.Kind) != c.wantKind {
				t.Errorf("kind = %q, want %q", string(failure.Kind), c.wantKind)
			}
			if !strings.Contains(err.Error(), c.wantKind) {
				t.Errorf("error %q does not name the classification", err)
			}
			if got := fetcherr.RetryAfter(err); got != c.wantRetry {
				t.Errorf("cooldown = %v, want %v", got, c.wantRetry)
			}
			if got := transportError(t, err).RetryAfter; got != c.wantRetry {
				t.Errorf("Retry-After = %v, want %v", got, c.wantRetry)
			}
			if postings != nil || notModified || !reflect.DeepEqual(next, prior) {
				t.Errorf("postings = %+v, notModified = %v, cache = %+v; want none, false, preserved baseline", postings, notModified, next)
			}
		})
	}
}

func TestFetchOversizedBody(t *testing.T) {
	body := fixture(t, "board.json")
	srv := serve(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(body) })
	a := New(testClient(t, srv.URL, func(cfg *httpfetch.Config) { cfg.MaxBodyBytes = 32 }), srv.URL)
	prior := sources.CacheState{SnapshotHash: new("prior")}
	postings, next, notModified, _, err := a.Fetch(context.Background(), sourceFor("lumenforge"), prior)
	if err == nil {
		t.Fatal("Fetch accepted an oversized body")
	}
	if kind := string(classification(t, err).Kind); kind != "too_large" {
		t.Errorf("kind = %q, want too_large", kind)
	}
	if postings != nil || notModified || !reflect.DeepEqual(next, prior) {
		t.Errorf("postings = %+v, notModified = %v, cache = %+v; want none, false, preserved baseline", postings, notModified, next)
	}
}

func TestFetchNotModified(t *testing.T) {
	var mu sync.Mutex
	var sentETag, sentLastModified string
	var hits atomic.Int64
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		mu.Lock()
		sentETag, sentLastModified = r.Header.Get("If-None-Match"), r.Header.Get("If-Modified-Since")
		mu.Unlock()
		w.Header().Set("ETag", `"lumen-v2"`)
		w.WriteHeader(http.StatusNotModified)
	})
	a := New(testClient(t, srv.URL, nil), srv.URL)
	prior := sources.CacheState{
		Pages: map[string]sources.PageCache{pageKey(srv.URL, "lumenforge"): {
			ETag:         new(`"lumen-v1"`),
			LastModified: new("Wed, 31 Dec 2025 23:59:59 GMT"),
		}},
		SnapshotHash: new("prior"),
	}
	postings, next, notModified, stats, err := a.Fetch(context.Background(), sourceFor("lumenforge"), prior)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if !notModified {
		t.Error("notModified = false, want true on 304")
	}
	if postings != nil {
		t.Errorf("postings = %+v, want none on 304", postings)
	}
	if !reflect.DeepEqual(next, prior) {
		t.Errorf("cache = %+v, want the unchanged state %+v", next, prior)
	}
	want := application.FetchStats{
		Requests: 1,
		BytesOut: sentBytes(t, pageKey(srv.URL, "lumenforge"), map[string]string{
			"If-None-Match":     `"lumen-v1"`,
			"If-Modified-Since": "Wed, 31 Dec 2025 23:59:59 GMT",
		}),
	}
	if stats != want {
		t.Errorf("stats = %+v, want %+v", stats, want)
	}
	mu.Lock()
	defer mu.Unlock()
	if sentETag != `"lumen-v1"` || sentLastModified != "Wed, 31 Dec 2025 23:59:59 GMT" {
		t.Errorf("sent validators %q %q, want the supplied ones", sentETag, sentLastModified)
	}
	if hits.Load() != 1 {
		t.Errorf("requests = %d, want one", hits.Load())
	}
}

func TestFetchBodyHashFallback(t *testing.T) {
	var mu sync.Mutex
	body := fixture(t, "board.json")
	var conditional []string
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		conditional = append(conditional, r.Header.Get("If-None-Match")+r.Header.Get("If-Modified-Since"))
		current := body
		mu.Unlock()
		_, _ = w.Write(current)
	})
	a := New(testClient(t, srv.URL, nil), srv.URL)
	key := pageKey(srv.URL, "lumenforge")

	postings, first, notModified, _, err := a.Fetch(context.Background(), sourceFor("lumenforge"), sources.CacheState{})
	if err != nil {
		t.Fatalf("first Fetch: %v", err)
	}
	if notModified || len(postings) != 2 {
		t.Fatalf("notModified = %v, postings = %d; want false and 2", notModified, len(postings))
	}
	page := first.Pages[key]
	if page.ETag != nil || page.LastModified != nil {
		t.Errorf("page = %+v, want no validators stored", page)
	}
	if page.BodyHash == nil || *page.BodyHash != hashOf(body) {
		t.Fatalf("page = %+v, want the body hash", page)
	}

	again, second, notModified, _, err := a.Fetch(context.Background(), sourceFor("lumenforge"), first)
	if err != nil {
		t.Fatalf("second Fetch: %v", err)
	}
	if !notModified || again != nil {
		t.Errorf("notModified = %v, postings = %+v; want true and none", notModified, again)
	}
	if !reflect.DeepEqual(second, first) {
		t.Errorf("cache = %+v, want the unchanged state %+v", second, first)
	}

	changed := fixture(t, "empty.json")
	mu.Lock()
	body = changed
	mu.Unlock()
	third, next, notModified, _, err := a.Fetch(context.Background(), sourceFor("lumenforge"), second)
	if err != nil {
		t.Fatalf("third Fetch: %v", err)
	}
	if notModified || len(third) != 0 {
		t.Errorf("notModified = %v, postings = %d; want false and an empty snapshot", notModified, len(third))
	}
	if page := next.Pages[key]; page.BodyHash == nil || *page.BodyHash != hashOf(changed) {
		t.Errorf("page = %+v, want the new body hash", page)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, sent := range conditional {
		if sent != "" {
			t.Errorf("conditional headers %q sent without server validators", sent)
		}
	}
}

func TestFetchRejectsInvalidSource(t *testing.T) {
	for _, c := range []struct {
		name   string
		source sources.Source
	}{
		{"empty token", sources.Source{SourceID: "ashby:", Provider: sources.Ashby, CompanyID: "co"}},
		{"space in token", sources.Source{SourceID: "ashby:bad token", Provider: sources.Ashby, Token: "bad token", CompanyID: "co"}},
		{"slash in token", sources.Source{SourceID: "ashby:bad/token", Provider: sources.Ashby, Token: "bad/token", CompanyID: "co"}},
		{"query in token", sources.Source{SourceID: "ashby:a?b", Provider: sources.Ashby, Token: "a?b", CompanyID: "co"}},
		{"non ascii token", sources.Source{SourceID: "ashby:éclair", Provider: sources.Ashby, Token: "éclair", CompanyID: "co"}},
		{"long token", sources.Source{SourceID: "ashby:" + strings.Repeat("a", 65), Provider: sources.Ashby, Token: strings.Repeat("a", 65), CompanyID: "co"}},
		{"mismatched source ID", sources.Source{SourceID: "ashby:other", Provider: sources.Ashby, Token: "lumenforge", CompanyID: "co"}},
		{"uppercase source ID", sources.Source{SourceID: "ashby:LumenForge", Provider: sources.Ashby, Token: "LumenForge", CompanyID: "co"}},
		{"other provider", sources.Source{SourceID: "greenhouse:lumenforge", Provider: sources.Greenhouse, Token: "lumenforge", CompanyID: "co"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			var hits atomic.Int64
			srv := serve(t, func(w http.ResponseWriter, _ *http.Request) {
				hits.Add(1)
				_, _ = w.Write(fixture(t, "empty.json"))
			})
			a := New(testClient(t, srv.URL, nil), srv.URL)
			prior := sources.CacheState{SnapshotHash: new("prior")}
			postings, next, notModified, stats, err := a.Fetch(context.Background(), c.source, prior)
			if err == nil {
				t.Fatal("Fetch accepted an invalid source")
			}
			if kind := string(classification(t, err).Kind); kind != "forbidden" {
				t.Errorf("kind = %q, want forbidden", kind)
			}
			if hits.Load() != 0 {
				t.Errorf("requests = %d, want the board blocked before any request", hits.Load())
			}
			if postings != nil || notModified || !reflect.DeepEqual(next, prior) || stats != (application.FetchStats{}) {
				t.Errorf("postings = %+v, notModified = %v, cache = %+v, stats = %+v; want none, false, preserved, zero", postings, notModified, next, stats)
			}
		})
	}
}

func TestFetchCanceled(t *testing.T) {
	var hits atomic.Int64
	srv := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write(fixture(t, "empty.json"))
	})
	a := New(testClient(t, srv.URL, nil), srv.URL)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	prior := sources.CacheState{SnapshotHash: new("prior")}
	postings, next, notModified, _, err := a.Fetch(ctx, sourceFor("lumenforge"), prior)
	if err == nil {
		t.Fatal("Fetch accepted a canceled context")
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error %v does not wrap context.Canceled", err)
	}
	if kind := string(classification(t, err).Kind); kind != "canceled" {
		t.Errorf("kind = %q, want canceled", kind)
	}
	if hits.Load() != 0 || postings != nil || notModified || !reflect.DeepEqual(next, prior) {
		t.Errorf("hits = %d, postings = %+v, notModified = %v, cache = %+v; want 0, none, false, preserved", hits.Load(), postings, notModified, next)
	}
}

func TestFetchDoesNotMutateSuppliedCache(t *testing.T) {
	body := fixture(t, "board.json")
	srv := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("ETag", `"lumen-v1"`)
		_, _ = w.Write(body)
	})
	a := New(testClient(t, srv.URL, nil), srv.URL)
	prior := sources.CacheState{
		Pages:        map[string]sources.PageCache{"https://other.example.test/page": {ETag: new(`"old"`)}},
		SnapshotHash: new("prior"),
	}
	_, next, _, _, err := a.Fetch(context.Background(), sourceFor("lumenforge"), prior)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(prior.Pages) != 1 || prior.Pages["https://other.example.test/page"].ETag == nil {
		t.Errorf("supplied cache mutated: %+v", prior)
	}
	if len(next.Pages) != 2 {
		t.Errorf("next cache = %+v, want the prior page kept and the new page added", next)
	}
}

func TestFetchBlockedDestination(t *testing.T) {
	var hits atomic.Int64
	srv := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write(fixture(t, "empty.json"))
	})
	a := New(testClient(t, "https://approved.example.test", nil), srv.URL)
	postings, next, notModified, _, err := a.Fetch(context.Background(), sourceFor("lumenforge"), sources.CacheState{})
	if err == nil {
		t.Fatal("Fetch accepted a host outside the approved configuration")
	}
	if kind := string(classification(t, err).Kind); kind != "forbidden" {
		t.Errorf("kind = %q, want forbidden", kind)
	}
	if hits.Load() != 0 || postings != nil || notModified || len(next.Pages) != 0 {
		t.Errorf("hits = %d, postings = %+v, notModified = %v, cache = %+v; want 0, none, false, empty", hits.Load(), postings, notModified, next)
	}
}

func TestClassifyKeepsUnknownCause(t *testing.T) {
	cause := errors.New("connection reset by peer")
	err := fetcherr.Classify("ashby", cause)
	if kind := string(classification(t, err).Kind); kind != "transient" {
		t.Errorf("kind = %q, want transient", kind)
	}
	if !errors.Is(err, cause) {
		t.Errorf("error %v lost the cause", err)
	}
	if got := fetcherr.RetryAfter(err); got != 0 {
		t.Errorf("cooldown = %v, want none without Retry-After", got)
	}
}
