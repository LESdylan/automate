package matching

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/LESdylan/automate/internal/domain/candidates"
	"github.com/LESdylan/automate/internal/domain/jobs"
	normalizer "github.com/LESdylan/automate/internal/domain/normalize"
	"github.com/LESdylan/automate/internal/domain/sources"
)

func replayJob(t *testing.T, p jobs.Posting) jobs.Job {
	t.Helper()
	j, err := normalizer.Job(normalizer.DefaultLexicon(), sources.Source{SourceID: "greenhouse:orbit", CompanyID: "co1"}, p, time.Unix(1700000000, 0).UTC())
	if err != nil {
		t.Fatalf("normalize: %v", err)
	}
	return j
}

func spainCandidate() (candidates.CandidateProfile, candidates.UserPreferences) {
	profile := candidates.CandidateProfile{
		Countries:               ptr([]string{"Spain"}),
		Titles:                  ptr([]string{"Backend Developer"}),
		Skills:                  ptr([]string{"Go", "PostgreSQL", "Redis", "Git"}),
		AcceptedSeniorityLevels: []string{"junior", "associate"},
	}
	preferences := candidates.UserPreferences{
		Locations:         ptr([]string{"Madrid", "Spain"}),
		RemotePolicies:    ptr([]string{"remote", "hybrid", "onsite"}),
		AcceptsRelocation: false,
	}
	return profile, preferences
}

func TestGeographyPlacesTable(t *testing.T) {
	for _, c := range []struct {
		name      string
		locations []string
		workplace string
		verdict   candidates.Result
	}{
		{"remote spain", []string{"Remote, Spain"}, "remote", candidates.Compatible},
		{"remote alone", []string{"Remote"}, "remote", candidates.Compatible},
		{"remote worldwide", []string{"Remote, Worldwide"}, "remote", candidates.Compatible},
		{"remote emea", []string{"Remote, EMEA"}, "remote", candidates.Compatible},
		{"remote europe", []string{"Remote, Europe"}, "remote", candidates.Compatible},
		{"remote united states", []string{"Remote, United States"}, "remote", candidates.Incompatible},
		{"remote us and canada", []string{"Remote - US; Remote - Canada"}, "remote", candidates.Incompatible},
		{"remote canada and us one string", []string{"Remote, Canada; Remote, United States"}, "remote", candidates.Incompatible},
		{"remote united kingdom", []string{"Remote, United Kingdom"}, "remote", candidates.Incompatible},
		{"remote americas", []string{"Remote, Americas"}, "remote", candidates.Incompatible},
		{"remote apac", []string{"Remote, APAC"}, "remote", candidates.Incompatible},
		{"remote uk or spain", []string{"Remote, United Kingdom; Remote, Spain"}, "remote", candidates.Compatible},
		{"remote narnia", []string{"Remote, Narnia"}, "remote", candidates.Unknown},
		{"onsite madrid", []string{"Madrid, Spain"}, "onsite", candidates.Compatible},
		{"hybrid barcelona", []string{"Barcelona, Spain"}, "hybrid", candidates.Compatible},
		{"onsite paris", []string{"Paris, France"}, "onsite", candidates.Incompatible},
		{"no evidence", nil, "", candidates.Unknown},
	} {
		t.Run(c.name, func(t *testing.T) {
			posting := jobs.Posting{ExternalID: "1"}
			if c.locations != nil {
				posting.Locations = ptr(c.locations)
			}
			switch c.workplace {
			case "remote":
				posting.Remote = ptr(true)
			case "":
			default:
				posting.WorkplaceType = ptr(c.workplace)
			}
			profile, preferences := spainCandidate()
			got := verdictOf(t, Evaluate(DefaultConfig(), profile, preferences, replayJob(t, posting)), Geography)
			want := 0.0
			switch c.verdict {
			case candidates.Compatible:
				want = 1
			case candidates.Unknown:
				want = DefaultConfig().UnknownScore
			}
			checkDimension(t, got, c.verdict, want)
		})
	}
}

func TestEvaluateLiveReplay(t *testing.T) {
	for _, c := range []struct {
		name        string
		title       string
		locations   []string
		description string
		rejectedBy  []Dimension
		minScore    int
	}{
		{
			name:        "associate backend engineer partial skills",
			title:       "Associate Backend Engineer",
			locations:   []string{"Remote"},
			description: "Requirements: Git, PostgreSQL, Redis, Security, AI, Kubernetes.",
			minScore:    60,
		},
		{
			name:       "product support specialist",
			title:      "Product Support Specialist",
			locations:  []string{"Remote"},
			rejectedBy: []Dimension{Category},
		},
		{
			name:       "backend engineer restricted to the united states",
			title:      "Backend Engineer",
			locations:  []string{"Remote, United States"},
			rejectedBy: []Dimension{Geography},
		},
		{
			name:       "senior backend engineer",
			title:      "Senior Backend Engineer",
			locations:  []string{"Remote"},
			rejectedBy: []Dimension{Seniority},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			checkLiveReplayCase(t, c.title, c.locations, c.description, c.rejectedBy, c.minScore)
		})
	}
}

func checkLiveReplayCase(t *testing.T, title string, locations []string, description string, rejectedBy []Dimension, minScore int) {
	t.Helper()
	posting := jobs.Posting{ExternalID: "1", Title: ptr(title), Locations: ptr(locations), Remote: ptr(true)}
	if description != "" {
		posting.Description = ptr(description)
	}
	profile, preferences := spainCandidate()
	got := Evaluate(DefaultConfig(), profile, preferences, replayJob(t, posting))
	if !slices.Equal(got.RejectedBy, rejectedBy) {
		t.Errorf("rejectedBy = %v, want %v (score %d)", got.RejectedBy, rejectedBy, got.Score)
	}
	if got.Rejected != (len(rejectedBy) > 0) {
		t.Errorf("rejected = %t, want %t", got.Rejected, len(rejectedBy) > 0)
	}
	if got.Score < minScore {
		t.Errorf("score = %d, want at least %d", got.Score, minScore)
	}
	if got.Rejected && got.Notify {
		t.Error("rejected result notifies")
	}
}

func TestSkillsPartialCoverage(t *testing.T) {
	for _, c := range []struct {
		name      string
		skills    *[]string
		required  []string
		preferred []string
		verdict   candidates.Result
		score     float64
		matched   []string
		missing   []string
	}{
		{
			"half the required skills", ptr([]string{"go"}), []string{"go", "rust"}, nil,
			candidates.Compatible, 0.5, []string{"go"}, []string{"rust"},
		},
		{
			"one of three required", ptr([]string{"go"}), []string{"go", "rust", "python"}, nil,
			candidates.Compatible, 1.0 / 3.0, []string{"go"}, []string{"python", "rust"},
		},
		{
			"required and preferred partial", ptr([]string{"go", "docker"}), []string{"go", "rust"}, []string{"docker", "sql"},
			candidates.Compatible, 0.5, []string{"docker", "go"}, []string{"rust", "sql"},
		},
		{
			"none of the required skills", ptr([]string{"go"}), []string{"rust", "python"}, nil,
			candidates.Incompatible, 0, nil, []string{"python", "rust"},
		},
		{
			"empty documented skills", ptr([]string{}), []string{"go"}, nil,
			candidates.Incompatible, 0, nil, []string{"go"},
		},
		{
			"preferred only partial", ptr([]string{"go"}), nil, []string{"go", "rust"},
			candidates.Compatible, 0.5, []string{"go"}, []string{"rust"},
		},
		{
			"preferred only none matched", ptr([]string{"go"}), nil, []string{"rust"},
			candidates.Compatible, 0, nil, []string{"rust"},
		},
		{
			"undocumented skills stay unknown", nil, []string{"go", "rust"}, nil,
			candidates.Unknown, 0.5, nil, []string{"go", "rust"},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			job := jobs.Job{}
			if c.required != nil {
				job.RequiredSkills = ptr(c.required)
			}
			if c.preferred != nil {
				job.PreferredSkills = ptr(c.preferred)
			}
			profile := candidates.CandidateProfile{Skills: c.skills}
			got := Evaluate(DefaultConfig(), profile, candidates.UserPreferences{}, job)
			checkDimension(t, verdictOf(t, got, Skills), c.verdict, c.score)
			if !slices.Equal(got.MatchedSkills, c.matched) {
				t.Errorf("matched = %v, want %v", got.MatchedSkills, c.matched)
			}
			if !slices.Equal(got.MissingSkills, c.missing) {
				t.Errorf("missing = %v, want %v", got.MissingSkills, c.missing)
			}
		})
	}
}

func TestSkillsExplanationKeepsCounts(t *testing.T) {
	profile := candidates.CandidateProfile{Skills: ptr([]string{"Go", "PostgreSQL", "Redis", "Git"})}
	job := jobs.Job{RequiredSkills: ptr([]string{"git", "postgresql", "redis", "security", "ai", "kubernetes"})}
	got := Evaluate(DefaultConfig(), profile, candidates.UserPreferences{}, job)
	joined := strings.Join(got.Explanation, "\n")
	for _, want := range []string{"matched 3 of 6 required", "matched skills: git, postgresql, redis", "missing skills: ai, kubernetes, security"} {
		if !strings.Contains(joined, want) {
			t.Errorf("explanation missing %q:\n%s", want, joined)
		}
	}
}

func TestCategoryHardByDefault(t *testing.T) {
	if !slices.Contains(DefaultConfig().HardDimensions, Category) {
		t.Fatalf("hard dimensions = %v, want category among them", DefaultConfig().HardDimensions)
	}
	for _, c := range []struct {
		name       string
		profile    candidates.CandidateProfile
		job        jobs.Job
		rejectedBy []Dimension
	}{
		{
			"title outside the accepted list",
			candidates.CandidateProfile{Titles: ptr([]string{"Backend Developer"})},
			jobs.Job{Title: ptr("Product Support Specialist")},
			[]Dimension{Category},
		},
		{
			"category outside the accepted list",
			candidates.CandidateProfile{Categories: ptr([]string{"backend"})},
			jobs.Job{Category: ptr("sales")},
			[]Dimension{Category},
		},
		{
			"accepted title",
			candidates.CandidateProfile{Titles: ptr([]string{"Backend Developer"})},
			jobs.Job{Title: ptr("Associate Backend Engineer")},
			nil,
		},
		{
			"unknown title never rejects",
			candidates.CandidateProfile{Titles: ptr([]string{"Backend Developer"})},
			jobs.Job{},
			nil,
		},
		{
			"no accepted lists never rejects",
			candidates.CandidateProfile{},
			jobs.Job{Title: ptr("Product Support Specialist")},
			nil,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := Evaluate(DefaultConfig(), c.profile, candidates.UserPreferences{}, c.job)
			if !slices.Equal(got.RejectedBy, c.rejectedBy) {
				t.Errorf("rejectedBy = %v, want %v", got.RejectedBy, c.rejectedBy)
			}
			if got.Rejected != (len(c.rejectedBy) > 0) {
				t.Errorf("rejected = %t, want %t", got.Rejected, len(c.rejectedBy) > 0)
			}
		})
	}
}

func TestRemoteRestrictionSatisfaction(t *testing.T) {
	for _, c := range []struct {
		name         string
		countries    []string
		eligibility  []string
		restrictions []string
		verdict      candidates.Result
	}{
		{"country by name", []string{"Spain"}, nil, []string{"ES"}, candidates.Compatible},
		{"country by code", []string{"ES"}, nil, []string{"Spain"}, candidates.Compatible},
		{"country in eligibility", nil, []string{"Spain"}, []string{"ES"}, candidates.Compatible},
		{"eligibility country does not cover restriction", nil, []string{"ES"}, []string{"US"}, candidates.Incompatible},
		{"region member", []string{"Spain"}, nil, []string{"EMEA"}, candidates.Compatible},
		{"region named in eligibility", nil, []string{"Europe"}, []string{"europe"}, candidates.Compatible},
		{"region alias in eligibility", nil, []string{"European Union"}, []string{"eu"}, candidates.Compatible},
		{"region without member", []string{"Spain"}, nil, []string{"APAC"}, candidates.Incompatible},
		{"eligibility region does not cover a country", nil, []string{"Europe"}, []string{"US"}, candidates.Incompatible},
		{"one satisfied alternative", []string{"Spain"}, nil, []string{"US", "ES"}, candidates.Compatible},
		{"unknown restriction word", []string{"Spain"}, nil, []string{"Narnia"}, candidates.Unknown},
		{"unknown beside a satisfied one", []string{"Spain"}, nil, []string{"Narnia", "ES"}, candidates.Compatible},
		{"no candidate evidence", nil, nil, []string{"US"}, candidates.Unknown},
	} {
		t.Run(c.name, func(t *testing.T) {
			profile := candidates.CandidateProfile{}
			if c.countries != nil {
				profile.Countries = ptr(c.countries)
			}
			if c.eligibility != nil {
				profile.RemoteEligibility = ptr(c.eligibility)
			}
			job := jobs.Job{RemotePolicy: ptr(jobs.Remote), RemoteEligibilityRestrictions: ptr(c.restrictions)}
			got := verdictOf(t, Evaluate(DefaultConfig(), profile, candidates.UserPreferences{}, job), Geography)
			want := 0.0
			switch c.verdict {
			case candidates.Compatible:
				want = 1
			case candidates.Unknown:
				want = DefaultConfig().UnknownScore
			}
			checkDimension(t, got, c.verdict, want)
		})
	}
}

func TestLocationParts(t *testing.T) {
	for _, c := range []struct {
		name      string
		locations []string
		accepted  []string
		countries []string
		verdict   candidates.Result
	}{
		{"comma part equals accepted location", []string{"Madrid, Spain"}, []string{"Madrid"}, nil, candidates.Compatible},
		{"second comma part", []string{"Barcelona, Spain"}, []string{"Spain"}, nil, candidates.Compatible},
		{"accents and case", []string{"Málaga, España"}, []string{"malaga"}, nil, candidates.Compatible},
		{"country code against accepted name", []string{"Madrid"}, nil, []string{"Spain"}, candidates.Incompatible},
		{"job country code against accepted name", nil, nil, []string{"Spain"}, candidates.Compatible},
		{"job country name against accepted code", nil, nil, []string{"ES"}, candidates.Compatible},
		{"whole string is not a part", []string{"Madrid, Spain"}, []string{"Madrid, Spain"}, nil, candidates.Incompatible},
		{"unrelated city", []string{"Paris, France"}, []string{"Madrid"}, []string{"Spain"}, candidates.Incompatible},
	} {
		t.Run(c.name, func(t *testing.T) {
			job := locationPartsJob(c.locations, c.name)
			preferences := candidates.UserPreferences{Locations: ptr(c.accepted)}
			profile := candidates.CandidateProfile{}
			if c.countries != nil {
				profile.Countries = ptr(c.countries)
			}
			got := verdictOf(t, Evaluate(DefaultConfig(), profile, preferences, job), Geography)
			if got.Verdict != c.verdict {
				t.Errorf("verdict = %s, want %s (reason %q)", got.Verdict, c.verdict, got.Reason)
			}
		})
	}
}

func locationPartsJob(locations []string, name string) jobs.Job {
	job := jobs.Job{RemotePolicy: ptr(jobs.Onsite)}
	if locations != nil {
		job.Location = ptr(locations)
	}
	if name == "job country code against accepted name" {
		job.Country = ptr("ES")
	}
	if name == "job country name against accepted code" {
		job.Country = ptr("Spain")
	}
	return job
}
