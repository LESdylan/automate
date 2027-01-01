package ashby

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/LESdylan/automate/internal/domain/jobs"
	"github.com/LESdylan/automate/internal/domain/sources"
	"github.com/LESdylan/automate/internal/infrastructure/mock"
	"github.com/LESdylan/automate/internal/infrastructure/providers/fetcherr"
	"github.com/LESdylan/automate/internal/infrastructure/providers/providertest"
	"github.com/LESdylan/automate/internal/infrastructure/providers/snapshot"
)

func mockBoard(t *testing.T) (*httptest.Server, *snapshot.Adapter, sources.Source) {
	t.Helper()
	srv := providertest.Serve(t, mock.New().ServeHTTP)
	source := sources.Source{SourceID: "ashby:orbit", CompanyID: "co-orbit", Provider: sources.Ashby, Token: "orbit"}
	return srv, New(providertest.Client(t, srv.URL, nil), srv.URL), source
}

func mockControl(t *testing.T, srv *httptest.Server, method, path, body string) {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), method, srv.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatalf("control request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("control call: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("%s %s: status %d", method, path, resp.StatusCode)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
}

func orbitPostings() []jobs.Posting {
	description := "Build navigation tools for Orbit Workshop."
	compensation := json.RawMessage(`{"SalaryMin":"70000","SalaryMax":"95000","Currency":"EUR","SalaryPeriod":"yearly"}`)
	return []jobs.Posting{
		{
			ExternalID:     "1",
			Title:          new("Junior Backend Engineer"),
			ListingURL:     new("https://orbit.example/jobs/orbit/1"),
			ApplyURL:       new("https://orbit.example/jobs/orbit/1/apply"),
			Description:    new(description),
			Locations:      &[]string{"Remote", "Lyon, France"},
			Remote:         new(true),
			Listed:         new(true),
			WorkplaceType:  new("Remote"),
			EmploymentType: new("FullTime"),
			Department:     new("Engineering"),
			Compensation:   compensation,
		},
		{
			ExternalID:     "2",
			Title:          new("Platform Engineer"),
			ListingURL:     new("https://orbit.example/jobs/orbit/2"),
			ApplyURL:       new("https://orbit.example/jobs/orbit/2/apply"),
			Description:    new(description),
			Locations:      &[]string{"Remote", "Lyon, France"},
			Remote:         new(true),
			Listed:         new(true),
			WorkplaceType:  new("Remote"),
			EmploymentType: new("FullTime"),
			Department:     new("Engineering"),
			Compensation:   compensation,
		},
	}
}

func TestMockBoardAgreement(t *testing.T) {
	srv, a, source := mockBoard(t)
	postings, cache, notModified, stats, err := a.Fetch(context.Background(), source, sources.CacheState{})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if want := orbitPostings(); !reflect.DeepEqual(postings, want) {
		t.Errorf("postings =\n%+v\nwant\n%+v", postings, want)
	}
	if notModified {
		t.Error("notModified = true on the first fetch")
	}
	if stats.Requests != 1 || stats.BytesIn == 0 {
		t.Errorf("stats = %+v, want one request with a measured body", stats)
	}
	page := cache.Pages[pageKey(srv.URL, "orbit")]
	if page.ETag == nil || *page.ETag == "" {
		t.Fatalf("page = %+v, want the mock validator stored", page)
	}

	again, next, notModified, _, err := a.Fetch(context.Background(), source, cache)
	if err != nil {
		t.Fatalf("conditional Fetch: %v", err)
	}
	if !notModified || again != nil {
		t.Errorf("notModified = %v, postings = %+v; want true and none", notModified, again)
	}
	if !reflect.DeepEqual(next, cache) {
		t.Errorf("cache = %+v, want the unchanged state %+v", next, cache)
	}
}

func TestMockIdentityAndVisibility(t *testing.T) {
	srv, a, source := mockBoard(t)
	mockControl(t, srv, http.MethodPut, "/_mock/jobs/ashby/orbit/1", `{"id":"orbit-job-1"}`)
	mockControl(t, srv, http.MethodPut, "/_mock/jobs/ashby/orbit/2", `{"isListed":false}`)
	postings, _, notModified, _, err := a.Fetch(context.Background(), source, sources.CacheState{})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if notModified {
		t.Error("notModified = true after a board change")
	}
	want := orbitPostings()[:1]
	want[0].ExternalID = "orbit-job-1"
	if !reflect.DeepEqual(postings, want) {
		t.Errorf("postings = %+v, want %+v", postings, want)
	}
}

func TestMockMissingBoard(t *testing.T) {
	_, a, source := mockBoard(t)
	source.Token, source.SourceID = "absent", "ashby:absent"
	postings, next, notModified, _, err := a.Fetch(context.Background(), source, sources.CacheState{})
	if err == nil {
		t.Fatal("Fetch accepted an unknown board")
	}
	if kind := string(classification(t, err).Kind); kind != "not_found" {
		t.Errorf("kind = %q, want not_found", kind)
	}
	if postings != nil || notModified || len(next.Pages) != 0 {
		t.Errorf("postings = %+v, notModified = %v, cache = %+v; want none, false, empty", postings, notModified, next)
	}
}

func TestMockRateLimit(t *testing.T) {
	srv, a, source := mockBoard(t)
	mockControl(t, srv, http.MethodPost, "/_mock/failures", `{"path":"/posting-api/job-board/orbit","status":429,"retry_after":"9"}`)
	_, _, _, _, err := a.Fetch(context.Background(), source, sources.CacheState{})
	if err == nil {
		t.Fatal("Fetch accepted a rate limited board")
	}
	failure := classification(t, err)
	if string(failure.Kind) != "rate_limited" {
		t.Errorf("kind = %q, want rate_limited", string(failure.Kind))
	}
	if got := fetcherr.RetryAfter(err); got != 9*time.Second {
		t.Errorf("cooldown = %v, want nine seconds", got)
	}
	if got := transportError(t, err).RetryAfter; got != 9*time.Second {
		t.Errorf("Retry-After = %v, want 9s", got)
	}
}

func TestMockOversizedBoard(t *testing.T) {
	srv, a, source := mockBoard(t)
	mockControl(t, srv, http.MethodPost, "/_mock/failures", `{"path":"/posting-api/job-board/orbit","oversized":true}`)
	postings, _, notModified, _, err := a.Fetch(context.Background(), source, sources.CacheState{})
	if err == nil {
		t.Fatal("Fetch accepted an oversized board")
	}
	if kind := string(classification(t, err).Kind); kind != "too_large" {
		t.Errorf("kind = %q, want too_large", kind)
	}
	if postings != nil || notModified {
		t.Errorf("postings = %+v, notModified = %v; want none and false", postings, notModified)
	}
}
