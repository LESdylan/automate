package runtime

import (
	"bytes"
	"crypto/rand"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/LESdylan/automate/internal/config"
	"github.com/LESdylan/automate/internal/domain/sources"
	"github.com/LESdylan/automate/internal/infrastructure/httpfetch"
	"github.com/LESdylan/automate/internal/infrastructure/mock"
)

func TestPostgresDSNNotInError(t *testing.T) {
	const sentinel = "sentinel-dsn-9f3a7c"
	c := config.Default()
	c.Storage.Driver = "postgres"
	c.Storage.DSN = sentinel
	_, err := New(t.Context(), c, slog.New(slog.DiscardHandler))
	if err == nil {
		t.Fatal("expected the invalid DSN to fail startup")
	}
	if strings.Contains(err.Error(), sentinel) {
		t.Fatalf("error leaks the dsn: %v", err)
	}
}

func TestProviderRegistration(t *testing.T) {
	for _, tc := range []struct {
		name    string
		feeds   map[string]string
		wantRSS bool
	}{
		{"no feeds", nil, false},
		{"feeds", map[string]string{"orbit": "https://example.com/feed.xml"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := config.Default()
			c.Providers.Feeds = tc.feeds
			providers, err := buildProviders(c, nil)
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := providers[sources.RSS]; ok != tc.wantRSS {
				t.Fatalf("rss registered = %v, want %v", ok, tc.wantRSS)
			}
			if tc.wantRSS && !slices.Contains(providerHosts(c), "example.com") {
				t.Fatalf("feed host not allowed: %v", providerHosts(c))
			}
		})
	}
}

func TestRSSSeedValidation(t *testing.T) {
	for _, tc := range []struct {
		name  string
		feeds map[string]string
		ok    bool
	}{
		{"unregistered", nil, false},
		{"registered", map[string]string{"orbit": "https://example.com/feed.xml"}, true},
		{"case mismatch registered", map[string]string{"Orbit": "https://example.com/feed.xml"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := config.Default()
			c.Providers.Feeds = tc.feeds
			c.Discovery.Seeds = []config.SourceSeed{{Provider: "rss", Token: "orbit", CompanyName: "Orbit Workshop"}}
			r, err := New(t.Context(), c, slog.New(slog.DiscardHandler))
			if (err == nil) != tc.ok {
				t.Fatal(err)
			}
			if r != nil {
				_ = r.Close()
			}
		})
	}
}

func TestCandidateProfileUpdate(t *testing.T) {
	drivers := map[string]func(*testing.T) config.Config{
		"sqlite": func(t *testing.T) config.Config {
			c := config.Default()
			c.Storage.Driver, c.Storage.Path = "sqlite", filepath.Join(t.TempDir(), "jobradar.db")
			return c
		},
	}
	if os.Getenv("DYNAMODB_ENDPOINT") != "" {
		drivers["dynamodb"] = dynamoConfig
	}
	if dsn := os.Getenv("POSTGRES_DSN"); dsn != "" {
		drivers["postgres"] = func(*testing.T) config.Config {
			c := config.Default()
			c.Storage.Driver, c.Storage.DSN = "postgres", dsn
			return c
		}
	}
	for name, configure := range drivers {
		t.Run(name, func(t *testing.T) { candidateProfileUpdate(t, configure(t)) })
	}
}

func candidateProfileUpdate(t *testing.T, c config.Config) {
	user := "u" + strings.ToLower(rand.Text())
	c.Candidate.UserID = user
	c.Candidate.TelegramUserID = strconv.FormatInt(time.Now().UnixNano(), 10)
	c.Candidate.Enabled = true
	c.Candidate.AcceptedSeniorityLevels = []string{"junior"}
	c.Candidate.Titles, c.Candidate.RemoteEligibility = []string{}, []string{}
	c.Candidate.ExcludedCompanyIDs, c.Candidate.ExcludedTitleKeywords = []string{}, []string{}
	c.Candidate.SkillAliases = map[string][]string{}
	first := openRuntime(t, c)
	assertCandidateVersions(t, first, user, 1, "seed")
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	unchanged := openRuntime(t, c)
	assertCandidateVersions(t, unchanged, user, 1, "unchanged block rewrote")
	if err := unchanged.Close(); err != nil {
		t.Fatal(err)
	}
	c.Candidate.Skills = []string{"Go"}
	c.Candidate.AcceptsRelocation = true
	changed := openRuntime(t, c)
	t.Cleanup(func() { _ = changed.Close() })
	assertCandidateVersions(t, changed, user, 2, "changed block")
	assertUpdatedCandidate(t, changed, user)
}

func openRuntime(t *testing.T, c config.Config) *Runtime {
	t.Helper()
	r, err := New(t.Context(), c, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func assertCandidateVersions(t *testing.T, r *Runtime, user string, want int64, label string) {
	t.Helper()
	profile, err := r.matches.GetProfile(t.Context(), user)
	if err != nil {
		t.Fatal(err)
	}
	prefs, err := r.matches.GetPreferences(t.Context(), user)
	if err != nil {
		t.Fatal(err)
	}
	if profile.Version != want || prefs.Version != want {
		t.Fatalf("%s versions = %d, %d, want %d, %d", label, profile.Version, prefs.Version, want, want)
	}
}

func assertUpdatedCandidate(t *testing.T, r *Runtime, user string) {
	t.Helper()
	profile, err := r.matches.GetProfile(t.Context(), user)
	if err != nil || profile.Skills == nil || (*profile.Skills)[0] != "Go" {
		t.Fatalf("profile not updated: %+v %v", profile, err)
	}
	prefs, err := r.matches.GetPreferences(t.Context(), user)
	if err != nil || !prefs.AcceptsRelocation {
		t.Fatalf("preferences not updated: %+v %v", prefs, err)
	}
}

func TestRSSBaselineAndNotification(t *testing.T) {
	srv := httptest.NewServer(mock.New())
	defer srv.Close()
	c := telegramConfig(t, srv.URL)
	c.Providers.Feeds = map[string]string{"orbit": srv.URL + "/feeds/orbit.xml"}
	c.Discovery.Seeds = []config.SourceSeed{{Provider: "rss", Token: "orbit", CompanyName: "Orbit Workshop", Priority: "high"}}
	r, err := New(t.Context(), c, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	if report, err := r.Run(t.Context()); err != nil || report.Outcome != "completed" {
		t.Fatal(report, err)
	}
	source, err := r.sources.GetSource(t.Context(), "rss:orbit")
	if err != nil || !source.BaselineComplete {
		t.Fatalf("baseline: %+v %v", source, err)
	}
	page, err := r.jobs.ListMemberships(t.Context(), "rss:orbit", 10, "")
	if err != nil || len(page.Items) != 2 {
		t.Fatalf("baseline items not recorded: %+v %v", page.Items, err)
	}
	if got := len(mockSentMessages(t, srv.URL)); got != 0 {
		t.Fatalf("the silent baseline sent %d messages", got)
	}
	publishMockJob(t, srv.URL, "greenhouse", "orbit", "3")
	redueSource(t, r, "rss:orbit")
	if report, err := r.Run(t.Context()); err != nil || report.Outcome != "completed" {
		t.Fatal(report, err)
	}
	messages := mockSentMessages(t, srv.URL)
	if len(messages) != 1 {
		t.Fatalf("messages = %d, want exactly one: %+v", len(messages), messages)
	}
}

func TestClockRefusalNamesReset(t *testing.T) {
	var logs bytes.Buffer
	c := config.Default()
	c.Governor.MaxClockAdvance = "30ms"
	r, err := New(t.Context(), c, slog.New(slog.NewJSONHandler(&logs, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	if _, err := r.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	time.Sleep(45 * time.Millisecond)
	logs.Reset()
	if _, err := r.Run(t.Context()); err == nil {
		t.Fatal("expected the governor to refuse the clock reading")
	}
	if !strings.Contains(logs.String(), "admin reset-clock") || !strings.Contains(logs.String(), "refused") {
		t.Fatalf("tick log does not name the remedy: %s", logs.String())
	}
}

func TestPlacePhotosWiring(t *testing.T) {
	for _, tc := range []struct {
		name        string
		placePhotos bool
		wantHost    bool
	}{
		{"enabled", true, true},
		{"disabled", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := config.Default()
			c.Telegram.PlacePhotos = tc.placePhotos
			if got := slices.Contains(providerHosts(c), "en.wikipedia.org"); got != tc.wantHost {
				t.Fatalf("en.wikipedia.org in providerHosts = %v, want %v", got, tc.wantHost)
			}
		})
	}
}

func TestFetchClientIdentifiesItself(t *testing.T) {
	var seen atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { seen.Store(r.UserAgent()) }))
	defer srv.Close()
	for name, configured := range map[string]string{
		"default":    config.Default().Providers.UserAgent,
		"configured": "example-bot/1.0 (https://example.org/contact)",
	} {
		t.Run(name, func(t *testing.T) {
			c := config.Default()
			c.Providers.Greenhouse, c.Providers.AllowPrivateNetworks, c.Providers.UserAgent = srv.URL, true, configured
			client, err := buildFetchClient(c)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := client.Get(t.Context(), httpfetch.Request{URL: srv.URL + "/boards"}); err != nil {
				t.Fatal(err)
			}
			got, _ := seen.Load().(string)
			if got != configured || got == "" || strings.HasPrefix(got, "Go-http-client") {
				t.Errorf("User-Agent = %q, want %q", got, configured)
			}
		})
	}
}
