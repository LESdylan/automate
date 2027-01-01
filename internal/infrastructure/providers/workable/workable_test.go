package workable

import (
	"context"
	"embed"
	"net/http"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/domain/jobs"
	"github.com/LESdylan/automate/internal/domain/sources"
	"github.com/LESdylan/automate/internal/infrastructure/httpfetch"
	"github.com/LESdylan/automate/internal/infrastructure/providers/fetcherr"
	"github.com/LESdylan/automate/internal/infrastructure/providers/providertest"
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

func TestDecodeBoard(t *testing.T) {
	postings, err := decode(fixture(t, "board.json"))
	if err != nil {
		t.Fatalf("decode: %v", err)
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
}

func TestDecodeEmptyAndMalformed(t *testing.T) {
	empty, err := decode(fixture(t, "empty.json"))
	if err != nil {
		t.Fatalf("decode empty.json: %v", err)
	}
	if len(empty) != 0 {
		t.Errorf("empty postings = %+v, want none", empty)
	}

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
			if _, err := decode([]byte(c.body)); err == nil || fetcherr.KindOf(err) != httpfetch.Malformed {
				t.Errorf("err = %v, want malformed", err)
			}
		})
	}
}

func TestFetchEndToEnd(t *testing.T) {
	body := fixture(t, "board.json")
	var mu sync.Mutex
	var method, path, query string
	srv := providertest.Serve(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		method, path, query = r.Method, r.URL.Path, r.URL.RawQuery
		mu.Unlock()
		_, _ = w.Write(body)
	})
	a := New(providertest.Client(t, srv.URL, nil), srv.URL)
	source := sources.Source{
		SourceID:  "workable:exampleco",
		CompanyID: "co-example",
		Provider:  sources.Workable,
		Token:     "ExampleCo",
	}

	postings, first, notModified, _, err := a.Fetch(context.Background(), source, sources.CacheState{})
	if err != nil {
		t.Fatalf("first Fetch: %v", err)
	}
	if notModified || len(postings) != 2 {
		t.Fatalf("notModified = %v, postings = %d; want false and 2", notModified, len(postings))
	}

	mu.Lock()
	if method != http.MethodGet || path != "/api/v1/widget/accounts/ExampleCo" || query != "details=true" {
		t.Errorf("request = %s %s?%s, want GET /api/v1/widget/accounts/ExampleCo?details=true", method, path, query)
	}
	mu.Unlock()

	again, second, notModified, _, err := a.Fetch(context.Background(), source, first)
	if err != nil {
		t.Fatalf("second Fetch: %v", err)
	}
	if !notModified || again != nil {
		t.Errorf("notModified = %v, postings = %+v; want true and nil", notModified, again)
	}
	if !reflect.DeepEqual(second, first) {
		t.Errorf("cache = %+v, want unchanged %+v", second, first)
	}
}
