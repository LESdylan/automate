package matching

import (
	"math"
	"reflect"
	"strings"
	"testing"

	"github.com/univers42/jobRadar42/internal/domain/candidates"
	"github.com/univers42/jobRadar42/internal/domain/jobs"
)

func checkDimension(t *testing.T, got DimensionResult, verdict candidates.Result, score float64) {
	t.Helper()
	if got.Verdict != verdict {
		t.Errorf("%s verdict = %s, want %s (reason %q)", got.Dimension, got.Verdict, verdict, got.Reason)
	}
	if math.Abs(got.Score-score) > 1e-9 {
		t.Errorf("%s score = %v, want %v", got.Dimension, got.Score, score)
	}
	if got.Reason == "" {
		t.Errorf("%s has no reason", got.Dimension)
	}
}

func TestCategoryDimension(t *testing.T) {
	for _, c := range []struct {
		name    string
		profile candidates.CandidateProfile
		job     jobs.Job
		verdict candidates.Result
		score   float64
	}{
		{"no job evidence", candidates.CandidateProfile{Categories: ptr([]string{"backend"})}, jobs.Job{}, candidates.Unknown, 0.5},
		{"no accepted lists", candidates.CandidateProfile{}, jobs.Job{Category: ptr("backend")}, candidates.Unknown, 0.5},
		{"category accepted", candidates.CandidateProfile{Categories: ptr([]string{"backend"})}, jobs.Job{Category: ptr("backend")}, candidates.Compatible, 1},
		{"category normalized", candidates.CandidateProfile{Categories: ptr([]string{" Backend "})}, jobs.Job{Category: ptr("BACKEND")}, candidates.Compatible, 1},
		{"category refused", candidates.CandidateProfile{Categories: ptr([]string{"backend"})}, jobs.Job{Category: ptr("sales")}, candidates.Incompatible, 0},
		{"empty accepted categories", candidates.CandidateProfile{Categories: ptr([]string{})}, jobs.Job{Category: ptr("backend")}, candidates.Incompatible, 0},
		{"title keyword accepted", candidates.CandidateProfile{Titles: ptr([]string{"engineer"})}, jobs.Job{Title: ptr("Senior Backend Engineer")}, candidates.Compatible, 1},
		{"title token differs", candidates.CandidateProfile{Titles: ptr([]string{"engineering"})}, jobs.Job{Title: ptr("Engineer")}, candidates.Incompatible, 0},
		{"title refused", candidates.CandidateProfile{Titles: ptr([]string{"engineer"})}, jobs.Job{Title: ptr("Accountant")}, candidates.Incompatible, 0},
		{"category wins over title", candidates.CandidateProfile{Categories: ptr([]string{"backend"}), Titles: ptr([]string{"engineer"})}, jobs.Job{Category: ptr("backend"), Title: ptr("Accountant")}, candidates.Compatible, 1},
		{"title only evidence", candidates.CandidateProfile{Categories: ptr([]string{"backend"})}, jobs.Job{Title: ptr("Engineer")}, candidates.Unknown, 0.5},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := verdictOf(t, Evaluate(DefaultConfig(), c.profile, candidates.UserPreferences{}, c.job), Category)
			checkDimension(t, got, c.verdict, c.score)
		})
	}
}

func TestCategoryTitleTokens(t *testing.T) {
	for _, c := range []struct {
		accepted string
		title    string
		verdict  candidates.Result
	}{
		{"Backend Developer", "Associate Backend Engineer", candidates.Compatible},
		{"Software Engineer", "Senior Software Engineer, Infrastructure", candidates.Compatible},
		{"Go Developer", "Backend Engineer (Go)", candidates.Compatible},
		{"Full-stack Developer", "Fullstack Engineer", candidates.Compatible},
		{"Rust Developer", "Trust and Safety Engineer", candidates.Incompatible},
		{"C Developer", "Account Executive, C-Suite", candidates.Incompatible},
		{"C++ Developer", "C Developer", candidates.Incompatible},
		{"Cloud Engineer", "Solutions Architect - ESP", candidates.Incompatible},
		{"Software Engineer", "Software Engineering Manager", candidates.Incompatible},
		{"Backend Developer", "Développeur backend", candidates.Compatible},
		{"Full stack Developer", "Full-stack Engineer", candidates.Compatible},
		{"Back-end Engineer", "Backend Developer", candidates.Compatible},
		{"Frontend Engineer", "Front-end Developer", candidates.Compatible},
		{"C# Developer", "C Developer", candidates.Incompatible},
		{"Ingeniero backend", "Backend Developer", candidates.Compatible},
		{"Programador", "Software Programmer", candidates.Compatible},
		{"Engineer", "Engineering Manager", candidates.Incompatible},
		{"Backend Engineer", "Engineer", candidates.Incompatible},
	} {
		t.Run(c.accepted+" / "+c.title, func(t *testing.T) {
			profile := candidates.CandidateProfile{Titles: ptr([]string{c.accepted})}
			got := verdictOf(t, Evaluate(DefaultConfig(), profile, candidates.UserPreferences{}, jobs.Job{Title: ptr(c.title)}), Category)
			score := 0.0
			if c.verdict == candidates.Compatible {
				score = 1
			}
			checkDimension(t, got, c.verdict, score)
			if c.verdict == candidates.Compatible && !strings.Contains(got.Reason, normalize(c.accepted)) {
				t.Errorf("reason %q does not name the accepted title %q", got.Reason, c.accepted)
			}
		})
	}
}

func TestCategoryExactRuleKept(t *testing.T) {
	profile := candidates.CandidateProfile{Categories: ptr([]string{"engineering"})}
	got := verdictOf(t, Evaluate(DefaultConfig(), profile, candidates.UserPreferences{}, jobs.Job{Category: ptr("engineer")}), Category)
	checkDimension(t, got, candidates.Incompatible, 0)
}

func TestSeniorityDimension(t *testing.T) {
	for _, c := range []struct {
		name    string
		profile candidates.CandidateProfile
		job     jobs.Job
		verdict candidates.Result
		score   float64
	}{
		{"no job level", candidates.CandidateProfile{Seniority: ptr("mid")}, jobs.Job{}, candidates.Unknown, 0.5},
		{"no candidate level", candidates.CandidateProfile{}, jobs.Job{Seniority: ptr(jobs.Mid)}, candidates.Unknown, 0.5},
		{"equal level", candidates.CandidateProfile{Seniority: ptr("mid")}, jobs.Job{Seniority: ptr(jobs.Mid)}, candidates.Compatible, 1},
		{"lower level", candidates.CandidateProfile{Seniority: ptr("mid")}, jobs.Job{Seniority: ptr(jobs.Junior)}, candidates.Compatible, 1},
		{"higher level", candidates.CandidateProfile{Seniority: ptr("mid")}, jobs.Job{Seniority: ptr(jobs.Lead)}, candidates.Incompatible, 0},
		{"executive above intern", candidates.CandidateProfile{Seniority: ptr("intern")}, jobs.Job{Seniority: ptr(jobs.Executive)}, candidates.Incompatible, 0},
		{"intern below executive", candidates.CandidateProfile{Seniority: ptr("executive")}, jobs.Job{Seniority: ptr(jobs.Intern)}, candidates.Compatible, 1},
		{"unrecognized job level", candidates.CandidateProfile{Seniority: ptr("mid")}, jobs.Job{Seniority: ptr(jobs.Seniority("guru"))}, candidates.Unknown, 0.5},
		{"unrecognized candidate level", candidates.CandidateProfile{Seniority: ptr("guru")}, jobs.Job{Seniority: ptr(jobs.Mid)}, candidates.Unknown, 0.5},
		{"accented candidate level", candidates.CandidateProfile{Seniority: ptr("Sénior")}, jobs.Job{Seniority: ptr(jobs.Senior)}, candidates.Compatible, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := verdictOf(t, Evaluate(DefaultConfig(), c.profile, candidates.UserPreferences{}, c.job), Seniority)
			checkDimension(t, got, c.verdict, c.score)
		})
	}
}

func TestEmploymentTypeDimension(t *testing.T) {
	for _, c := range []struct {
		name        string
		preferences candidates.UserPreferences
		job         jobs.Job
		verdict     candidates.Result
		score       float64
	}{
		{"no job type", candidates.UserPreferences{EmploymentTypes: ptr([]string{"full_time"})}, jobs.Job{}, candidates.Unknown, 0.5},
		{"no accepted types", candidates.UserPreferences{}, jobs.Job{EmploymentType: ptr(jobs.FullTime)}, candidates.Unknown, 0.5},
		{"accepted type", candidates.UserPreferences{EmploymentTypes: ptr([]string{"full_time"})}, jobs.Job{EmploymentType: ptr(jobs.FullTime)}, candidates.Compatible, 1},
		{"refused type", candidates.UserPreferences{EmploymentTypes: ptr([]string{"full_time"})}, jobs.Job{EmploymentType: ptr(jobs.Contract)}, candidates.Incompatible, 0},
		{"empty accepted types", candidates.UserPreferences{EmploymentTypes: ptr([]string{})}, jobs.Job{EmploymentType: ptr(jobs.FullTime)}, candidates.Incompatible, 0},
		{"one of several", candidates.UserPreferences{EmploymentTypes: ptr([]string{"contract", "full_time"})}, jobs.Job{EmploymentType: ptr(jobs.FullTime)}, candidates.Compatible, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := verdictOf(t, Evaluate(DefaultConfig(), candidates.CandidateProfile{}, c.preferences, c.job), EmploymentType)
			checkDimension(t, got, c.verdict, c.score)
		})
	}
}

func TestGeographyDimension(t *testing.T) {
	for _, c := range []struct {
		name        string
		profile     candidates.CandidateProfile
		preferences candidates.UserPreferences
		job         jobs.Job
		verdict     candidates.Result
		score       float64
	}{
		{
			"no job evidence", candidates.CandidateProfile{Countries: ptr([]string{"france"})}, candidates.UserPreferences{},
			jobs.Job{}, candidates.Unknown, 0.5,
		},
		{
			"city accepted", candidates.CandidateProfile{}, candidates.UserPreferences{Locations: ptr([]string{"paris"})},
			jobs.Job{Location: ptr([]string{"Paris"})}, candidates.Compatible, 1,
		},
		{
			"country accepted", candidates.CandidateProfile{Countries: ptr([]string{"france"})}, candidates.UserPreferences{},
			jobs.Job{Country: ptr("France")}, candidates.Compatible, 1,
		},
		{
			"city in country list", candidates.CandidateProfile{Countries: ptr([]string{"france"})}, candidates.UserPreferences{},
			jobs.Job{Location: ptr([]string{"france"})}, candidates.Compatible, 1,
		},
		{
			"remote without restrictions", candidates.CandidateProfile{}, candidates.UserPreferences{},
			jobs.Job{RemotePolicy: ptr(jobs.Remote)}, candidates.Compatible, 1,
		},
		{
			"remote without restrictions but candidate needs confirmation", candidates.CandidateProfile{RemoteEligibility: ptr([]string{"europe"})}, candidates.UserPreferences{},
			jobs.Job{RemotePolicy: ptr(jobs.Remote)}, candidates.Unknown, 0.5,
		},
		{
			"remote eligibility accepted", candidates.CandidateProfile{RemoteEligibility: ptr([]string{"europe"})}, candidates.UserPreferences{},
			jobs.Job{RemotePolicy: ptr(jobs.Remote), RemoteEligibilityRestrictions: ptr([]string{"Europe"})}, candidates.Compatible, 1,
		},
		{
			"remote eligibility refused", candidates.CandidateProfile{RemoteEligibility: ptr([]string{"europe"})}, candidates.UserPreferences{},
			jobs.Job{RemotePolicy: ptr(jobs.Remote), RemoteEligibilityRestrictions: ptr([]string{"us"})}, candidates.Incompatible, 0,
		},
		{
			"remote eligibility without candidate evidence", candidates.CandidateProfile{}, candidates.UserPreferences{},
			jobs.Job{RemotePolicy: ptr(jobs.Remote), RemoteEligibilityRestrictions: ptr([]string{"us"})}, candidates.Unknown, 0.5,
		},
		{
			"remote eligibility matches country", candidates.CandidateProfile{Countries: ptr([]string{"france"})}, candidates.UserPreferences{},
			jobs.Job{RemotePolicy: ptr(jobs.Remote), RemoteEligibilityRestrictions: ptr([]string{"france"})}, candidates.Compatible, 1,
		},
		{
			"onsite elsewhere", candidates.CandidateProfile{Countries: ptr([]string{"france"})}, candidates.UserPreferences{Locations: ptr([]string{"paris"})},
			jobs.Job{Location: ptr([]string{"berlin"}), RemotePolicy: ptr(jobs.Onsite)}, candidates.Incompatible, 0,
		},
		{
			"hybrid elsewhere", candidates.CandidateProfile{Countries: ptr([]string{"france"})}, candidates.UserPreferences{Locations: ptr([]string{"paris"})},
			jobs.Job{Location: ptr([]string{"berlin"}), RemotePolicy: ptr(jobs.Hybrid)}, candidates.Incompatible, 0,
		},
		{
			"onsite elsewhere without candidate lists", candidates.CandidateProfile{}, candidates.UserPreferences{},
			jobs.Job{Location: ptr([]string{"berlin"}), RemotePolicy: ptr(jobs.Onsite)}, candidates.Unknown, 0.5,
		},
		{
			"unknown policy elsewhere", candidates.CandidateProfile{Countries: ptr([]string{"france"})}, candidates.UserPreferences{Locations: ptr([]string{"paris"})},
			jobs.Job{Location: ptr([]string{"berlin"})}, candidates.Unknown, 0.5,
		},
		{
			"onsite without location", candidates.CandidateProfile{Countries: ptr([]string{"france"})}, candidates.UserPreferences{},
			jobs.Job{RemotePolicy: ptr(jobs.Onsite)}, candidates.Unknown, 0.5,
		},
		{
			"remote policy refused", candidates.CandidateProfile{Countries: ptr([]string{"france"})}, candidates.UserPreferences{RemotePolicies: ptr([]string{"remote"})},
			jobs.Job{Country: ptr("france"), RemotePolicy: ptr(jobs.Onsite)}, candidates.Incompatible, 0,
		},
		{
			"remote policy accepted", candidates.CandidateProfile{}, candidates.UserPreferences{RemotePolicies: ptr([]string{"remote"})},
			jobs.Job{RemotePolicy: ptr(jobs.Remote)}, candidates.Compatible, 1,
		},
		{
			"location alternative accepted", candidates.CandidateProfile{}, candidates.UserPreferences{Locations: ptr([]string{"lyon", "paris"})},
			jobs.Job{Location: ptr([]string{"lyon", "berlin"}), RemotePolicy: ptr(jobs.Onsite)}, candidates.Compatible, 1,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := verdictOf(t, Evaluate(DefaultConfig(), c.profile, c.preferences, c.job), Geography)
			checkDimension(t, got, c.verdict, c.score)
		})
	}
}

func TestSkillsDimension(t *testing.T) {
	for _, c := range []struct {
		name    string
		profile candidates.CandidateProfile
		job     jobs.Job
		verdict candidates.Result
		score   float64
		matched []string
		missing []string
	}{
		{
			"no listed skills", candidates.CandidateProfile{Skills: ptr([]string{"go"})}, jobs.Job{},
			candidates.Unknown, 0.5, nil, nil,
		},
		{
			"empty listed skills", candidates.CandidateProfile{Skills: ptr([]string{"go"})}, jobs.Job{RequiredSkills: ptr([]string{})},
			candidates.Unknown, 0.5, nil, nil,
		},
		{
			"required matched", candidates.CandidateProfile{Skills: ptr([]string{"go"})}, jobs.Job{RequiredSkills: ptr([]string{"go"})},
			candidates.Compatible, 1, []string{"go"}, nil,
		},
		{
			"case insensitive", candidates.CandidateProfile{Skills: ptr([]string{"Go"})}, jobs.Job{RequiredSkills: ptr([]string{"GO"})},
			candidates.Compatible, 1, []string{"go"}, nil,
		},
		{
			"alias in job", candidates.CandidateProfile{Skills: ptr([]string{"go"})}, jobs.Job{RequiredSkills: ptr([]string{"Golang"})},
			candidates.Compatible, 1, []string{"go"}, nil,
		},
		{
			"alias in profile", candidates.CandidateProfile{Skills: ptr([]string{"golang", "k8s"})}, jobs.Job{RequiredSkills: ptr([]string{"go", "kubernetes"})},
			candidates.Compatible, 1, []string{"go", "kubernetes"}, nil,
		},
		{
			"required weighs twice preferred", candidates.CandidateProfile{Skills: ptr([]string{"go", "docker", "rust"})}, jobs.Job{RequiredSkills: ptr([]string{"go", "docker"}), PreferredSkills: ptr([]string{"rust", "sql"})},
			candidates.Compatible, 5.0 / 6.0, []string{"docker", "go", "rust"}, []string{"sql"},
		},
		{
			"preferred only partial", candidates.CandidateProfile{Skills: ptr([]string{"go"})}, jobs.Job{PreferredSkills: ptr([]string{"go", "rust"})},
			candidates.Compatible, 0.5, []string{"go"}, []string{"rust"},
		},
		{
			"required partially matched on documented profile", candidates.CandidateProfile{Skills: ptr([]string{"go"})}, jobs.Job{RequiredSkills: ptr([]string{"rust", "go"})},
			candidates.Compatible, 0.5, []string{"go"}, []string{"rust"},
		},
		{
			"required missing on incomplete profile", candidates.CandidateProfile{}, jobs.Job{RequiredSkills: ptr([]string{"rust", "go"})},
			candidates.Unknown, 0.5, nil, []string{"go", "rust"},
		},
		{
			"empty documented skills", candidates.CandidateProfile{Skills: ptr([]string{})}, jobs.Job{RequiredSkills: ptr([]string{"go"})},
			candidates.Incompatible, 0, nil, []string{"go"},
		},
		{
			"duplicates collapse", candidates.CandidateProfile{Skills: ptr([]string{"go", "Go", "golang"})}, jobs.Job{RequiredSkills: ptr([]string{"go", "Golang"})},
			candidates.Compatible, 1, []string{"go"}, nil,
		},
		{
			"required wins over preferred", candidates.CandidateProfile{Skills: ptr([]string{"go"})}, jobs.Job{RequiredSkills: ptr([]string{"go"}), PreferredSkills: ptr([]string{"go", "docker"})},
			candidates.Compatible, 2.0 / 3.0, []string{"go"}, []string{"docker"},
		},
		{
			"negated requirement ignored", candidates.CandidateProfile{Skills: ptr([]string{"go"})}, jobs.Job{RequiredSkills: ptr([]string{"go", "no Java"})},
			candidates.Compatible, 1, []string{"go"}, nil,
		},
		{
			"all requirements negated", candidates.CandidateProfile{Skills: ptr([]string{"go"})}, jobs.Job{RequiredSkills: ptr([]string{"no Java", "not Rust"})},
			candidates.Unknown, 0.5, nil, nil,
		},
		{
			"negated preferred ignored", candidates.CandidateProfile{Skills: ptr([]string{"go"})}, jobs.Job{RequiredSkills: ptr([]string{"go"}), PreferredSkills: ptr([]string{"sans Java"})},
			candidates.Compatible, 1, []string{"go"}, nil,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := Evaluate(DefaultConfig(), c.profile, candidates.UserPreferences{}, c.job)
			checkDimension(t, verdictOf(t, got, Skills), c.verdict, c.score)
			if !reflect.DeepEqual(got.MatchedSkills, c.matched) {
				t.Errorf("matched = %v, want %v", got.MatchedSkills, c.matched)
			}
			if !reflect.DeepEqual(got.MissingSkills, c.missing) {
				t.Errorf("missing = %v, want %v", got.MissingSkills, c.missing)
			}
		})
	}
}

func TestExperienceDimension(t *testing.T) {
	for _, c := range []struct {
		name      string
		profile   candidates.CandidateProfile
		job       jobs.Job
		tolerance int
		verdict   candidates.Result
		score     float64
	}{
		{"no stated minimum", candidates.CandidateProfile{ExperienceYears: ptr(5.0)}, jobs.Job{}, 2, candidates.Unknown, 0.5},
		{"no candidate experience", candidates.CandidateProfile{}, jobs.Job{ExperienceMinYears: ptr(3.0)}, 2, candidates.Unknown, 0.5},
		{"below candidate", candidates.CandidateProfile{ExperienceYears: ptr(5.0)}, jobs.Job{ExperienceMinYears: ptr(3.0)}, 2, candidates.Compatible, 1},
		{"equal", candidates.CandidateProfile{ExperienceYears: ptr(5.0)}, jobs.Job{ExperienceMinYears: ptr(5.0)}, 2, candidates.Compatible, 1},
		{"half tolerance", candidates.CandidateProfile{ExperienceYears: ptr(5.0)}, jobs.Job{ExperienceMinYears: ptr(6.0)}, 2, candidates.Compatible, 0.5},
		{"quarter tolerance", candidates.CandidateProfile{ExperienceYears: ptr(5.0)}, jobs.Job{ExperienceMinYears: ptr(5.5)}, 2, candidates.Compatible, 0.75},
		{"exact tolerance", candidates.CandidateProfile{ExperienceYears: ptr(5.0)}, jobs.Job{ExperienceMinYears: ptr(7.0)}, 2, candidates.Compatible, 0},
		{"above tolerance", candidates.CandidateProfile{ExperienceYears: ptr(5.0)}, jobs.Job{ExperienceMinYears: ptr(7.5)}, 2, candidates.Incompatible, 0},
		{"zero tolerance equal", candidates.CandidateProfile{ExperienceYears: ptr(5.0)}, jobs.Job{ExperienceMinYears: ptr(5.0)}, 0, candidates.Compatible, 1},
		{"zero tolerance above", candidates.CandidateProfile{ExperienceYears: ptr(5.0)}, jobs.Job{ExperienceMinYears: ptr(5.5)}, 0, candidates.Incompatible, 0},
		{"maximum years ignored", candidates.CandidateProfile{ExperienceYears: ptr(20.0)}, jobs.Job{ExperienceMinYears: ptr(3.0), ExperienceMaxYears: ptr(5.0)}, 2, candidates.Compatible, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			cfg := DefaultConfig()
			cfg.ExperienceTolerance = c.tolerance
			got := verdictOf(t, Evaluate(cfg, c.profile, candidates.UserPreferences{}, c.job), Experience)
			checkDimension(t, got, c.verdict, c.score)
		})
	}
}

func TestLanguagesDimension(t *testing.T) {
	for _, c := range []struct {
		name    string
		profile candidates.CandidateProfile
		job     jobs.Job
		verdict candidates.Result
		score   float64
	}{
		{"no required languages", candidates.CandidateProfile{Languages: ptr([]string{"english"})}, jobs.Job{}, candidates.Unknown, 0.5},
		{"no candidate languages", candidates.CandidateProfile{}, jobs.Job{Languages: ptr([]string{"english"})}, candidates.Unknown, 0.5},
		{"matched", candidates.CandidateProfile{Languages: ptr([]string{"english"})}, jobs.Job{Languages: ptr([]string{"English"})}, candidates.Compatible, 1},
		{"several matched", candidates.CandidateProfile{Languages: ptr([]string{"english", "french"})}, jobs.Job{Languages: ptr([]string{"French", "English"})}, candidates.Compatible, 1},
		{"missing language", candidates.CandidateProfile{Languages: ptr([]string{"english"})}, jobs.Job{Languages: ptr([]string{"spanish"})}, candidates.Incompatible, 0},
		{"one of two missing", candidates.CandidateProfile{Languages: ptr([]string{"english"})}, jobs.Job{Languages: ptr([]string{"english", "spanish"})}, candidates.Incompatible, 0},
		{"codes", candidates.CandidateProfile{Languages: ptr([]string{"en", "fr"})}, jobs.Job{Languages: ptr([]string{"english", "french"})}, candidates.Compatible, 1},
		{"native names", candidates.CandidateProfile{Languages: ptr([]string{"anglais", "français"})}, jobs.Job{Languages: ptr([]string{"Inglés", "Francés"})}, candidates.Compatible, 1},
		{"empty documented languages", candidates.CandidateProfile{Languages: ptr([]string{})}, jobs.Job{Languages: ptr([]string{"english"})}, candidates.Incompatible, 0},
		{"negated requirement ignored", candidates.CandidateProfile{Languages: ptr([]string{"english"})}, jobs.Job{Languages: ptr([]string{"english", "no Spanish"})}, candidates.Compatible, 1},
		{"all negated", candidates.CandidateProfile{Languages: ptr([]string{"english"})}, jobs.Job{Languages: ptr([]string{"sin Spanish"})}, candidates.Unknown, 0.5},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := verdictOf(t, Evaluate(DefaultConfig(), c.profile, candidates.UserPreferences{}, c.job), Languages)
			checkDimension(t, got, c.verdict, c.score)
		})
	}
}

func TestUnknownScoreIsConfigurable(t *testing.T) {
	cfg := DefaultConfig()
	cfg.UnknownScore = 0.25
	got := Evaluate(cfg, candidates.CandidateProfile{}, candidates.UserPreferences{}, jobs.Job{})
	for _, dr := range got.Dimensions {
		if dr.Verdict != candidates.Unknown || dr.Score != 0.25 {
			t.Errorf("%s = %s %v, want unknown 0.25", dr.Dimension, dr.Verdict, dr.Score)
		}
	}
	if got.Score != 25 || got.Notify || got.Rejected {
		t.Errorf("score = %d notify %t rejected %t", got.Score, got.Notify, got.Rejected)
	}
}
