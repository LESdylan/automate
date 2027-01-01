package workable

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

	"github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/domain/jobs"
	"github.com/LESdylan/automate/internal/domain/sources"
	"github.com/LESdylan/automate/internal/infrastructure/httpfetch"
	"github.com/LESdylan/automate/internal/infrastructure/providers/fetcherr"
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
		SourceID:  "workable:" + strings.ToLower(token),
		CompanyID: "co-example",
		Provider:  sources.Workable,
		Token:     token,
	}
}

func pageKey(base, token string) string {
	return base + "/api/v1/widget/accounts/" + token + "?details=true"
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

func TestNewBaseURL(t *testing.T) {
	for _, c := range []struct {
		name, base, want string
	}{
		{"empty means production", "", "https://apply.workable.com"},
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
	if _, _, _, _, err := a.Fetch(context.Background(), sourceFor("ExampleCo"), sources.CacheState{}); err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if method != http.MethodGet {
		t.Errorf("method = %q, want GET", method)
	}
	if path != "/api/v1/widget/accounts/ExampleCo" {
		t.Errorf("path = %q, want /api/v1/widget/accounts/ExampleCo", path)
	}
	if query != "details=true" {
		t.Errorf("query = %q, want details=true", query)
	}
	if hits.Load() != 1 {
		t.Errorf("requests = %d, want 1", hits.Load())
	}
}

func TestFetchBoardAndMapping(t *testing.T) {
	body := fixture(t, "board.json")
	srv := serve(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(body) })
	a := New(testClient(t, srv.URL, nil), srv.URL)
	postings, next, notModified, _, err := a.Fetch(context.Background(), sourceFor("example-co"), sources.CacheState{})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if notModified {
		t.Fatal("notModified = true on first fetch")
	}
	firstPublished := time.Date(2026, 5, 29, 0, 0, 0, 0, time.UTC)
	secondPublished := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	want := []jobs.Posting{
		{
			ExternalID:     "81B46579FE",
			Title:          new("Backend Engineer"),
			ListingURL:     new("https://apply.workable.com/j/81B46579FE"),
			ApplyURL:       new("https://apply.workable.com/j/81B46579FE/apply"),
			Description:    new("<p>Build backend services in Go.</p>"),
			Locations:      &[]string{"Paris, Ile-de-France, France"},
			Remote:         new(true),
			EmploymentType: new("Full-time"),
			Department:     new("Engineering"),
			CountryCode:    new("FR"),
			PublishedAt:    &firstPublished,
		},
		{
			ExternalID:     "92C57680AF",
			Title:          new("Product Manager"),
			ListingURL:     new("https://apply.workable.com/j/92C57680AF"),
			ApplyURL:       new("https://apply.workable.com/j/92C57680AF/apply"),
			Description:    new("<p>Lead the product roadmap.</p>"),
			Locations:      &[]string{"Berlin, Berlin, Germany", "London, England, United Kingdom"},
			Remote:         new(false),
			EmploymentType: new("Full-time"),
			Department:     new("Product"),
			PublishedAt:    &secondPublished,
		},
	}
	if !reflect.DeepEqual(postings, want) {
		t.Errorf("postings =\n%+v\nwant\n%+v", postings, want)
	}
	page := next.Pages[pageKey(srv.URL, "example-co")]
	if page.BodyHash == nil || *page.BodyHash != hashOf(body) {
		t.Errorf("page cache = %+v, want body hash", page)
	}
}

func TestFetchBodyHashNotModified(t *testing.T) {
	var mu sync.Mutex
	body := fixture(t, "board.json")
	srv := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		current := body
		mu.Unlock()
		_, _ = w.Write(current)
	})
	a := New(testClient(t, srv.URL, nil), srv.URL)

	postings, first, notModified, _, err := a.Fetch(context.Background(), sourceFor("example-co"), sources.CacheState{})
	if err != nil {
		t.Fatalf("first Fetch: %v", err)
	}
	if notModified || len(postings) != 2 {
		t.Fatalf("notModified = %v, postings = %d; want false and 2", notModified, len(postings))
	}

	again, second, notModified, _, err := a.Fetch(context.Background(), sourceFor("example-co"), first)
	if err != nil {
		t.Fatalf("second Fetch: %v", err)
	}
	if !notModified || again != nil {
		t.Errorf("notModified = %v, postings = %+v; want true and nil", notModified, again)
	}
	if !reflect.DeepEqual(second, first) {
		t.Errorf("cache = %+v, want unchanged %+v", second, first)
	}

	mu.Lock()
	body = fixture(t, "empty.json")
	mu.Unlock()
	third, _, notModified, _, err := a.Fetch(context.Background(), sourceFor("example-co"), second)
	if err != nil {
		t.Fatalf("third Fetch: %v", err)
	}
	if notModified || len(third) != 0 {
		t.Errorf("notModified = %v, postings = %d; want false and 0", notModified, len(third))
	}
}

func assertFailedFetch(t *testing.T, srv *httptest.Server, wantKind string) (application.FetchStats, error) {
	t.Helper()
	a := New(testClient(t, srv.URL, nil), srv.URL)
	prior := sources.CacheState{SnapshotHash: new("prior")}
	postings, next, notModified, stats, err := a.Fetch(context.Background(), sourceFor("example-co"), prior)
	if err == nil {
		t.Fatalf("Fetch succeeded, want %s error", wantKind)
	}
	if kind := string(classification(t, err).Kind); kind != wantKind {
		t.Errorf("kind = %q, want %q", kind, wantKind)
	}
	if postings != nil || notModified || !reflect.DeepEqual(next, prior) {
		t.Errorf("postings = %+v, notModified = %v, cache = %+v; want none, false, preserved", postings, notModified, next)
	}
	return stats, err
}

func TestFetchStatusClassification(t *testing.T) {
	for _, c := range []struct {
		name       string
		status     int
		body       string
		retryAfter string
		wantKind   string
		wantRetry  time.Duration
	}{
		{"unknown board non-json 404", http.StatusNotFound, "Not Found", "", "not_found", 0},
		{"forbidden", http.StatusForbidden, "", "", "forbidden", 0},
		{"unauthorized", http.StatusUnauthorized, "", "", "forbidden", 0},
		{"bad request", http.StatusBadRequest, "", "", "malformed", 0},
		{"rate limited", http.StatusTooManyRequests, "", "9", "rate_limited", 9 * time.Second},
		{"server error", http.StatusInternalServerError, "", "", "transient", 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv := serve(t, func(w http.ResponseWriter, _ *http.Request) {
				if c.retryAfter != "" {
					w.Header().Set("Retry-After", c.retryAfter)
				}
				w.WriteHeader(c.status)
				if c.body != "" {
					_, _ = io.WriteString(w, c.body)
				}
			})
			_, err := assertFailedFetch(t, srv, c.wantKind)
			if got := classification(t, err).RetryAfter; got != c.wantRetry {
				t.Errorf("retryAfter = %v, want %v", got, c.wantRetry)
			}
		})
	}
}

func TestFetchMalformedBody(t *testing.T) {
	for _, c := range []struct{ name, body string }{
		{"fixture", string(fixture(t, "malformed.json"))},
		{"truncated object", `{"jobs":[{"shortcode":"a"`},
		{"empty body", ``},
		{"top level array", `[{"shortcode":"a","title":"Role"}]`},
		{"jobs not an array", `{"jobs":"none"}`},
		{"jobs null", `{"jobs":null}`},
		{"missing jobs", `{}`},
		{"conflicting duplicates", `{"jobs":[{"shortcode":"a","title":"One"},{"shortcode":"a","title":"Two"}]}`},
		{"trailing data", `{"jobs":[]} {"jobs":[]}`},
		{"wrong field type", `{"jobs":[{"shortcode":"a","title":"Role","telecommuting":"yes"}]}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv := serve(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, c.body) })
			a := New(testClient(t, srv.URL, nil), srv.URL)
			prior := sources.CacheState{SnapshotHash: new("prior")}
			postings, next, notModified, stats, err := a.Fetch(context.Background(), sourceFor("example-co"), prior)
			if err == nil {
				t.Fatal("Fetch succeeded, want malformed error")
			}
			if kind := string(classification(t, err).Kind); kind != "malformed" {
				t.Errorf("kind = %q, want malformed", kind)
			}
			if stats.Requests != 1 || postings != nil || notModified || !reflect.DeepEqual(next, prior) {
				t.Errorf("stats = %+v, postings = %+v, notModified = %v, cache = %+v", stats, postings, notModified, next)
			}
		})
	}
}

func TestFetchOversizedBody(t *testing.T) {
	body := fixture(t, "board.json")
	srv := serve(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(body) })
	a := New(testClient(t, srv.URL, func(cfg *httpfetch.Config) { cfg.MaxBodyBytes = 32 }), srv.URL)
	prior := sources.CacheState{SnapshotHash: new("prior")}
	postings, next, notModified, _, err := a.Fetch(context.Background(), sourceFor("example-co"), prior)
	if err == nil {
		t.Fatal("Fetch accepted an oversized body")
	}
	if kind := string(classification(t, err).Kind); kind != "too_large" {
		t.Errorf("kind = %q, want too_large", kind)
	}
	if postings != nil || notModified || !reflect.DeepEqual(next, prior) {
		t.Errorf("postings = %+v, notModified = %v, cache = %+v", postings, notModified, next)
	}
}

func TestFetchMissingOptionalFieldsAndSkipsMalformedEntries(t *testing.T) {
	body := `{"jobs":[
		{"shortcode":"ABC123","title":"Minimal Role"},
		{"shortcode":"","title":"No Shortcode"},
		{"title":"Missing Shortcode"},
		{"shortcode":"DEF456","title":""},
		{"shortcode":"GHI789"}
	]}`
	srv := serve(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, body) })
	a := New(testClient(t, srv.URL, nil), srv.URL)
	postings, _, _, _, err := a.Fetch(context.Background(), sourceFor("example-co"), sources.CacheState{})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	want := []jobs.Posting{{ExternalID: "ABC123", Title: new("Minimal Role")}}
	if !reflect.DeepEqual(postings, want) {
		t.Errorf("postings = %+v, want %+v", postings, want)
	}
}

func TestFetchRejectsInvalidSource(t *testing.T) {
	for _, c := range []struct {
		name   string
		source sources.Source
	}{
		{"empty token", sources.Source{SourceID: "workable:", Provider: sources.Workable, CompanyID: "co"}},
		{"slash in token", sources.Source{SourceID: "workable:bad/token", Provider: sources.Workable, Token: "bad/token", CompanyID: "co"}},
		{"mismatched source ID", sources.Source{SourceID: "workable:other", Provider: sources.Workable, Token: "example-co", CompanyID: "co"}},
		{"other provider", sources.Source{SourceID: "ashby:example-co", Provider: sources.Ashby, Token: "example-co", CompanyID: "co"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			var hits atomic.Int64
			srv := serve(t, func(w http.ResponseWriter, _ *http.Request) {
				hits.Add(1)
				_, _ = w.Write(fixture(t, "empty.json"))
			})
			a := New(testClient(t, srv.URL, nil), srv.URL)
			_, _, _, _, err := a.Fetch(context.Background(), c.source, sources.CacheState{})
			if err == nil {
				t.Fatal("Fetch accepted an invalid source")
			}
			if kind := string(classification(t, err).Kind); kind != "forbidden" {
				t.Errorf("kind = %q, want forbidden", kind)
			}
			if hits.Load() != 0 {
				t.Errorf("requests = %d, want 0", hits.Load())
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
	_, _, _, _, err := a.Fetch(ctx, sourceFor("example-co"), sources.CacheState{})
	if err == nil {
		t.Fatal("Fetch accepted a canceled context")
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error %v does not wrap context.Canceled", err)
	}
	if kind := string(classification(t, err).Kind); kind != "canceled" {
		t.Errorf("kind = %q, want canceled", kind)
	}
	if hits.Load() != 0 {
		t.Errorf("hits = %d, want 0", hits.Load())
	}
}
