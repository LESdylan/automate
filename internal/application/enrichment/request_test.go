package enrichment

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/univers42/jobRadar42/internal/domain/candidates"
	"github.com/univers42/jobRadar42/internal/domain/jobs"
	"github.com/univers42/jobRadar42/internal/domain/matching"
)

func ptr[T any](v T) *T { return &v }

type fullProfile struct {
	name      string
	email     string
	phone     string
	address   string
	cv        string
	employers []string
	profile   candidates.CandidateProfile
	prefs     candidates.UserPreferences
}

func sampleProfile() fullProfile {
	return fullProfile{
		name:      "Alex Example",
		email:     "alex.example@mail.invalid",
		phone:     "+33600000000",
		address:   "12 Example Street, Paris",
		cv:        "curriculum vitae: alex example, ten years at Initech",
		employers: []string{"Initech", "Globex"},
		profile: candidates.CandidateProfile{
			UserID:          "user-1",
			Skills:          ptr([]string{"go", "kubernetes"}),
			Seniority:       ptr("mid"),
			Languages:       ptr([]string{"en", "fr"}),
			Countries:       ptr([]string{"fr"}),
			ExperienceYears: ptr(6.0),
			Version:         7,
		},
		prefs: candidates.UserPreferences{
			UserID:         "user-1",
			RemotePolicies: ptr([]string{"remote", "hybrid"}),
			Locations:      ptr([]string{"paris"}),
			Version:        3,
		},
	}
}

func sampleJob(excerpt string) jobs.Job {
	return jobs.Job{
		JobID:       "0123456789abcdef",
		CompanyID:   "co-1",
		CompanyName: "Orbit Workshop",
		Title:       ptr("Backend Engineer"),
		Excerpt:     ptr(excerpt),
		ContentHash: "content-hash",
	}
}

func TestRequestPrivacy(t *testing.T) {
	full := sampleProfile()
	match := baseMatch(65, false, map[matching.Dimension]candidates.Result{matching.Skills: candidates.Compatible})
	req := NewRequest(DefaultConfig(), full.profile, full.prefs, sampleJob("build services in go"), match)
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	personal := append([]string{full.name, full.email, full.phone, full.address, full.cv, full.profile.UserID}, full.employers...)
	for _, secret := range personal {
		if strings.Contains(string(raw), secret) {
			t.Errorf("request carries personal value %q: %s", secret, raw)
		}
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		t.Fatalf("decode: %v", err)
	}
	assertKeys(t, top, []string{"job_id", "content_hash", "profile_version", "title", "company", "excerpt", "match", "candidate"})
	var candidate map[string]json.RawMessage
	if err := json.Unmarshal(top["candidate"], &candidate); err != nil {
		t.Fatalf("decode candidate: %v", err)
	}
	assertKeys(t, candidate, []string{"skills", "seniority", "languages", "remote_preference"})
	var summary map[string]json.RawMessage
	if err := json.Unmarshal(top["match"], &summary); err != nil {
		t.Fatalf("decode match: %v", err)
	}
	assertKeys(t, summary, []string{"score", "verdicts", "unknown"})
}

func TestRequestContent(t *testing.T) {
	full := sampleProfile()
	match := baseMatch(65, false, map[matching.Dimension]candidates.Result{matching.Skills: candidates.Compatible})
	req := NewRequest(DefaultConfig(), full.profile, full.prefs, sampleJob("build services in go"), match)
	if req.JobID != "0123456789abcdef" || req.ContentHash != "content-hash" || req.ProfileVersion != 7 {
		t.Fatalf("identity = %+v", req)
	}
	if req.Title != "Backend Engineer" || req.Company != "Orbit Workshop" || req.Excerpt != "build services in go" {
		t.Fatalf("posting = %+v", req)
	}
	if req.Match.Score != 65 || len(req.Match.Verdicts) != len(allDimensions()) {
		t.Fatalf("match summary = %+v", req.Match)
	}
	want := []matching.Dimension{matching.Category, matching.Seniority, matching.EmploymentType, matching.Geography, matching.Experience, matching.Languages}
	if !slices.Equal(req.Match.Unknown, want) {
		t.Fatalf("unknown = %v, want %v", req.Match.Unknown, want)
	}
	if !slices.Equal(req.Candidate.Skills, []string{"go", "kubernetes"}) || req.Candidate.Seniority != "mid" {
		t.Fatalf("candidate = %+v", req.Candidate)
	}
	if !slices.Equal(req.Candidate.Languages, []string{"en", "fr"}) || !slices.Equal(req.Candidate.RemotePreference, []string{"remote", "hybrid"}) {
		t.Fatalf("candidate = %+v", req.Candidate)
	}
}

func TestRequestExcerptBound(t *testing.T) {
	full := sampleProfile()
	for _, tc := range []struct {
		name    string
		excerpt string
		limit   int
		want    int
	}{
		{"short", "go", 1024, 2},
		{"long", strings.Repeat("a", 5000), 1024, 1024},
		{"configured", strings.Repeat("a", 5000), 64, 64},
		{"multibyte", strings.Repeat("é", 2000), 65, 64},
		{"empty", "", 1024, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := DefaultConfig()
			cfg.MaxExcerptBytes = tc.limit
			req := NewRequest(cfg, full.profile, full.prefs, sampleJob(tc.excerpt), matching.Result{})
			if len(req.Excerpt) != tc.want {
				t.Fatalf("excerpt length = %d, want %d", len(req.Excerpt), tc.want)
			}
			if !utf8.ValidString(req.Excerpt) {
				t.Fatal("excerpt is not valid UTF-8")
			}
		})
	}
}

func TestRequestDoesNotAliasProfile(t *testing.T) {
	full := sampleProfile()
	req := NewRequest(DefaultConfig(), full.profile, full.prefs, sampleJob("go"), matching.Result{})
	req.Candidate.Skills[0] = "changed"
	req.Candidate.Languages[0] = "changed"
	req.Candidate.RemotePreference[0] = "changed"
	if (*full.profile.Skills)[0] != "go" || (*full.profile.Languages)[0] != "en" || (*full.prefs.RemotePolicies)[0] != "remote" {
		t.Fatal("request aliases the stored profile")
	}
}

func assertKeys(t *testing.T, object map[string]json.RawMessage, want []string) {
	t.Helper()
	keys := make([]string, 0, len(object))
	for key := range object {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	if len(object) != len(want) {
		t.Fatalf("keys = %v, want %v", keys, want)
	}
	for _, key := range want {
		if _, ok := object[key]; !ok {
			t.Fatalf("missing key %q in %v", key, keys)
		}
	}
}
