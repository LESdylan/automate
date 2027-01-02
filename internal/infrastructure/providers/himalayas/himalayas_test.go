package himalayas

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/domain/jobs"
	"github.com/LESdylan/automate/internal/domain/sources"
	"github.com/LESdylan/automate/internal/infrastructure/httpfetch"
	"github.com/LESdylan/automate/internal/infrastructure/providers/fetcherr"
)

var _ application.Provider = New(nil, "", nil)

func testClient(t *testing.T) *httpfetch.Client {
	t.Helper()
	client, err := httpfetch.New(httpfetch.Config{
		AllowedHosts:         []string{"127.0.0.1", "localhost"},
		AllowPrivateNetworks: true,
		PerHostRate:          1000,
		PerHostBurst:         1000,
	}, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func testSource() sources.Source {
	return sources.Source{
		SourceID:    "himalayas:search",
		CompanyID:   "co-search",
		CompanyName: "Himalayas",
		Provider:    sources.Himalayas,
		Token:       "search",
	}
}

func TestNewBaseURL(t *testing.T) {
	for _, tc := range []struct {
		name, base, want string
	}{
		{"empty means production", "", "https://himalayas.app"},
		{"configured base", "https://himalayas.example.test", "https://himalayas.example.test"},
		{"trailing slash", "https://himalayas.example.test/", "https://himalayas.example.test"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := New(nil, tc.base, nil).BaseURL(); got != tc.want {
				t.Errorf("baseURL = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestQueryConstruction(t *testing.T) {
	for _, tc := range []struct {
		name        string
		keys        Keys
		wantQueries []url.Values
	}{
		{
			name: "no titles makes no requests",
			keys: Keys{Countries: []string{"Spain"}, Levels: []jobs.Seniority{jobs.Entry}},
		},
		{
			name: "titles outer countries inner",
			keys: Keys{
				Titles:    []string{"Go Engineer", "Backend Developer"},
				Countries: []string{"Spain", "FR"},
			},
			wantQueries: []url.Values{
				{"q": {"Go Engineer"}, "country": {"Spain"}, "sort": {"recent"}},
				{"q": {"Go Engineer"}, "country": {"FR"}, "sort": {"recent"}},
				{"q": {"Backend Developer"}, "country": {"Spain"}, "sort": {"recent"}},
				{"q": {"Backend Developer"}, "country": {"FR"}, "sort": {"recent"}},
			},
		},
		{
			name: "no countries omits country parameter",
			keys: Keys{
				Titles: []string{"Platform Engineer"},
				Levels: []jobs.Seniority{jobs.Senior},
			},
			wantQueries: []url.Values{
				{"q": {"Platform Engineer"}, "seniority": {"Senior"}, "sort": {"recent"}},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var got []url.Values
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				got = append(got, r.URL.Query())
				mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"jobs":[]}`))
			}))
			defer srv.Close()

			adapter := New(testClient(t), srv.URL, func(context.Context) (Keys, error) {
				return tc.keys, nil
			})
			_, _, _, _, err := adapter.Fetch(t.Context(), testSource(), sources.CacheState{})
			if err != nil {
				t.Fatalf("Fetch: %v", err)
			}
			if len(got) != len(tc.wantQueries) {
				t.Fatalf("requests = %d, want %d (%v)", len(got), len(tc.wantQueries), got)
			}
			for i := range got {
				if !reflect.DeepEqual(got[i], tc.wantQueries[i]) {
					t.Errorf("query[%d] = %v, want %v", i, got[i], tc.wantQueries[i])
				}
			}
		})
	}
}

func TestLevelMapping(t *testing.T) {
	for _, tc := range []struct {
		name   string
		levels []jobs.Seniority
		want   string
	}{
		{name: "empty", levels: nil, want: ""},
		{name: "entry group", levels: []jobs.Seniority{jobs.Intern, jobs.Entry, jobs.Junior, jobs.Associate}, want: "Entry-level"},
		{name: "mid", levels: []jobs.Seniority{jobs.Mid}, want: "Mid-level"},
		{name: "senior group", levels: []jobs.Seniority{jobs.Senior, jobs.Lead, jobs.Staff, jobs.Principal}, want: "Senior"},
		{name: "manager director executive", levels: []jobs.Seniority{jobs.Executive, jobs.Director, jobs.Manager}, want: "Manager,Director,Executive"},
		{name: "api order and deduplicated", levels: []jobs.Seniority{jobs.Executive, jobs.Principal, jobs.Junior, jobs.Mid, jobs.Intern, jobs.Director, jobs.Manager, jobs.Staff}, want: "Entry-level,Mid-level,Senior,Manager,Director,Executive"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := mapSeniority(tc.levels); got != tc.want {
				t.Errorf("mapSeniority(%v) = %q, want %q", tc.levels, got, tc.want)
			}
		})
	}
}

func TestRequestCap(t *testing.T) {
	var count int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		count++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jobs":[]}`))
	}))
	defer srv.Close()

	adapter := New(testClient(t), srv.URL, func(context.Context) (Keys, error) {
		return Keys{
			Titles:    []string{"One", "Two", "Three"},
			Countries: []string{"ES", "FR", "DE", "PT"},
		}, nil
	})
	_, _, _, stats, err := adapter.Fetch(t.Context(), testSource(), sources.CacheState{})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if count != 8 || stats.Requests != 8 {
		t.Fatalf("requests = (count=%d, stats=%d), want 8", count, stats.Requests)
	}
}

func TestDeduplicateSortAndFields(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		q := r.URL.Query().Get("q")
		var payload []wireJob
		switch q {
		case "First":
			payload = []wireJob{
				{
					Title:                "Senior Go Engineer",
					CompanyName:          "Northwind Labs",
					CompanySlug:          "northwind-labs",
					EmploymentType:       "Full Time",
					LocationRestrictions: []string{"Spain"},
					Description:          "<p>Build distributed systems.</p>",
					PubDate:              1700000000,
					ApplicationLink:      "https://northwind.example/apply?source=himalayas",
					GUID:                 "https://himalayas.app/companies/northwind-labs/jobs/senior-go-engineer",
				},
				{
					Title:                "Platform Engineer",
					CompanyName:          "Alder Systems",
					CompanySlug:          "alder-systems",
					EmploymentType:       "Contractor",
					LocationRestrictions: []string{"Germany"},
					Description:          "<p>Run clusters.</p>",
					PubDate:              1700000100,
					ApplicationLink:      "https://alder.example/apply",
					GUID:                 "https://himalayas.app/companies/alder-systems/jobs/platform-engineer",
				},
			}
		case "Second":
			payload = []wireJob{
				{
					Title:           "Senior Go Engineer",
					CompanyName:     "Northwind Labs",
					CompanySlug:     "northwind-labs",
					ApplicationLink: "https://northwind.example/apply?source=himalayas",
					GUID:            "https://himalayas.app/companies/northwind-labs/jobs/senior-go-engineer",
				},
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jobs": payload, "updatedAt": 12345})
	}))
	defer srv.Close()

	adapter := New(testClient(t), srv.URL, func(context.Context) (Keys, error) {
		return Keys{Titles: []string{"First", "Second"}}, nil
	})
	postings, _, notModified, _, err := adapter.Fetch(t.Context(), testSource(), sources.CacheState{})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if notModified {
		t.Fatal("expected notModified=false")
	}
	if len(postings) != 2 {
		t.Fatalf("len(postings) = %d, want 2", len(postings))
	}
	if postings[0].ExternalID != "alder-systems/platform-engineer" || postings[1].ExternalID != "northwind-labs/senior-go-engineer" {
		t.Fatalf("order = [%s, %s]", postings[0].ExternalID, postings[1].ExternalID)
	}
	got := postings[1]
	wantPub := time.Unix(1700000000, 0).UTC()
	if *got.Title != "Senior Go Engineer" ||
		*got.Company != "Northwind Labs" ||
		*got.CompanySlug != "northwind-labs" ||
		*got.ApplyURL != "https://northwind.example/apply?source=himalayas" ||
		*got.ListingURL != "https://himalayas.app/companies/northwind-labs/jobs/senior-go-engineer" ||
		!*got.Remote ||
		*got.EmploymentType != "Full Time" ||
		!got.PublishedAt.Equal(wantPub) ||
		!reflect.DeepEqual(*got.Locations, []string{"Spain"}) {
		t.Fatalf("mapped posting = %+v", got)
	}
}

func TestLongRestrictionListAndSkippedJobs(t *testing.T) {
	manyCountries := []string{"US", "CA", "GB", "DE", "FR", "ES", "IT", "NL", "SE", "NO", "DK"}
	for _, tc := range []struct {
		name      string
		countries []string
		wantLocs  *[]string
	}{
		{name: "more than 10 with country uses request country", countries: []string{"Spain"}, wantLocs: &[]string{"Spain"}},
		{name: "more than 10 without country is nil", countries: nil, wantLocs: nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				payload := []wireJob{
					{
						Title:                "Valid Job",
						CompanyName:          "Boreal Cloud",
						CompanySlug:          "boreal-cloud",
						LocationRestrictions: manyCountries,
						ApplicationLink:      "https://boreal.example/apply",
						GUID:                 "https://himalayas.app/companies/boreal-cloud/jobs/valid-job",
					},
					{
						Title:           "Wrong Host GUID",
						CompanyName:     "Boreal Cloud",
						CompanySlug:     "boreal-cloud",
						ApplicationLink: "https://boreal.example/apply",
						GUID:            "https://other.example/companies/boreal-cloud/jobs/wrong",
					},
					{
						Title:           "Non-HTTPS Apply",
						CompanyName:     "Boreal Cloud",
						CompanySlug:     "boreal-cloud",
						ApplicationLink: "http://boreal.example/apply",
						GUID:            "https://himalayas.app/companies/boreal-cloud/jobs/http-apply",
					},
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"jobs": payload})
			}))
			defer srv.Close()

			adapter := New(testClient(t), srv.URL, func(context.Context) (Keys, error) {
				return Keys{Titles: []string{"Go"}, Countries: tc.countries}, nil
			})
			postings, _, _, _, err := adapter.Fetch(t.Context(), testSource(), sources.CacheState{})
			if err != nil {
				t.Fatalf("Fetch: %v", err)
			}
			if len(postings) != 1 {
				t.Fatalf("len(postings) = %d, want 1", len(postings))
			}
			if !reflect.DeepEqual(postings[0].Locations, tc.wantLocs) {
				t.Fatalf("Locations = %v, want %v", postings[0].Locations, tc.wantLocs)
			}
		})
	}
}

func TestSecondRequestFailureFailsFetch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("q") == "Second" {
			http.Error(w, "upstream error", http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jobs": []wireJob{{
				Title:           "First Job",
				CompanyName:     "Northwind Labs",
				CompanySlug:     "northwind-labs",
				ApplicationLink: "https://northwind.example/apply",
				GUID:            "https://himalayas.app/companies/northwind-labs/jobs/first",
			}},
		})
	}))
	defer srv.Close()

	adapter := New(testClient(t), srv.URL, func(context.Context) (Keys, error) {
		return Keys{Titles: []string{"First", "Second"}}, nil
	})
	postings, _, _, _, err := adapter.Fetch(t.Context(), testSource(), sources.CacheState{})
	if err == nil {
		t.Fatal("expected error when second request fails")
	}
	if fetcherr.KindOf(err) != httpfetch.Transient {
		t.Fatalf("err = %v (kind=%q), want %q", err, fetcherr.KindOf(err), httpfetch.Transient)
	}
	if len(postings) != 0 {
		t.Fatalf("postings = %d, want 0 on failed fetch", len(postings))
	}
}

func TestUnchangedResultIsNotModified(t *testing.T) {
	var updatedAt int64 = 100
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"updatedAt": updatedAt,
			"jobs": []wireJob{{
				Title:           "Go Engineer",
				CompanyName:     "Northwind Labs",
				CompanySlug:     "northwind-labs",
				ApplicationLink: "https://northwind.example/apply",
				GUID:            "https://himalayas.app/companies/northwind-labs/jobs/go",
			}},
		})
	}))
	defer srv.Close()

	adapter := New(testClient(t), srv.URL, func(context.Context) (Keys, error) {
		return Keys{Titles: []string{"Go"}}, nil
	})
	postings, next, notModified, _, err := adapter.Fetch(t.Context(), testSource(), sources.CacheState{})
	if err != nil || notModified || len(postings) != 1 || next.SnapshotHash == nil {
		t.Fatalf("first fetch = (len=%d, notMod=%v, hash=%v, err=%v)", len(postings), notModified, next.SnapshotHash, err)
	}

	updatedAt = 200
	postings2, _, notModified2, _, err := adapter.Fetch(t.Context(), testSource(), next)
	if err != nil {
		t.Fatalf("second fetch: %v", err)
	}
	if !notModified2 || len(postings2) != 0 {
		t.Fatalf("second fetch = (len=%d, notMod=%v), want (0, true)", len(postings2), notModified2)
	}
}
