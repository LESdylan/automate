package matching

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/univers42/jobRadar42/internal/domain/candidates"
	"github.com/univers42/jobRadar42/internal/domain/jobs"
	normalizer "github.com/univers42/jobRadar42/internal/domain/normalize"
	"github.com/univers42/jobRadar42/internal/domain/sources"
)

func TestExclusions(t *testing.T) {
	profile := candidates.CandidateProfile{Titles: new([]string{"developer"})}
	job := jobs.Job{CompanyID: "acme", Title: new("Developer Équipe   Mobile")}
	for _, tc := range []struct {
		name                string
		companies, keywords []string
		hit                 string
	}{
		{"default", nil, nil, ""},
		{"unrelated", []string{"other"}, []string{" ", "sales"}, ""},
		{"company", []string{"acme"}, nil, "acme"},
		{"title", nil, []string{"EQUIPE mobile"}, "equipe mobile"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prefs := candidates.UserPreferences{ExcludedCompanyIDs: tc.companies, ExcludedTitleKeywords: tc.keywords}
			cfg := DefaultConfig()
			cfg.NotifyThreshold = 0
			r := Evaluate(cfg, profile, prefs, job)
			d := verdictOf(t, r, Category)
			if tc.hit == "" {
				checkDimension(t, d, candidates.Compatible, 1)
				if !r.Notify {
					t.Fatal(r)
				}
				return
			}
			checkDimension(t, d, candidates.Incompatible, 0)
			if !r.Rejected || r.Notify || !slices.Equal(r.RejectedBy, []Dimension{Category}) || !strings.Contains(d.Reason, tc.hit) || !strings.Contains(d.Reason, "excluded") {
				t.Fatal(r)
			}
		})
	}
}

func TestAcceptedSeniorityLevels(t *testing.T) {
	levels := []string{"senior", "junior"}
	for _, tc := range []struct {
		name     string
		accepted []string
		level    *jobs.Seniority
		want     candidates.Result
	}{
		{"default lower", nil, new(jobs.Junior), candidates.Compatible},
		{"default equal", []string{}, new(jobs.Mid), candidates.Compatible},
		{"default higher", nil, new(jobs.Senior), candidates.Incompatible},
		{"listed", levels, new(jobs.Senior), candidates.Compatible},
		{"gap", levels, new(jobs.Mid), candidates.Incompatible},
		{"below", levels, new(jobs.Entry), candidates.Incompatible},
		{"above", levels, new(jobs.Staff), candidates.Incompatible},
		{"absent", levels, nil, candidates.Unknown},
		{"unknown", levels, new(jobs.Seniority("other")), candidates.Unknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := candidates.CandidateProfile{Seniority: new("mid"), AcceptedSeniorityLevels: tc.accepted}
			if got := evaluateSeniority(DefaultConfig(), p, jobs.Job{Seniority: tc.level}); got.Verdict != tc.want {
				t.Fatal(got)
			}
		})
	}
}

func TestSkillAliases(t *testing.T) {
	for _, tc := range []struct {
		name            string
		aliases         map[string][]string
		skills, matched []string
	}{
		{"default", nil, []string{"Go", "JavaScript"}, []string{"go", "javascript"}},
		{"custom", map[string][]string{"Rust": {"JS", "Ferris"}}, []string{"ferris", "Go"}, []string{"go", "rust"}},
		{"override", map[string][]string{"Rust": {"js"}}, []string{"JavaScript", "Golang"}, []string{"go"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := candidates.CandidateProfile{Skills: &tc.skills, SkillAliases: tc.aliases}
			job := jobs.Job{RequiredSkills: new([]string{"js"}), PreferredSkills: new([]string{"golang"})}
			r := Evaluate(DefaultConfig(), p, candidates.UserPreferences{}, job)
			if !slices.Equal(r.MatchedSkills, tc.matched) || len(r.MissingSkills) != 2-len(tc.matched) {
				t.Fatal(r)
			}
		})
	}
}

func TestRelocation(t *testing.T) {
	for _, tc := range []struct {
		name, lang, text string
		explicit, want   *bool
		accepts          bool
		policy           jobs.RemotePolicy
		verdict          candidates.Result
		score            float64
	}{
		{"default", "en", "", nil, nil, false, jobs.Onsite, candidates.Incompatible, 0},
		{"unknown", "en", "Relocation required", nil, nil, true, jobs.Hybrid, candidates.Unknown, 0.5},
		{"offered", "en", "Relocation assistance", nil, new(true), true, jobs.Onsite, candidates.Compatible, 0.75},
		{"declined", "en", "Visa sponsorship", nil, new(true), false, jobs.Hybrid, candidates.Incompatible, 0},
		{"negative", "en", "No relocation support", nil, new(false), true, jobs.Hybrid, candidates.Incompatible, 0},
		{"separate sentences", "en", "No experience required. Relocation assistance provided.", nil, new(true), true, jobs.Onsite, candidates.Compatible, 0.75},
		{"negative suffix", "en", "Visa sponsorship is not provided", nil, new(false), true, jobs.Onsite, candidates.Incompatible, 0},
		{"french", "fr", "Aide au déménagement", nil, new(true), true, jobs.Hybrid, candidates.Compatible, 0.75},
		{"french negative", "fr", "Pas de parrainage de visa", nil, new(false), true, jobs.Onsite, candidates.Incompatible, 0},
		{"spanish", "es", "Patrocinio de visa", nil, new(true), true, jobs.Onsite, candidates.Compatible, 0.75},
		{"spanish negative", "es", "Sin ayuda para la reubicación", nil, new(false), true, jobs.Onsite, candidates.Incompatible, 0},
		{"explicit", "en", "Relocation support", new(false), new(false), true, jobs.Onsite, candidates.Incompatible, 0},
		{"remote", "en", "", nil, nil, false, jobs.Remote, candidates.Compatible, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			post := jobs.Posting{ExternalID: "job", Description: &tc.text, Language: &tc.lang, RelocationSupport: tc.explicit, Locations: new([]string{"Madrid"})}
			j, err := normalizer.Job(normalizer.DefaultLexicon(), sources.Source{SourceID: "s", CompanyID: "c"}, post, time.Unix(0, 0))
			if err != nil || !reflect.DeepEqual(j.RelocationSupport, tc.want) {
				t.Fatalf("relocation support %v, error %v", j.RelocationSupport, err)
			}
			if tc.want != nil {
				changed := j
				changed.RelocationSupport = nil
				if jobs.ContentHash(changed) == j.ContentHash {
					t.Fatal("support missing from hash")
				}
			}
			j.RemotePolicy = &tc.policy
			prefs := candidates.UserPreferences{Locations: new([]string{"Paris"}), AcceptsRelocation: tc.accepts}
			checkDimension(t, evaluateGeography(DefaultConfig(), candidates.CandidateProfile{}, prefs, j), tc.verdict, tc.score)
		})
	}
}
