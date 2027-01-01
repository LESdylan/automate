package lever

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/domain/jobs"
	"github.com/LESdylan/automate/internal/domain/sources"
	"github.com/LESdylan/automate/internal/infrastructure/httpfetch"
	"github.com/LESdylan/automate/internal/infrastructure/mock"
	"github.com/LESdylan/automate/internal/infrastructure/providers/fetcherr"
)

//go:embed testdata
var testdata embed.FS

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	body, err := testdata.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func serve(t *testing.T, handler http.Handler) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return srv
}

func clientFor(t *testing.T, rawURL string, tune func(*httpfetch.Config)) *httpfetch.Client {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatal(err)
	}
	cfg := httpfetch.Config{
		AllowedHosts:         []string{u.Hostname()},
		AllowPrivateNetworks: true,
		RequestTimeout:       5 * time.Second,
		PerHostRate:          1000,
		PerHostBurst:         1000,
	}
	if tune != nil {
		tune(&cfg)
	}
	client, err := httpfetch.New(cfg, nil,
		func(ctx context.Context, _ time.Duration) error { return ctx.Err() },
		func(time.Duration) time.Duration { return 0 })
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func sourceFor(token string) sources.Source {
	return sources.Source{
		SourceID:  "lever:" + strings.ToLower(token),
		CompanyID: "company-1",
		Provider:  sources.Lever,
		Token:     token,
	}
}

func pageURL(base, token string, skip int) string {
	return fmt.Sprintf("%s/v0/postings/%s?mode=json&skip=%d&limit=100", base, token, skip)
}

func kindOf(t *testing.T, err error) httpfetch.Kind {
	t.Helper()
	kind := fetcherr.KindOf(err)
	if kind == "" {
		t.Fatalf("error is not classified: %v", err)
	}
	return kind
}

func sentinelCache() sources.CacheState {
	return sources.CacheState{
		Pages: map[string]sources.PageCache{
			pageURL("https://api.lever.co", "aurora", 0): {ETag: new(`"old"`)},
		},
		SnapshotHash: new("old-snapshot"),
	}
}

func genPage(t *testing.T, start, count int) []byte {
	t.Helper()
	return genPageWith(t, start, count, "onsite")
}

func genPageWith(t *testing.T, start, count int, workplace string) []byte {
	t.Helper()
	items := make([]map[string]any, 0, count)
	for i := range count {
		id := fmt.Sprintf("job-%04d", start+i)
		items = append(items, map[string]any{
			"id":            id,
			"hostedUrl":     "https://jobs.lever.example/acme/" + id,
			"applyUrl":      "https://jobs.lever.example/acme/" + id + "/apply",
			"workplaceType": workplace,
		})
	}
	body, err := json.Marshal(items)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func skipOf(t *testing.T, r *http.Request) int {
	t.Helper()
	skip, err := strconv.Atoi(r.URL.Query().Get("skip"))
	if err != nil {
		t.Errorf("bad skip in %q: %v", r.URL.RawQuery, err)
	}
	return skip
}

func TestFetchMapsDocumentedFields(t *testing.T) {
	body := fixture(t, "board.json")
	srv := serve(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("ETag", `"board-v1"`)
		w.Header().Set("Last-Modified", "Wed, 31 Dec 2025 23:59:59 GMT")
		_, _ = w.Write(body)
	}))
	adapter := New(clientFor(t, srv.URL, nil), srv.URL)

	postings, next, notModified, stats, err := adapter.Fetch(context.Background(), sourceFor("aurora"), sources.CacheState{})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if notModified {
		t.Error("notModified = true on a first fetch")
	}
	want := []jobs.Posting{
		{
			ExternalID:     "f47ac10b-58cc-4372-a567-0e02b2c3d479",
			Title:          new("Senior Widget Engineer"),
			ListingURL:     new("https://jobs.lever.example/aurora-widgets/f47ac10b-58cc-4372-a567-0e02b2c3d479"),
			ApplyURL:       new("https://jobs.lever.example/aurora-widgets/f47ac10b-58cc-4372-a567-0e02b2c3d479/apply"),
			Description:    new("Build widgets at Aurora Widgets.\n\nWhat you will do\n\n<ul><li>Ship widget services.</li></ul>\n\nAurora Widgets welcomes every applicant."),
			Locations:      &[]string{"Remote", "Paris, France"},
			WorkplaceType:  new("remote"),
			EmploymentType: new("Regular Full Time (Salary)"),
			Department:     new("Engineering"),
			CountryCode:    new("FR"),
			Compensation:   json.RawMessage(`{"SalaryMin":"60000","SalaryMax":"80000","Currency":"EUR","SalaryPeriod":"yearly"}`),
		},
		{
			ExternalID:    "9c858901-8a57-4791-81fe-4c455b099bc9",
			ListingURL:    new("https://jobs.lever.example/aurora-widgets/9c858901-8a57-4791-81fe-4c455b099bc9"),
			ApplyURL:      new("https://jobs.lever.example/aurora-widgets/9c858901-8a57-4791-81fe-4c455b099bc9/apply"),
			WorkplaceType: new("hybrid"),
		},
	}
	if !reflect.DeepEqual(postings, want) {
		t.Errorf("postings = %+v, want %+v", postings, want)
	}
	raw := pageURL(srv.URL, "aurora", 0)
	cached, ok := next.Pages[raw]
	if !ok || len(next.Pages) != 1 {
		t.Fatalf("cache pages = %+v, want one entry keyed by %q", next.Pages, raw)
	}
	if cached.ETag == nil || *cached.ETag != `"board-v1"` {
		t.Errorf("ETag = %v, want \"board-v1\"", cached.ETag)
	}
	if cached.LastModified == nil || *cached.LastModified != "Wed, 31 Dec 2025 23:59:59 GMT" {
		t.Errorf("LastModified = %v", cached.LastModified)
	}
	if cached.BodyHash != nil {
		t.Errorf("BodyHash = %v, want nil when validators are present", cached.BodyHash)
	}
	if next.SnapshotHash == nil || *next.SnapshotHash == "" {
		t.Error("SnapshotHash is missing")
	}
	wantStats := app.FetchStats{
		Requests: 1,
		BytesIn:  int64(len(body)),
		BytesOut: sentBytes(t, pageURL(srv.URL, "aurora", 0), nil),
	}
	if stats != wantStats {
		t.Errorf("stats = %+v, want %+v", stats, wantStats)
	}
}

func TestFetchEmptyBoard(t *testing.T) {
	body := fixture(t, "board_empty.json")
	srv := serve(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(body)
	}))
	adapter := New(clientFor(t, srv.URL, nil), srv.URL)

	postings, next, notModified, stats, err := adapter.Fetch(context.Background(), sourceFor("aurora"), sources.CacheState{})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if notModified {
		t.Error("notModified = true on a first fetch")
	}
	if postings == nil || len(postings) != 0 {
		t.Errorf("postings = %+v, want an empty non-nil slice", postings)
	}
	if next.SnapshotHash == nil {
		t.Error("SnapshotHash is missing for a complete empty board")
	}
	if stats.Requests != 1 || stats.BytesIn != int64(len(body)) {
		t.Errorf("stats = %+v", stats)
	}
}

func TestFetchMissingOptionalFields(t *testing.T) {
	body := fixture(t, "board_missing_optional.json")
	srv := serve(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(body)
	}))
	adapter := New(clientFor(t, srv.URL, nil), srv.URL)

	postings, _, _, _, err := adapter.Fetch(context.Background(), sourceFor("beacon"), sources.CacheState{})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	want := []jobs.Posting{
		{ExternalID: "missing-optional-1"},
		{
			ExternalID: "missing-optional-2",
			ListingURL: new("https://jobs.lever.example/beacon-logistics/missing-optional-2"),
		},
	}
	if !reflect.DeepEqual(postings, want) {
		t.Errorf("postings = %+v, want %+v", postings, want)
	}
}

func TestFetchMalformedBody(t *testing.T) {
	for _, c := range []struct {
		name string
		body string
	}{
		{"truncated fixture", string(fixture(t, "board_malformed.json"))},
		{"object instead of array", `{"jobs":[]}`},
		{"null", `null`},
		{"scalar", `"board"`},
		{"missing id", `[{"hostedUrl":"https://jobs.lever.example/x"}]`},
		{"blank id", `[{"id":"   "}]`},
		{"numeric id", `[{"id":42}]`},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv := serve(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(c.body))
			}))
			adapter := New(clientFor(t, srv.URL, nil), srv.URL)
			cache := sentinelCache()

			postings, next, notModified, _, err := adapter.Fetch(context.Background(), sourceFor("aurora"), cache)
			if kindOf(t, err) != httpfetch.Malformed {
				t.Errorf("kind = %v, want malformed (err = %v)", kindOf(t, err), err)
			}
			if postings != nil {
				t.Errorf("postings = %+v, want nil", postings)
			}
			if notModified {
				t.Error("notModified = true on a malformed body")
			}
			if !reflect.DeepEqual(next, cache) {
				t.Errorf("cache = %+v, want the old cache %+v", next, cache)
			}
		})
	}
}

func TestFetchNotFound(t *testing.T) {
	srv := serve(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	adapter := New(clientFor(t, srv.URL, nil), srv.URL)
	cache := sentinelCache()

	postings, next, notModified, stats, err := adapter.Fetch(context.Background(), sourceFor("aurora"), cache)
	if kindOf(t, err) != httpfetch.NotFound {
		t.Errorf("kind = %v, want not_found (err = %v)", kindOf(t, err), err)
	}
	if postings != nil || notModified || !reflect.DeepEqual(next, cache) {
		t.Errorf("postings = %+v, notModified = %v, cache = %+v", postings, notModified, next)
	}
	if stats.Requests != 1 {
		t.Errorf("stats = %+v, want one request", stats)
	}
}

func TestFetchRateLimitedKeepsRetryAfter(t *testing.T) {
	srv := serve(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "9")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	adapter := New(clientFor(t, srv.URL, nil), srv.URL)
	cache := sentinelCache()

	postings, next, notModified, _, err := adapter.Fetch(context.Background(), sourceFor("aurora"), cache)
	var failure httpfetch.Error
	if !errors.As(err, &failure) {
		t.Fatalf("error is not classified: %v", err)
	}
	if failure.Kind != httpfetch.RateLimited {
		t.Errorf("kind = %v, want rate_limited", failure.Kind)
	}
	if failure.RetryAfter != 9*time.Second {
		t.Errorf("RetryAfter = %v, want 9s", failure.RetryAfter)
	}
	if postings != nil || notModified || !reflect.DeepEqual(next, cache) {
		t.Errorf("postings = %+v, notModified = %v, cache = %+v", postings, notModified, next)
	}
}

func TestFetchForbidden(t *testing.T) {
	srv := serve(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	adapter := New(clientFor(t, srv.URL, nil), srv.URL)

	_, _, _, _, err := adapter.Fetch(context.Background(), sourceFor("aurora"), sources.CacheState{})
	if kindOf(t, err) != httpfetch.Forbidden {
		t.Errorf("kind = %v, want forbidden (err = %v)", kindOf(t, err), err)
	}
}

func conditionalBoardHandler(t *testing.T, body []byte, etag, lastModified string, conditional *atomic.Int64) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, r *http.Request) {
		if etag != "" {
			w.Header().Set("ETag", etag)
		}
		if lastModified != "" {
			w.Header().Set("Last-Modified", lastModified)
		}
		inm, ims := r.Header.Get("If-None-Match"), r.Header.Get("If-Modified-Since")
		if inm == "" && ims == "" {
			_, _ = w.Write(body)
			return
		}
		if inm != etag || ims != lastModified {
			t.Errorf("conditional headers = %q %q, want %q %q", inm, ims, etag, lastModified)
		}
		conditional.Add(1)
		w.WriteHeader(http.StatusNotModified)
	}
}

func assertNotModifiedBoard(t *testing.T, etag, lastModified string) {
	t.Helper()
	body := fixture(t, "board.json")
	var conditional atomic.Int64
	srv := serve(t, conditionalBoardHandler(t, body, etag, lastModified, &conditional))
	adapter := New(clientFor(t, srv.URL, nil), srv.URL)
	source := sourceFor("aurora")

	_, cache, _, _, err := adapter.Fetch(context.Background(), source, sources.CacheState{})
	if err != nil {
		t.Fatalf("first Fetch: %v", err)
	}
	postings, next, notModified, stats, err := adapter.Fetch(context.Background(), source, cache)
	if err != nil {
		t.Fatalf("second Fetch: %v", err)
	}
	if !notModified {
		t.Error("notModified = false, want true")
	}
	if postings != nil {
		t.Errorf("postings = %+v, want nil on 304", postings)
	}
	if !reflect.DeepEqual(next, cache) {
		t.Errorf("cache = %+v, want the unchanged cache %+v", next, cache)
	}
	if conditional.Load() != 1 || stats.Requests != 1 || stats.BytesIn != 0 {
		t.Errorf("conditional hits = %d, stats = %+v", conditional.Load(), stats)
	}
}

func TestFetchNotModified(t *testing.T) {
	for _, c := range []struct {
		name         string
		etag         string
		lastModified string
	}{
		{"etag", `"v1"`, ""},
		{"last-modified", "", "Wed, 31 Dec 2025 23:59:59 GMT"},
		{"both", `"v1"`, "Wed, 31 Dec 2025 23:59:59 GMT"},
	} {
		t.Run(c.name, func(t *testing.T) {
			assertNotModifiedBoard(t, c.etag, c.lastModified)
		})
	}
}

func TestFetchNotModifiedPaginated(t *testing.T) {
	page0, page1 := genPage(t, 0, 100), genPage(t, 100, 3)
	srv := serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		skip := skipOf(t, r)
		body, tag := page0, `"p0"`
		if skip == 100 {
			body, tag = page1, `"p1"`
		}
		w.Header().Set("ETag", tag)
		if r.Header.Get("If-None-Match") == tag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		_, _ = w.Write(body)
	}))
	adapter := New(clientFor(t, srv.URL, nil), srv.URL)
	source := sourceFor("acme")

	postings, cache, _, _, err := adapter.Fetch(context.Background(), source, sources.CacheState{})
	if err != nil || len(postings) != 103 || len(cache.Pages) != 2 {
		t.Fatalf("first Fetch: postings = %d, pages = %d, err = %v", len(postings), len(cache.Pages), err)
	}
	postings, next, notModified, stats, err := adapter.Fetch(context.Background(), source, cache)
	if err != nil {
		t.Fatalf("second Fetch: %v", err)
	}
	if !notModified || postings != nil {
		t.Errorf("notModified = %v, postings = %+v", notModified, postings)
	}
	if !reflect.DeepEqual(next, cache) {
		t.Errorf("cache = %+v, want the unchanged cache %+v", next, cache)
	}
	if stats.Requests != 2 || stats.BytesIn != 0 {
		t.Errorf("stats = %+v, want two conditional requests and no body bytes", stats)
	}
}

func assertBodyHashEntry(t *testing.T, cache sources.CacheState, page string) sources.PageCache {
	t.Helper()
	cached := cache.Pages[page]
	if cached.ETag != nil || cached.LastModified != nil || cached.BodyHash == nil || *cached.BodyHash == "" {
		t.Fatalf("cache entry = %+v, want only a body hash", cached)
	}
	return cached
}

func assertBodyHashUpdated(t *testing.T, next sources.CacheState, page, oldHash string) {
	t.Helper()
	changed := next.Pages[page]
	if changed.BodyHash == nil || *changed.BodyHash == oldHash {
		t.Errorf("body hash = %v, want a new hash", changed.BodyHash)
	}
}

func TestFetchBodyHashFallback(t *testing.T) {
	var current atomic.Value
	current.Store(fixture(t, "board.json"))
	var validators atomic.Int64
	srv := serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-None-Match") != "" || r.Header.Get("If-Modified-Since") != "" {
			validators.Add(1)
		}
		_, _ = w.Write(current.Load().([]byte))
	}))
	adapter := New(clientFor(t, srv.URL, nil), srv.URL)
	source := sourceFor("aurora")

	postings, cache, notModified, _, err := adapter.Fetch(context.Background(), source, sources.CacheState{})
	if err != nil || notModified || len(postings) != 2 {
		t.Fatalf("first Fetch: postings = %d, notModified = %v, err = %v", len(postings), notModified, err)
	}
	cached := assertBodyHashEntry(t, cache, pageURL(srv.URL, "aurora", 0))

	postings, next, notModified, stats, err := adapter.Fetch(context.Background(), source, cache)
	if err != nil {
		t.Fatalf("second Fetch: %v", err)
	}
	if !notModified || postings != nil || !reflect.DeepEqual(next, cache) {
		t.Errorf("notModified = %v, postings = %+v, cache changed = %v", notModified, postings, !reflect.DeepEqual(next, cache))
	}
	if stats.Requests != 1 || stats.BytesIn == 0 {
		t.Errorf("stats = %+v, want one full download", stats)
	}

	current.Store(fixture(t, "board_missing_optional.json"))
	postings, next, notModified, _, err = adapter.Fetch(context.Background(), source, cache)
	if err != nil {
		t.Fatalf("third Fetch: %v", err)
	}
	if notModified || len(postings) != 2 {
		t.Errorf("notModified = %v, postings = %d, want a changed board", notModified, len(postings))
	}
	assertBodyHashUpdated(t, next, pageURL(srv.URL, "aurora", 0), *cached.BodyHash)
	if validators.Load() != 0 {
		t.Errorf("server saw %d conditional requests without supplied validators", validators.Load())
	}
}

func TestFetchBodyHashFallbackPaginated(t *testing.T) {
	page0, page1 := genPage(t, 0, 100), genPage(t, 100, 3)
	srv := serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if skipOf(t, r) == 100 {
			_, _ = w.Write(page1)
			return
		}
		_, _ = w.Write(page0)
	}))
	adapter := New(clientFor(t, srv.URL, nil), srv.URL)
	source := sourceFor("acme")

	_, cache, _, _, err := adapter.Fetch(context.Background(), source, sources.CacheState{})
	if err != nil || len(cache.Pages) != 2 {
		t.Fatalf("first Fetch: pages = %d, err = %v", len(cache.Pages), err)
	}
	postings, next, notModified, stats, err := adapter.Fetch(context.Background(), source, cache)
	if err != nil {
		t.Fatalf("second Fetch: %v", err)
	}
	if !notModified || postings != nil || !reflect.DeepEqual(next, cache) {
		t.Errorf("notModified = %v, postings = %+v, cache changed = %v", notModified, postings, !reflect.DeepEqual(next, cache))
	}
	if stats.Requests != 2 {
		t.Errorf("stats = %+v, want two hash comparisons", stats)
	}
}

func TestFetchOversizedBody(t *testing.T) {
	body := fixture(t, "board.json")
	srv := serve(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(body)
	}))
	adapter := New(clientFor(t, srv.URL, func(cfg *httpfetch.Config) {
		cfg.MaxBodyBytes = 16
	}), srv.URL)
	cache := sentinelCache()

	postings, next, notModified, _, err := adapter.Fetch(context.Background(), sourceFor("aurora"), cache)
	if kindOf(t, err) != httpfetch.TooLarge {
		t.Errorf("kind = %v, want too_large (err = %v)", kindOf(t, err), err)
	}
	if postings != nil || notModified || !reflect.DeepEqual(next, cache) {
		t.Errorf("postings = %+v, notModified = %v, cache = %+v", postings, notModified, next)
	}
}

func TestFetchRequestShape(t *testing.T) {
	page0, page1 := genPage(t, 0, 100), genPage(t, 100, 3)
	var mu sync.Mutex
	var requests []string
	srv := serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests = append(requests, r.URL.Path+"?"+r.URL.RawQuery)
		mu.Unlock()
		if skipOf(t, r) == 100 {
			_, _ = w.Write(page1)
			return
		}
		_, _ = w.Write(page0)
	}))
	adapter := New(clientFor(t, srv.URL, nil), srv.URL)

	postings, _, _, stats, err := adapter.Fetch(context.Background(), sourceFor("Acme_Corp-1"), sources.CacheState{})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	want := []string{
		"/v0/postings/Acme_Corp-1?mode=json&skip=0&limit=100",
		"/v0/postings/Acme_Corp-1?mode=json&skip=100&limit=100",
	}
	mu.Lock()
	got := append([]string(nil), requests...)
	mu.Unlock()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("requests = %q, want %q", got, want)
	}
	if len(postings) != 103 {
		t.Fatalf("postings = %d, want 103", len(postings))
	}
	for i, posting := range postings {
		if posting.ExternalID != fmt.Sprintf("job-%04d", i) {
			t.Fatalf("posting %d has id %q, want job-%04d", i, posting.ExternalID, i)
		}
	}
	wantOut := sentBytes(t, pageURL(srv.URL, "Acme_Corp-1", 0), nil) + sentBytes(t, pageURL(srv.URL, "Acme_Corp-1", 100), nil)
	if stats.Requests != 2 || stats.BytesIn != int64(len(page0)+len(page1)) || stats.BytesOut != wantOut {
		t.Errorf("stats = %+v, want 2 requests, %d bytes in and %d bytes out", stats, len(page0)+len(page1), wantOut)
	}
}

func TestFetchAgainstMock(t *testing.T) {
	srv := serve(t, mock.New())
	adapter := New(clientFor(t, srv.URL, nil), srv.URL)
	source := sourceFor("orbit")

	postings, cache, notModified, _, err := adapter.Fetch(context.Background(), source, sources.CacheState{})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if notModified {
		t.Error("notModified = true on a first fetch")
	}
	description := "Build navigation tools for Orbit Workshop.\n\nWhat you will do\n\n<ul><li>Build navigation tools.</li></ul>\n\nOrbit Workshop welcomes every applicant."
	compensation := json.RawMessage(`{"SalaryMin":"90000","SalaryMax":"120000","Currency":"USD","SalaryPeriod":"yearly"}`)
	want := []jobs.Posting{
		{
			ExternalID:     "1",
			Title:          new("Junior Backend Engineer"),
			ListingURL:     new("https://orbit.example/jobs/orbit/1"),
			ApplyURL:       new("https://orbit.example/jobs/orbit/1/apply"),
			Description:    new(description),
			Locations:      &[]string{"Remote"},
			WorkplaceType:  new("remote"),
			EmploymentType: new("Regular Full Time (Salary)"),
			Department:     new("Engineering"),
			CountryCode:    new("US"),
			Compensation:   compensation,
		},
		{
			ExternalID:     "2",
			Title:          new("Platform Engineer"),
			ListingURL:     new("https://orbit.example/jobs/orbit/2"),
			ApplyURL:       new("https://orbit.example/jobs/orbit/2/apply"),
			Description:    new(description),
			Locations:      &[]string{"Remote"},
			WorkplaceType:  new("remote"),
			EmploymentType: new("Regular Full Time (Salary)"),
			Department:     new("Engineering"),
			CountryCode:    new("US"),
			Compensation:   compensation,
		},
	}
	if !reflect.DeepEqual(postings, want) {
		t.Errorf("postings = %+v, want %+v", postings, want)
	}

	postings, next, notModified, _, err := adapter.Fetch(context.Background(), source, cache)
	if err != nil {
		t.Fatalf("conditional Fetch: %v", err)
	}
	if !notModified || postings != nil || !reflect.DeepEqual(next, cache) {
		t.Errorf("notModified = %v, postings = %+v, cache changed = %v", notModified, postings, !reflect.DeepEqual(next, cache))
	}

	_, _, _, _, err = adapter.Fetch(context.Background(), sourceFor("missing"), sources.CacheState{})
	if kindOf(t, err) != httpfetch.NotFound {
		t.Errorf("kind = %v, want not_found for an unknown board (err = %v)", kindOf(t, err), err)
	}
}

func TestFetchPageCap(t *testing.T) {
	var hits atomic.Int64
	srv := serve(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n := int(hits.Add(1))
		_, _ = w.Write(genPage(t, (n-1)*100, 100))
	}))
	adapter := New(clientFor(t, srv.URL, nil), srv.URL)
	cache := sentinelCache()

	postings, next, notModified, stats, err := adapter.Fetch(context.Background(), sourceFor("acme"), cache)
	if kindOf(t, err) != httpfetch.TooLarge {
		t.Errorf("kind = %v, want too_large (err = %v)", kindOf(t, err), err)
	}
	if hits.Load() != 10 || stats.Requests != 10 {
		t.Errorf("hits = %d, stats = %+v, want exactly 10 pages", hits.Load(), stats)
	}
	if postings != nil || notModified || !reflect.DeepEqual(next, cache) {
		t.Errorf("postings = %+v, notModified = %v, cache = %+v", postings, notModified, next)
	}
}

func assertIdentityCase(t *testing.T, page1 string, wantKind httpfetch.Kind, wantLen int) {
	t.Helper()
	page0 := genPage(t, 0, 100)
	srv := serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if skipOf(t, r) == 100 {
			_, _ = w.Write([]byte(page1))
			return
		}
		_, _ = w.Write(page0)
	}))
	adapter := New(clientFor(t, srv.URL, nil), srv.URL)
	cache := sentinelCache()

	postings, next, _, _, err := adapter.Fetch(context.Background(), sourceFor("acme"), cache)
	if wantKind == "" {
		if err != nil {
			t.Fatalf("Fetch: %v", err)
		}
		if len(postings) != wantLen {
			t.Errorf("postings = %d, want %d", len(postings), wantLen)
		}
		return
	}
	if kindOf(t, err) != wantKind {
		t.Errorf("kind = %v, want %v (err = %v)", kindOf(t, err), wantKind, err)
	}
	if postings != nil || !reflect.DeepEqual(next, cache) {
		t.Errorf("postings = %+v, cache = %+v", postings, next)
	}
}

func TestFetchIdentity(t *testing.T) {
	for _, c := range []struct {
		name     string
		page1    string
		wantKind httpfetch.Kind
		wantLen  int
	}{
		{
			name:     "identical copies collapse",
			page1:    `[{"id":"job-0000","hostedUrl":"https://jobs.lever.example/acme/job-0000","applyUrl":"https://jobs.lever.example/acme/job-0000/apply","workplaceType":"onsite"},{"id":"job-0100"}]`,
			wantKind: "",
			wantLen:  101,
		},
		{
			name:     "conflicting copies are malformed",
			page1:    `[{"id":"job-0000","workplaceType":"remote"},{"id":"job-0100"}]`,
			wantKind: httpfetch.Malformed,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			assertIdentityCase(t, c.page1, c.wantKind, c.wantLen)
		})
	}
}

func TestFetchRepeatedPage(t *testing.T) {
	page0 := genPage(t, 0, 100)
	var hits atomic.Int64
	srv := serve(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write(page0)
	}))
	adapter := New(clientFor(t, srv.URL, nil), srv.URL)

	postings, _, _, _, err := adapter.Fetch(context.Background(), sourceFor("acme"), sources.CacheState{})
	if kindOf(t, err) != httpfetch.Malformed {
		t.Errorf("kind = %v, want malformed for a repeated page (err = %v)", kindOf(t, err), err)
	}
	if postings != nil {
		t.Errorf("postings = %+v, want nil", postings)
	}
	if hits.Load() != 2 {
		t.Errorf("hits = %d, want 2 before rejecting the repeat", hits.Load())
	}
}

func TestFetchUndocumentedCreatedAt(t *testing.T) {
	body := fixture(t, "board_undocumented_createdat.json")
	srv := serve(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(body)
	}))
	adapter := New(clientFor(t, srv.URL, nil), srv.URL)

	postings, _, _, _, err := adapter.Fetch(context.Background(), sourceFor("aurora"), sources.CacheState{})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	published := time.UnixMilli(1767225600000).UTC()
	want := []jobs.Posting{
		{
			ExternalID:    "createdat-numeric",
			ListingURL:    new("https://jobs.lever.example/aurora-widgets/createdat-numeric"),
			ApplyURL:      new("https://jobs.lever.example/aurora-widgets/createdat-numeric/apply"),
			WorkplaceType: new("onsite"),
			PublishedAt:   &published,
		},
		{ExternalID: "createdat-string"},
		{ExternalID: "createdat-absent"},
		{ExternalID: "createdat-fractional"},
		{ExternalID: "createdat-null"},
	}
	if !reflect.DeepEqual(postings, want) {
		t.Errorf("postings = %+v, want %+v", postings, want)
	}
	for _, posting := range postings {
		if posting.ProviderUpdatedAt != nil {
			t.Errorf("%s: ProviderUpdatedAt = %v, want unknown", posting.ExternalID, posting.ProviderUpdatedAt)
		}
	}
}

func TestFetchInvalidSource(t *testing.T) {
	longToken := strings.Repeat("a", 65)
	for _, c := range []struct {
		name   string
		source sources.Source
	}{
		{"empty token", sources.Source{SourceID: "lever:", Provider: sources.Lever}},
		{"space in token", sources.Source{SourceID: "lever:bad token", Provider: sources.Lever, Token: "bad token"}},
		{"slash in token", sources.Source{SourceID: "lever:a/b", Provider: sources.Lever, Token: "a/b"}},
		{"token too long", sources.Source{SourceID: "lever:" + longToken, Provider: sources.Lever, Token: longToken}},
		{"id mismatch", sources.Source{SourceID: "lever:other", Provider: sources.Lever, Token: "acme"}},
		{"uppercase id", sources.Source{SourceID: "lever:ACME", Provider: sources.Lever, Token: "ACME"}},
		{"wrong provider", sources.Source{SourceID: "greenhouse:acme", Provider: sources.Greenhouse, Token: "acme"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			var hits atomic.Int64
			srv := serve(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				hits.Add(1)
				_, _ = w.Write([]byte(`[]`))
			}))
			adapter := New(clientFor(t, srv.URL, nil), srv.URL)
			cache := sentinelCache()

			postings, next, notModified, stats, err := adapter.Fetch(context.Background(), c.source, cache)
			if kindOf(t, err) != httpfetch.Forbidden {
				t.Errorf("kind = %v, want forbidden (err = %v)", kindOf(t, err), err)
			}
			if hits.Load() != 0 || stats.Requests != 0 {
				t.Errorf("hits = %d, stats = %+v, want no request", hits.Load(), stats)
			}
			if postings != nil || notModified || !reflect.DeepEqual(next, cache) {
				t.Errorf("postings = %+v, notModified = %v, cache = %+v", postings, notModified, next)
			}
		})
	}
}

func TestFetchHostSelection(t *testing.T) {
	for _, c := range []struct {
		name     string
		host     string
		wantHost string
	}{
		{"default", "", "api.lever.co"},
		{"eu", "api.eu.lever.co", "api.eu.lever.co"},
		{"eu mixed case and space", " API.EU.LEVER.CO ", "api.eu.lever.co"},
		{"unrelated host", "jobs.lever.co", "api.lever.co"},
	} {
		t.Run(c.name, func(t *testing.T) {
			client := clientFor(t, "http://127.0.0.1:1", func(cfg *httpfetch.Config) {
				cfg.AllowedHosts = []string{"blocked.example.test"}
			})
			adapter := New(client, "")
			source := sourceFor("aurora")
			source.Host = c.host

			_, _, _, _, err := adapter.Fetch(context.Background(), source, sources.CacheState{})
			if kindOf(t, err) != httpfetch.Forbidden {
				t.Errorf("kind = %v, want forbidden for an unlisted host (err = %v)", kindOf(t, err), err)
			}
			if !strings.Contains(err.Error(), c.wantHost) {
				t.Errorf("error %q does not name %q", err, c.wantHost)
			}
		})
	}

	t.Run("explicit base overrides the host field", func(t *testing.T) {
		var hits atomic.Int64
		srv := serve(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			hits.Add(1)
			_, _ = w.Write(fixture(t, "board_empty.json"))
		}))
		adapter := New(clientFor(t, srv.URL, nil), srv.URL)
		source := sourceFor("aurora")
		source.Host = "api.eu.lever.co"

		if _, _, _, _, err := adapter.Fetch(context.Background(), source, sources.CacheState{}); err != nil {
			t.Fatalf("Fetch: %v", err)
		}
		if hits.Load() != 1 {
			t.Errorf("hits = %d, want the configured base to serve the request", hits.Load())
		}
	})

	t.Run("default production base still honors eu host on source", func(t *testing.T) {
		client := clientFor(t, "http://127.0.0.1:1", func(cfg *httpfetch.Config) {
			cfg.AllowedHosts = []string{"blocked.example.test"}
		})
		adapter := New(client, productionBase)
		source := sourceFor("aurora")
		source.Host = "api.eu.lever.co"

		_, _, _, _, err := adapter.Fetch(context.Background(), source, sources.CacheState{})
		if kindOf(t, err) != httpfetch.Forbidden {
			t.Errorf("kind = %v, want forbidden for an unlisted host (err = %v)", kindOf(t, err), err)
		}
		if !strings.Contains(err.Error(), "api.eu.lever.co") {
			t.Errorf("error %q does not name api.eu.lever.co", err)
		}
	})
}

func changedBoardHandler(t *testing.T, page0 *atomic.Value, page1 []byte, page1Hits, page1Conditional *atomic.Int64) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, r *http.Request) {
		if skipOf(t, r) != 100 {
			_, _ = w.Write(page0.Load().([]byte))
			return
		}
		page1Hits.Add(1)
		w.Header().Set("ETag", `"p1"`)
		if r.Header.Get("If-None-Match") == `"p1"` {
			page1Conditional.Add(1)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		_, _ = w.Write(page1)
	}
}

func TestFetchChangedBoardRefetchesUnchangedPages(t *testing.T) {
	page1 := genPage(t, 100, 3)
	var page0 atomic.Value
	page0.Store(genPage(t, 0, 100))
	var page1Hits, page1Conditional atomic.Int64
	srv := serve(t, changedBoardHandler(t, &page0, page1, &page1Hits, &page1Conditional))
	adapter := New(clientFor(t, srv.URL, nil), srv.URL)
	source := sourceFor("acme")

	_, cache, _, _, err := adapter.Fetch(context.Background(), source, sources.CacheState{})
	if err != nil || len(cache.Pages) != 2 {
		t.Fatalf("first Fetch: pages = %d, err = %v", len(cache.Pages), err)
	}
	page0.Store(genPageWith(t, 0, 100, "hybrid"))

	postings, next, notModified, stats, err := adapter.Fetch(context.Background(), source, cache)
	if err != nil {
		t.Fatalf("second Fetch: %v", err)
	}
	if notModified {
		t.Error("notModified = true for a changed board")
	}
	if len(postings) != 103 {
		t.Errorf("postings = %d, want the full snapshot of 100 + 3 postings", len(postings))
	}
	if page1Hits.Load() != 3 || page1Conditional.Load() != 1 {
		t.Errorf("page1 hits = %d, conditional = %d, want 3 and 1", page1Hits.Load(), page1Conditional.Load())
	}
	if stats.Requests != 3 {
		t.Errorf("stats = %+v, want three requests on the changed board", stats)
	}
	if next.SnapshotHash == nil || *next.SnapshotHash == *cache.SnapshotHash {
		t.Error("SnapshotHash did not change")
	}
	if len(next.Pages) != 2 {
		t.Errorf("cache pages = %+v, want two current pages", next.Pages)
	}
}

func TestFetchLaterPageFailure(t *testing.T) {
	page0 := genPage(t, 0, 100)
	srv := serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if skipOf(t, r) == 100 {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write(page0)
	}))
	adapter := New(clientFor(t, srv.URL, nil), srv.URL)
	cache := sentinelCache()

	postings, next, notModified, stats, err := adapter.Fetch(context.Background(), sourceFor("acme"), cache)
	if kindOf(t, err) != httpfetch.NotFound {
		t.Errorf("kind = %v, want not_found (err = %v)", kindOf(t, err), err)
	}
	if postings != nil || notModified || !reflect.DeepEqual(next, cache) {
		t.Errorf("postings = %+v, notModified = %v, cache = %+v", postings, notModified, next)
	}
	if stats.Requests != 2 || stats.BytesIn != int64(len(page0)) {
		t.Errorf("stats = %+v, want both page costs", stats)
	}
}

func TestFetchCanceled(t *testing.T) {
	var hits atomic.Int64
	srv := serve(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(`[]`))
	}))
	adapter := New(clientFor(t, srv.URL, nil), srv.URL)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cache := sentinelCache()

	postings, next, notModified, stats, err := adapter.Fetch(ctx, sourceFor("aurora"), cache)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
	if hits.Load() != 0 || stats != (app.FetchStats{}) {
		t.Errorf("hits = %d, stats = %+v, want no work", hits.Load(), stats)
	}
	if postings != nil || notModified || !reflect.DeepEqual(next, cache) {
		t.Errorf("postings = %+v, notModified = %v, cache = %+v", postings, notModified, next)
	}
}

func TestFetchNotModifiedRequiresCompleteBaseline(t *testing.T) {
	body := fixture(t, "board.json")
	var hits atomic.Int64
	srv := serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("ETag", `"v1"`)
		if r.Header.Get("If-None-Match") == `"v1"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		_, _ = w.Write(body)
	}))
	adapter := New(clientFor(t, srv.URL, nil), srv.URL)
	cache := sources.CacheState{
		Pages: map[string]sources.PageCache{
			pageURL(srv.URL, "aurora", 0): {ETag: new(`"v1"`)},
		},
	}

	postings, _, notModified, stats, err := adapter.Fetch(context.Background(), sourceFor("aurora"), cache)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if notModified {
		t.Error("notModified = true without a complete baseline")
	}
	if len(postings) != 2 {
		t.Errorf("postings = %d, want the refetched board", len(postings))
	}
	if hits.Load() != 2 || stats.Requests != 2 {
		t.Errorf("hits = %d, stats = %+v, want a conditional request then a refetch", hits.Load(), stats)
	}
}

func TestFetchTransientRetries(t *testing.T) {
	body := fixture(t, "board.json")
	var hits atomic.Int64
	srv := serve(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if hits.Add(1) == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = w.Write(body)
	}))
	adapter := New(clientFor(t, srv.URL, nil), srv.URL)

	postings, _, _, stats, err := adapter.Fetch(context.Background(), sourceFor("aurora"), sources.CacheState{})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(postings) != 2 {
		t.Errorf("postings = %d, want 2", len(postings))
	}
	if stats.Requests != 2 || stats.BytesIn != int64(len(body)) {
		t.Errorf("stats = %+v, want both attempts counted", stats)
	}
}
