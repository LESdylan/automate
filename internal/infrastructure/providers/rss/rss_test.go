package rss

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/domain/jobs"
	"github.com/LESdylan/automate/internal/domain/sources"
	"github.com/LESdylan/automate/internal/infrastructure/httpfetch"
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

func serve(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return srv
}

func clientFor(t *testing.T, rawURL string, tune func(*httpfetch.Config)) *httpfetch.Client {
	t.Helper()
	target, err := url.Parse(rawURL)
	if err != nil {
		t.Fatal(err)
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
	client, err := httpfetch.New(cfg, nil,
		func(ctx context.Context, _ time.Duration) error { return ctx.Err() },
		func(time.Duration) time.Duration { return 0 })
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func sourceFor(t *testing.T, token string) sources.Source {
	t.Helper()
	id, err := sources.NewID(sources.RSS, token)
	if err != nil {
		t.Fatalf("source ID: %v", err)
	}
	return sources.Source{
		SourceID:  id,
		CompanyID: "company-aurora",
		Provider:  sources.RSS,
		Token:     token,
		State:     sources.Active,
		Priority:  sources.Normal,
		Enabled:   true,
	}
}

func feedURL(base, token string) string {
	return base + "/feeds/" + token + ".xml"
}

func registryFor(base, token string) map[string]string {
	return map[string]string{token: feedURL(base, token)}
}

func adapterFor(t *testing.T, base, token string, tune func(*httpfetch.Config)) *Adapter {
	t.Helper()
	adapter, err := New(clientFor(t, base, tune), registryFor(base, token))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return adapter
}

func kindOf(t *testing.T, err error) httpfetch.Kind {
	t.Helper()
	kind := fetcherr.KindOf(err)
	if kind == "" {
		t.Fatalf("error is not classified: %v", err)
	}
	return kind
}

func sentinelCache(feed string) sources.CacheState {
	return sources.CacheState{
		Pages:        map[string]sources.PageCache{feed: {ETag: sp(`"old"`)}},
		SnapshotHash: sp("old-snapshot"),
	}
}

func sp(value string) *string { return &value }

func hashOf(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

func tp(value time.Time) *time.Time { return &value }

func timeEqual(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Equal(*b)
}

func postingEqual(a, b jobs.Posting) bool {
	if !timeEqual(a.PublishedAt, b.PublishedAt) || !timeEqual(a.ProviderUpdatedAt, b.ProviderUpdatedAt) {
		return false
	}
	a.PublishedAt, b.PublishedAt = nil, nil
	a.ProviderUpdatedAt, b.ProviderUpdatedAt = nil, nil
	return reflect.DeepEqual(a, b)
}

func postingsEqual(a, b []jobs.Posting) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !postingEqual(a[i], b[i]) {
			return false
		}
	}
	return true
}

func feedWithItems(count int) []byte {
	var body strings.Builder
	body.WriteString(`<rss version="2.0"><channel>`)
	for i := range count {
		fmt.Fprintf(&body, `<item><guid>job-%04d</guid><title>Role %d</title><link>https://aurora.example/jobs/%04d</link></item>`, i, i, i)
	}
	body.WriteString(`</channel></rss>`)
	return []byte(body.String())
}

func TestFetchMapsRSS(t *testing.T) {
	body := fixture(t, "rss.xml")
	srv := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("ETag", `"feed-v1"`)
		w.Header().Set("Last-Modified", "Wed, 31 Dec 2025 23:59:59 GMT")
		_, _ = w.Write(body)
	})
	feed := feedURL(srv.URL, "aurora")
	adapter := adapterFor(t, srv.URL, "aurora", nil)

	postings, next, notModified, stats, err := adapter.Fetch(context.Background(), sourceFor(t, "aurora"), sources.CacheState{})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if notModified {
		t.Error("notModified = true on a first fetch")
	}
	want := []jobs.Posting{
		{
			ExternalID:  "aurora-job-1",
			Title:       sp("Senior Widget Engineer"),
			ListingURL:  sp("https://aurora.example/jobs/widget-engineer"),
			Description: sp("<p>Build widgets at Aurora Widgets.</p>"),
			PublishedAt: tp(time.Date(2026, 1, 5, 8, 30, 0, 0, time.UTC)),
		},
		{
			ExternalID:  "https://aurora.example/jobs/logistics-analyst",
			Title:       sp("Logistics Analyst"),
			ListingURL:  sp("https://aurora.example/jobs/logistics-analyst"),
			Description: sp("Plan deliveries for the widget line."),
			PublishedAt: tp(time.Date(2026, 1, 6, 10, 0, 0, 0, time.UTC)),
		},
	}
	if !postingsEqual(postings, want) {
		t.Errorf("postings = %+v, want %+v", postings, want)
	}
	cached, ok := next.Pages[feed]
	if !ok || len(next.Pages) != 1 {
		t.Fatalf("cache pages = %+v, want one entry keyed by %q", next.Pages, feed)
	}
	if cached.ETag == nil || *cached.ETag != `"feed-v1"` {
		t.Errorf("ETag = %v, want \"feed-v1\"", cached.ETag)
	}
	if cached.LastModified == nil || *cached.LastModified != "Wed, 31 Dec 2025 23:59:59 GMT" {
		t.Errorf("LastModified = %v", cached.LastModified)
	}
	if cached.BodyHash != nil {
		t.Errorf("BodyHash = %v, want nil when validators are present", cached.BodyHash)
	}
	if next.SnapshotHash == nil || *next.SnapshotHash != hashOf(body) {
		t.Errorf("SnapshotHash = %v, want the body hash %q", next.SnapshotHash, hashOf(body))
	}
	wantStats := app.FetchStats{Requests: 1, BytesIn: int64(len(body)), BytesOut: sentBytes(t, feed, nil)}
	if stats != wantStats {
		t.Errorf("stats = %+v, want %+v", stats, wantStats)
	}
}

func TestFetchMapsAtom(t *testing.T) {
	body := fixture(t, "atom.xml")
	srv := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(body)
	})
	feed := feedURL(srv.URL, "aurora")
	adapter := adapterFor(t, srv.URL, "aurora", nil)

	postings, next, notModified, stats, err := adapter.Fetch(context.Background(), sourceFor(t, "aurora"), sources.CacheState{})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if notModified {
		t.Error("notModified = true on a first fetch")
	}
	want := []jobs.Posting{
		{
			ExternalID:  "urn:aurora:job:1",
			Title:       sp("Senior Widget Engineer"),
			ListingURL:  sp("https://aurora.example/jobs/widget-engineer"),
			Description: sp("<p>Build widgets at Aurora Widgets.</p>"),
			PublishedAt: tp(time.Date(2026, 1, 5, 8, 30, 0, 0, time.UTC)),
		},
		{
			ExternalID:  "urn:aurora:job:2",
			Title:       sp("Logistics Analyst"),
			ListingURL:  sp("https://aurora.example/jobs/logistics-analyst"),
			Description: sp("Plan deliveries for the widget line."),
			PublishedAt: tp(time.Date(2026, 1, 6, 10, 0, 0, 0, time.UTC)),
		},
	}
	if !postingsEqual(postings, want) {
		t.Errorf("postings = %+v, want %+v", postings, want)
	}
	cached := next.Pages[feed]
	if cached.ETag != nil || cached.LastModified != nil {
		t.Errorf("cache entry = %+v, want no validators", cached)
	}
	if cached.BodyHash == nil || *cached.BodyHash != hashOf(body) {
		t.Errorf("BodyHash = %v, want the body hash %q", cached.BodyHash, hashOf(body))
	}
	if stats != (app.FetchStats{Requests: 1, BytesIn: int64(len(body)), BytesOut: sentBytes(t, feed, nil)}) {
		t.Errorf("stats = %+v", stats)
	}
}

func assertEmptyFeed(t *testing.T, name string) {
	t.Helper()
	body := fixture(t, name)
	srv := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(body)
	})
	adapter := adapterFor(t, srv.URL, "aurora", nil)

	postings, next, notModified, stats, err := adapter.Fetch(context.Background(), sourceFor(t, "aurora"), sources.CacheState{})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if notModified {
		t.Error("notModified = true on a first fetch")
	}
	if postings == nil || len(postings) != 0 {
		t.Errorf("postings = %+v, want an empty non-nil slice", postings)
	}
	if next.SnapshotHash == nil || len(next.Pages) != 1 {
		t.Errorf("cache = %+v, want a complete empty snapshot", next)
	}
	if stats.Requests != 1 || stats.BytesIn != int64(len(body)) {
		t.Errorf("stats = %+v", stats)
	}
}

func TestFetchEmptyFeed(t *testing.T) {
	for _, name := range []string{"rss_empty.xml", "atom_empty.xml"} {
		t.Run(name, func(t *testing.T) {
			assertEmptyFeed(t, name)
		})
	}
}

func TestFetchUnregisteredToken(t *testing.T) {
	var hits atomic.Int64
	srv := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write(fixture(t, "rss.xml"))
	})
	adapter := adapterFor(t, srv.URL, "aurora", nil)
	cache := sentinelCache(feedURL(srv.URL, "beacon"))

	postings, next, notModified, stats, err := adapter.Fetch(context.Background(), sourceFor(t, "beacon"), cache)
	if kindOf(t, err) != httpfetch.NotFound {
		t.Errorf("kind = %v, want not_found (err = %v)", kindOf(t, err), err)
	}
	if hits.Load() != 0 || stats != (app.FetchStats{}) {
		t.Errorf("hits = %d, stats = %+v, want no request", hits.Load(), stats)
	}
	if postings != nil || notModified || !reflect.DeepEqual(next, cache) {
		t.Errorf("postings = %+v, notModified = %v, cache = %+v", postings, notModified, next)
	}
}

func TestFetchUsesRegisteredURLOnly(t *testing.T) {
	var mu sync.Mutex
	var requests []string
	var srv *httptest.Server
	srv = serve(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests = append(requests, r.URL.RequestURI())
		mu.Unlock()
		_, _ = w.Write([]byte(`<rss version="2.0"><channel>` +
			`<link>` + srv.URL + `/elsewhere</link>` +
			`<item><guid>aurora-job-1</guid><link>https://decoy.example/jobs/1</link></item>` +
			`</channel></rss>`))
	})
	feed := srv.URL + "/feeds/aurora.xml?format=xml"
	adapter, err := New(clientFor(t, srv.URL, nil), map[string]string{"aurora": feed})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	source := sourceFor(t, "aurora")
	source.Host = "decoy.example"
	source.BoardURL = "https://decoy.example/other.xml"

	postings, _, _, stats, err := adapter.Fetch(context.Background(), source, sources.CacheState{})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	mu.Lock()
	got := append([]string(nil), requests...)
	mu.Unlock()
	if !reflect.DeepEqual(got, []string{"/feeds/aurora.xml?format=xml"}) {
		t.Errorf("requests = %q, want only the registered feed", got)
	}
	if len(postings) != 1 || postings[0].ListingURL == nil || *postings[0].ListingURL != "https://decoy.example/jobs/1" {
		t.Errorf("postings = %+v, want the feed link kept as data without being fetched", postings)
	}
	if stats.Requests != 1 {
		t.Errorf("stats = %+v, want one request", stats)
	}
}

func assertRejectsFeedURL(t *testing.T, rawURL string) {
	t.Helper()
	adapter, err := New(clientFor(t, "http://127.0.0.1:1", nil), map[string]string{"aurora": rawURL})
	if err == nil {
		t.Fatalf("New accepted %q", rawURL)
	}
	if adapter != nil {
		t.Errorf("adapter = %+v, want nil on rejection", adapter)
	}
}

func assertAcceptsFeedURL(t *testing.T, rawURL string) {
	t.Helper()
	adapter, err := New(clientFor(t, "http://127.0.0.1:1", nil), map[string]string{"aurora": rawURL})
	if err != nil || adapter == nil {
		t.Fatalf("New(%q) = %v, %v", rawURL, adapter, err)
	}
}

func TestNewRegistryValidation(t *testing.T) {
	for _, c := range []struct {
		name string
		url  string
	}{
		{"unparsable", "https://[::1"},
		{"empty", ""},
		{"relative", "/feeds/aurora.xml"},
		{"no scheme", "feeds.example/aurora.xml"},
		{"ftp", "ftp://feeds.example/aurora.xml"},
		{"file", "file:///feeds/aurora.xml"},
		{"mailto", "mailto:jobs@aurora.example"},
		{"user info", "https://operator:secret@feeds.example/aurora.xml"},
		{"user without password", "https://operator@feeds.example/aurora.xml"},
		{"empty host", "https:///aurora.xml"},
	} {
		t.Run(c.name, func(t *testing.T) {
			assertRejectsFeedURL(t, c.url)
		})
	}
	for _, c := range []struct {
		name string
		url  string
	}{
		{"https", "https://feeds.example/aurora.xml"},
		{"http", "http://feeds.example/aurora.xml"},
		{"port and query", "https://feeds.example:8443/aurora.xml?format=xml"},
	} {
		t.Run(c.name, func(t *testing.T) {
			assertAcceptsFeedURL(t, c.url)
		})
	}
	for _, board := range []string{"", "bad token", "a/b", strings.Repeat("a", 65)} {
		t.Run("token "+board, func(t *testing.T) {
			if _, err := New(clientFor(t, "http://127.0.0.1:1", nil), map[string]string{board: "https://feeds.example/aurora.xml"}); err == nil {
				t.Errorf("New accepted the token %q", board)
			}
		})
	}
	t.Run("nil client", func(t *testing.T) {
		if _, err := New(nil, map[string]string{"aurora": "https://feeds.example/aurora.xml"}); err == nil {
			t.Error("New accepted a nil client")
		}
	})
	t.Run("empty registry", func(t *testing.T) {
		if _, err := New(clientFor(t, "http://127.0.0.1:1", nil), nil); err != nil {
			t.Errorf("New rejected an empty registry: %v", err)
		}
	})
}

func TestNewCopiesRegistry(t *testing.T) {
	var hits atomic.Int64
	srv := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write(fixture(t, "rss_empty.xml"))
	})
	feeds := registryFor(srv.URL, "aurora")
	adapter, err := New(clientFor(t, srv.URL, nil), feeds)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	feeds["aurora"] = srv.URL + "/feeds/replaced.xml"
	feeds["beacon"] = srv.URL + "/feeds/beacon.xml"

	if _, _, _, _, err := adapter.Fetch(context.Background(), sourceFor(t, "aurora"), sources.CacheState{}); err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	_, _, _, _, err = adapter.Fetch(context.Background(), sourceFor(t, "beacon"), sources.CacheState{})
	if kindOf(t, err) != httpfetch.NotFound {
		t.Errorf("kind = %v, want not_found for a token added after New", kindOf(t, err))
	}
	if hits.Load() != 1 {
		t.Errorf("hits = %d, want the original registered feed only", hits.Load())
	}
}

func TestFetchMalformedBody(t *testing.T) {
	for _, c := range []struct {
		name string
		body string
	}{
		{"truncated fixture", string(fixture(t, "rss_malformed.xml"))},
		{"unknown root", string(fixture(t, "unknown_root.xml"))},
		{"doctype", string(fixture(t, "doctype.xml"))},
		{"undefined entity", string(fixture(t, "entity.xml"))},
		{"empty body", ""},
		{"not xml", "Aurora Widgets careers"},
		{"html root", `<html><body>careers</body></html>`},
		{"mismatched tags", `<rss version="2.0"><channel></rss>`},
		{"rss without channel", `<rss version="2.0"></rss>`},
		{"unclosed item", `<rss version="2.0"><channel><item><guid>a</guid>`},
		{"unclosed entry", `<feed><entry><id>a</id></entry>`},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv := serve(t, func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(c.body))
			})
			adapter := adapterFor(t, srv.URL, "aurora", nil)
			cache := sentinelCache(feedURL(srv.URL, "aurora"))

			postings, next, notModified, _, err := adapter.Fetch(context.Background(), sourceFor(t, "aurora"), cache)
			if kindOf(t, err) != httpfetch.Malformed {
				t.Errorf("kind = %v, want malformed (err = %v)", kindOf(t, err), err)
			}
			if postings != nil || notModified || !reflect.DeepEqual(next, cache) {
				t.Errorf("postings = %+v, notModified = %v, cache = %+v", postings, notModified, next)
			}
		})
	}
}

func TestFetchNotFound(t *testing.T) {
	srv := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte("gone"))
	})
	adapter := adapterFor(t, srv.URL, "aurora", nil)
	cache := sentinelCache(feedURL(srv.URL, "aurora"))

	postings, next, notModified, stats, err := adapter.Fetch(context.Background(), sourceFor(t, "aurora"), cache)
	if kindOf(t, err) != httpfetch.NotFound {
		t.Errorf("kind = %v, want not_found (err = %v)", kindOf(t, err), err)
	}
	if postings != nil || notModified || !reflect.DeepEqual(next, cache) {
		t.Errorf("postings = %+v, notModified = %v, cache = %+v", postings, notModified, next)
	}
	if stats.Requests != 1 || stats.BytesIn != 4 {
		t.Errorf("stats = %+v, want one request and the error body", stats)
	}
}

func TestFetchRateLimitedKeepsRetryAfter(t *testing.T) {
	srv := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "9")
		w.WriteHeader(http.StatusTooManyRequests)
	})
	adapter := adapterFor(t, srv.URL, "aurora", nil)
	cache := sentinelCache(feedURL(srv.URL, "aurora"))

	postings, next, notModified, _, err := adapter.Fetch(context.Background(), sourceFor(t, "aurora"), cache)
	var failure httpfetch.Error
	if !errors.As(err, &failure) {
		t.Fatalf("error is not classified: %v", err)
	}
	if failure.Kind != httpfetch.RateLimited {
		t.Errorf("kind = %v, want rate_limited", failure.Kind)
	}
	if failure.RetryAfter != 9*time.Second || fetcherr.RetryAfter(err) != 9*time.Second {
		t.Errorf("RetryAfter = %v, want 9s", failure.RetryAfter)
	}
	if postings != nil || notModified || !reflect.DeepEqual(next, cache) {
		t.Errorf("postings = %+v, notModified = %v, cache = %+v", postings, notModified, next)
	}
}

func TestFetchForbidden(t *testing.T) {
	srv := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	})
	adapter := adapterFor(t, srv.URL, "aurora", nil)

	_, _, _, _, err := adapter.Fetch(context.Background(), sourceFor(t, "aurora"), sources.CacheState{})
	if kindOf(t, err) != httpfetch.Forbidden {
		t.Errorf("kind = %v, want forbidden (err = %v)", kindOf(t, err), err)
	}
}

func conditionalFeedHandler(t *testing.T, body []byte, etag, lastModified string, conditional *atomic.Int64) http.HandlerFunc {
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

func assertNotModifiedFeed(t *testing.T, etag, lastModified string) {
	t.Helper()
	body := fixture(t, "rss.xml")
	var conditional atomic.Int64
	srv := serve(t, conditionalFeedHandler(t, body, etag, lastModified, &conditional))
	adapter := adapterFor(t, srv.URL, "aurora", nil)
	source := sourceFor(t, "aurora")

	_, cache, _, _, err := adapter.Fetch(context.Background(), source, sources.CacheState{})
	if err != nil {
		t.Fatalf("first Fetch: %v", err)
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
			assertNotModifiedFeed(t, c.etag, c.lastModified)
		})
	}
}

func assertBodyHashCache(t *testing.T, cache sources.CacheState, feed, wantHash string) sources.PageCache {
	t.Helper()
	cached := cache.Pages[feed]
	if cached.ETag != nil || cached.LastModified != nil || cached.BodyHash == nil || *cached.BodyHash != wantHash {
		t.Fatalf("cache entry = %+v, want only the body hash", cached)
	}
	return cached
}

func assertBodyHashUpdated(t *testing.T, next sources.CacheState, feed, oldHash string) {
	t.Helper()
	changed := next.Pages[feed]
	if changed.BodyHash == nil || *changed.BodyHash == oldHash {
		t.Errorf("body hash = %v, want a new hash", changed.BodyHash)
	}
}

func TestFetchBodyHashFallback(t *testing.T) {
	var current atomic.Value
	current.Store(fixture(t, "rss.xml"))
	var validators atomic.Int64
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-None-Match") != "" || r.Header.Get("If-Modified-Since") != "" {
			validators.Add(1)
		}
		_, _ = w.Write(current.Load().([]byte))
	})
	adapter := adapterFor(t, srv.URL, "aurora", nil)
	source := sourceFor(t, "aurora")
	feed := feedURL(srv.URL, "aurora")

	postings, cache, notModified, _, err := adapter.Fetch(context.Background(), source, sources.CacheState{})
	if err != nil || notModified || len(postings) != 2 {
		t.Fatalf("first Fetch: postings = %d, notModified = %v, err = %v", len(postings), notModified, err)
	}
	cached := assertBodyHashCache(t, cache, feed, hashOf(fixture(t, "rss.xml")))

	postings, next, notModified, stats, err := adapter.Fetch(context.Background(), source, cache)
	if err != nil {
		t.Fatalf("second Fetch: %v", err)
	}
	if !notModified || postings != nil || !reflect.DeepEqual(next, cache) {
		t.Errorf("notModified = %v, postings = %+v, cache changed = %v", notModified, postings, !reflect.DeepEqual(next, cache))
	}
	if stats.Requests != 1 || stats.BytesIn != int64(len(fixture(t, "rss.xml"))) {
		t.Errorf("stats = %+v, want one full download", stats)
	}

	current.Store(fixture(t, "rss_identity.xml"))
	postings, next, notModified, _, err = adapter.Fetch(context.Background(), source, cache)
	if err != nil {
		t.Fatalf("third Fetch: %v", err)
	}
	if notModified || len(postings) != 4 {
		t.Errorf("notModified = %v, postings = %d, want a changed feed", notModified, len(postings))
	}
	assertBodyHashUpdated(t, next, feed, *cached.BodyHash)
	if validators.Load() != 0 {
		t.Errorf("server saw %d conditional requests without supplied validators", validators.Load())
	}
}

func TestFetchOversizedBody(t *testing.T) {
	srv := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("0123456789abcdef"))
		w.(http.Flusher).Flush()
		_, _ = w.Write([]byte("0123456789abcdef"))
	})
	adapter := adapterFor(t, srv.URL, "aurora", func(cfg *httpfetch.Config) {
		cfg.MaxBodyBytes = 16
	})
	cache := sentinelCache(feedURL(srv.URL, "aurora"))

	postings, next, notModified, stats, err := adapter.Fetch(context.Background(), sourceFor(t, "aurora"), cache)
	if kindOf(t, err) != httpfetch.TooLarge {
		t.Errorf("kind = %v, want too_large (err = %v)", kindOf(t, err), err)
	}
	if postings != nil || notModified || !reflect.DeepEqual(next, cache) {
		t.Errorf("postings = %+v, notModified = %v, cache = %+v", postings, notModified, next)
	}
	if stats.Requests != 1 || stats.BytesIn != 17 {
		t.Errorf("stats = %+v, want the bytes read before the cap", stats)
	}
}

func assertSequentialJobIDs(t *testing.T, postings []jobs.Posting, wantLen int) {
	t.Helper()
	if len(postings) != wantLen {
		t.Fatalf("postings = %d, want %d", len(postings), wantLen)
	}
	for i, posting := range postings {
		if posting.ExternalID != fmt.Sprintf("job-%04d", i) {
			t.Fatalf("posting %d has id %q", i, posting.ExternalID)
		}
	}
}

func assertItemCapCase(t *testing.T, count int, wantKind httpfetch.Kind, wantLen int) {
	t.Helper()
	body := feedWithItems(count)
	var hits atomic.Int64
	srv := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write(body)
	})
	adapter := adapterFor(t, srv.URL, "aurora", nil)
	cache := sentinelCache(feedURL(srv.URL, "aurora"))

	postings, next, notModified, stats, err := adapter.Fetch(context.Background(), sourceFor(t, "aurora"), cache)
	if wantKind == "" {
		if err != nil {
			t.Fatalf("Fetch: %v", err)
		}
		assertSequentialJobIDs(t, postings, wantLen)
		return
	}
	if kindOf(t, err) != wantKind {
		t.Errorf("kind = %v, want %v (err = %v)", kindOf(t, err), wantKind, err)
	}
	if postings != nil || notModified || !reflect.DeepEqual(next, cache) {
		t.Errorf("postings = %+v, notModified = %v, cache = %+v", postings, notModified, next)
	}
	if hits.Load() != 1 || stats.Requests != 1 || stats.BytesIn != int64(len(body)) {
		t.Errorf("hits = %d, stats = %+v, want one measured request", hits.Load(), stats)
	}
}

func TestFetchItemCap(t *testing.T) {
	for _, c := range []struct {
		name     string
		count    int
		wantKind httpfetch.Kind
		wantLen  int
	}{
		{"at the cap", 500, "", 500},
		{"above the cap", 501, httpfetch.TooLarge, 0},
		{"far above the cap", 5000, httpfetch.TooLarge, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			assertItemCapCase(t, c.count, c.wantKind, c.wantLen)
		})
	}
}

func TestFetchDuplicateIDs(t *testing.T) {
	for _, c := range []struct {
		name string
		body string
		want []jobs.Posting
	}{
		{
			name: "rss",
			body: `<rss version="2.0"><channel>` +
				`<item><guid>dup-1</guid><title>First</title></item>` +
				`<item><guid>dup-1</guid><title>Second</title></item>` +
				`<item><guid>dup-2</guid><title>Third</title></item>` +
				`</channel></rss>`,
			want: []jobs.Posting{
				{ExternalID: "dup-1", Title: sp("First")},
				{ExternalID: "dup-2", Title: sp("Third")},
			},
		},
		{
			name: "atom",
			body: `<feed>` +
				`<entry><id>dup-1</id><title>First</title></entry>` +
				`<entry><id>dup-1</id><title>Second</title></entry>` +
				`<entry><id>dup-2</id><title>Third</title></entry>` +
				`</feed>`,
			want: []jobs.Posting{
				{ExternalID: "dup-1", Title: sp("First")},
				{ExternalID: "dup-2", Title: sp("Third")},
			},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv := serve(t, func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(c.body))
			})
			adapter := adapterFor(t, srv.URL, "aurora", nil)

			postings, _, notModified, _, err := adapter.Fetch(context.Background(), sourceFor(t, "aurora"), sources.CacheState{})
			if err != nil {
				t.Fatalf("Fetch: %v", err)
			}
			if notModified {
				t.Error("notModified = true on a first fetch")
			}
			if !postingsEqual(postings, c.want) {
				t.Errorf("postings = %+v, want %+v", postings, c.want)
			}
		})
	}
}

func TestFetchInvalidSource(t *testing.T) {
	longToken := strings.Repeat("a", 65)
	for _, c := range []struct {
		name   string
		source sources.Source
	}{
		{"empty token", sources.Source{SourceID: "rss:", Provider: sources.RSS}},
		{"space in token", sources.Source{SourceID: "rss:bad token", Provider: sources.RSS, Token: "bad token"}},
		{"slash in token", sources.Source{SourceID: "rss:a/b", Provider: sources.RSS, Token: "a/b"}},
		{"token too long", sources.Source{SourceID: "rss:" + longToken, Provider: sources.RSS, Token: longToken}},
		{"id mismatch", sources.Source{SourceID: "rss:other", Provider: sources.RSS, Token: "aurora"}},
		{"uppercase id", sources.Source{SourceID: "rss:AURORA", Provider: sources.RSS, Token: "AURORA"}},
		{"wrong provider", sources.Source{SourceID: "lever:aurora", Provider: sources.Lever, Token: "aurora"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			var hits atomic.Int64
			srv := serve(t, func(w http.ResponseWriter, _ *http.Request) {
				hits.Add(1)
				_, _ = w.Write(fixture(t, "rss_empty.xml"))
			})
			adapter := adapterFor(t, srv.URL, "aurora", nil)
			cache := sentinelCache(feedURL(srv.URL, "aurora"))

			postings, next, notModified, stats, err := adapter.Fetch(context.Background(), c.source, cache)
			if kindOf(t, err) != httpfetch.Forbidden {
				t.Errorf("kind = %v, want forbidden (err = %v)", kindOf(t, err), err)
			}
			if hits.Load() != 0 || stats != (app.FetchStats{}) {
				t.Errorf("hits = %d, stats = %+v, want no request", hits.Load(), stats)
			}
			if postings != nil || notModified || !reflect.DeepEqual(next, cache) {
				t.Errorf("postings = %+v, notModified = %v, cache = %+v", postings, notModified, next)
			}
		})
	}
}

func TestFetchUppercaseToken(t *testing.T) {
	srv := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(fixture(t, "rss.xml"))
	})
	adapter := adapterFor(t, srv.URL, "aurora", nil)

	postings, _, _, _, err := adapter.Fetch(context.Background(), sourceFor(t, "AURORA"), sources.CacheState{})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(postings) != 2 {
		t.Errorf("postings = %d, want the registered feed for a mixed-case token", len(postings))
	}
}

func TestFetchCanceled(t *testing.T) {
	var hits atomic.Int64
	srv := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write(fixture(t, "rss_empty.xml"))
	})
	adapter := adapterFor(t, srv.URL, "aurora", nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cache := sentinelCache(feedURL(srv.URL, "aurora"))

	postings, next, notModified, stats, err := adapter.Fetch(ctx, sourceFor(t, "aurora"), cache)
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

func TestFetchTransientRetries(t *testing.T) {
	body := fixture(t, "rss.xml")
	var hits atomic.Int64
	srv := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		if hits.Add(1) == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = w.Write(body)
	})
	adapter := adapterFor(t, srv.URL, "aurora", nil)

	postings, _, _, stats, err := adapter.Fetch(context.Background(), sourceFor(t, "aurora"), sources.CacheState{})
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
