package matching

import (
	"math/rand/v2"
	"testing"

	"github.com/LESdylan/automate/internal/domain/candidates"
	"github.com/LESdylan/automate/internal/domain/jobs"
)

type prefilterSource struct{ *rand.PCG }

func (r prefilterSource) IntN(n int) int { return int(r.Uint64()>>33) % n }

func (r prefilterSource) pick(values []string) string { return values[r.IntN(len(values))] }

func (r prefilterSource) list(values []string, limit int) []string {
	out := make([]string, 0, limit)
	for range r.IntN(limit + 1) {
		out = append(out, r.pick(values))
	}
	return out
}

func (r prefilterSource) optional(values []string, limit int) *[]string {
	if r.IntN(3) == 0 {
		return nil
	}
	return new(r.list(values, limit))
}

func (r prefilterSource) text(values []string) *string {
	if r.IntN(5) == 0 {
		return nil
	}
	return new(r.pick(values))
}

func prefilterVocabulary() map[string][]string {
	return map[string][]string{
		"titles":     {"Backend Engineer", "Back-end Developer", "Développeur Full Stack", "Senior Data Scientist", "engineer", "Product Manager", "  ", "", "C++ Programmer", "!!!", "Ingénieur DevOps", "DATA engineer"},
		"categories": {"Backend", "backend", "Data", "Produit", "", " ", "données"},
		"levels":     {"intern", "entry", "junior", "associate", "mid", "senior", "staff", "principal", "Senior ", "unheard", ""},
		"places":     {"France", "FR", "Paris", "Paris, France", "Berlin, DE", "Germany", "Lyon", "Atlantis", "", ",", "United Kingdom", "uk", "Madrid, España", "Remote"},
		"regions":    {"EU", "Europe", "EMEA", "FR", "France", "US", "United States", "Worldwide", "Atlantis", "", "Germany"},
		"policies":   {"remote", "hybrid", "onsite", "Remote ", "elsewhere"},
		"languages":  {"English", "French", "fr", "German", "english not required"},
	}
}

func generatedProfile(r prefilterSource, words map[string][]string) (candidates.CandidateProfile, candidates.UserPreferences) {
	profile := candidates.CandidateProfile{
		UserID:                  "u1",
		AcceptedSeniorityLevels: r.list(words["levels"], 4),
		Categories:              r.optional(words["categories"], 3),
		Titles:                  r.optional(words["titles"], 4),
		Countries:               r.optional(words["places"], 3),
		RemoteEligibility:       r.optional(words["regions"], 3),
		Languages:               r.optional(words["languages"], 3),
		Seniority:               r.text(words["levels"]),
	}
	prefs := candidates.UserPreferences{
		UserID:                "u1",
		Locations:             r.optional(words["places"], 3),
		RemotePolicies:        r.optional(words["policies"], 3),
		AcceptsRelocation:     r.IntN(2) == 0,
		ExcludedTitleKeywords: r.list([]string{"senior", "manager"}, 1),
	}
	return profile, prefs
}

func generatedJob(r prefilterSource, words map[string][]string) jobs.Job {
	job := jobs.Job{
		CompanyID:                     "c1",
		Title:                         r.text(words["titles"]),
		Category:                      r.text(words["categories"]),
		Country:                       r.text(words["places"]),
		Location:                      r.optional(words["places"], 3),
		RemoteEligibilityRestrictions: r.optional(words["regions"], 3),
		Languages:                     r.optional(words["languages"], 2),
	}
	if level := r.text(words["levels"]); level != nil {
		job.Seniority = new(jobs.Seniority(*level))
	}
	if policy := r.text(words["policies"]); policy != nil {
		job.RemotePolicy = new(jobs.RemotePolicy(*policy))
	}
	if r.IntN(3) > 0 {
		job.RelocationSupport = new(r.IntN(2) == 0)
	}
	return job
}

func TestPrefilterNeverSkipsAnAcceptableJob(t *testing.T) {
	r := prefilterSource{rand.NewPCG(42, 1001)}
	words := prefilterVocabulary()
	configs := []Config{DefaultConfig(), DefaultConfig(), DefaultConfig(), DefaultConfig()}
	configs[1].HardDimensions = nil
	configs[2].HardDimensions = []Dimension{Geography}
	configs[3].NotifyThreshold = 101
	pool := make([]jobs.Job, 200)
	for i := range pool {
		pool[i] = generatedJob(r, words)
	}
	skipped, rejected := 0, 0
	for range 300 {
		profile, prefs := generatedProfile(r, words)
		for i, cfg := range configs {
			s, rej := checkPrefilterConfig(t, i, cfg, profile, prefs, pool)
			skipped += s
			rejected += rej
		}
	}
	if skipped < 5000 {
		t.Fatalf("the generated set exercised only %d skips (%d rejections were left to the evaluation)", skipped, rejected)
	}
}

func checkPrefilterConfig(t *testing.T, cfgIdx int, cfg Config, profile candidates.CandidateProfile, prefs candidates.UserPreferences, pool []jobs.Job) (skipped, rejected int) {
	t.Helper()
	keep := Prefilter(cfg, profile, prefs)
	for _, job := range pool {
		result := Evaluate(cfg, profile, prefs, job)
		if keep(job) {
			if cfgIdx == 0 && result.Rejected {
				rejected++
			}
			continue
		}
		if !result.Rejected {
			t.Fatalf("config %d skipped an acceptable job\nprofile %+v\npreferences %+v\njob %+v\nresult %+v", cfgIdx, profile, prefs, job, result)
		}
		if cfgIdx == 0 {
			skipped++
		}
	}
	return skipped, rejected
}

func TestPrefilterConstraints(t *testing.T) {
	base := jobs.Job{Title: new("Backend Engineer"), Category: new("backend"), Seniority: new(jobs.Junior), Country: new("FR"), RemotePolicy: new(jobs.Onsite)}
	remoteUS := base
	remoteUS.Country, remoteUS.RemotePolicy, remoteUS.RemoteEligibilityRestrictions = nil, new(jobs.Remote), new([]string{"US"})
	for _, tc := range []struct {
		name    string
		profile candidates.CandidateProfile
		prefs   candidates.UserPreferences
		job     jobs.Job
		keep    bool
	}{
		{"no constraints", candidates.CandidateProfile{}, candidates.UserPreferences{}, base, true},
		{"level accepted", candidates.CandidateProfile{AcceptedSeniorityLevels: []string{"Junior"}}, candidates.UserPreferences{}, base, true},
		{"level refused", candidates.CandidateProfile{AcceptedSeniorityLevels: []string{"senior"}}, candidates.UserPreferences{}, base, false},
		{"title accepted", candidates.CandidateProfile{Titles: new([]string{"backend developer"})}, candidates.UserPreferences{}, base, true},
		{"title refused", candidates.CandidateProfile{Titles: new([]string{"data engineer"})}, candidates.UserPreferences{}, base, false},
		{"category rescues title", candidates.CandidateProfile{Titles: new([]string{"data engineer"}), Categories: new([]string{"Backend"})}, candidates.UserPreferences{}, base, true},
		{"category refused", candidates.CandidateProfile{Categories: new([]string{"data"})}, candidates.UserPreferences{}, base, false},
		{"country accepted", candidates.CandidateProfile{Countries: new([]string{"France"})}, candidates.UserPreferences{}, base, true},
		{"country refused", candidates.CandidateProfile{Countries: new([]string{"DE"})}, candidates.UserPreferences{}, base, false},
		{"relocation unknown", candidates.CandidateProfile{Countries: new([]string{"DE"})}, candidates.UserPreferences{AcceptsRelocation: true}, base, true},
		{"remote accepted", candidates.CandidateProfile{RemoteEligibility: new([]string{"US"})}, candidates.UserPreferences{}, remoteUS, true},
		{"remote refused", candidates.CandidateProfile{RemoteEligibility: new([]string{"FR"})}, candidates.UserPreferences{}, remoteUS, false},
		{"remote policy refused", candidates.CandidateProfile{}, candidates.UserPreferences{RemotePolicies: new([]string{"remote"})}, base, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := Prefilter(DefaultConfig(), tc.profile, tc.prefs)(tc.job); got != tc.keep {
				t.Errorf("keep = %v, want %v", got, tc.keep)
			}
			if rejected := Evaluate(DefaultConfig(), tc.profile, tc.prefs, tc.job).Rejected; rejected == tc.keep {
				t.Errorf("evaluation rejected = %v", rejected)
			}
		})
	}
}

func benchmarkUsers(b *testing.B) ([]candidates.CandidateProfile, []candidates.UserPreferences, []jobs.Job) {
	b.Helper()
	r := prefilterSource{rand.NewPCG(42, 500)}
	titles := []string{"Backend Engineer", "Data Engineer", "Frontend Engineer", "Product Manager", "Site Reliability Engineer", "Machine Learning Engineer", "Account Executive", "Security Engineer"}
	levels := []string{"intern", "junior", "mid", "senior", "staff"}
	countries := []string{"FR", "DE", "ES", "US", "GB"}
	skills := []string{"go", "python", "sql", "react", "kubernetes", "aws", "java", "rust"}
	profiles, prefs := make([]candidates.CandidateProfile, 50), make([]candidates.UserPreferences, 50)
	for i := range profiles {
		profiles[i] = candidates.CandidateProfile{
			UserID:                  "u",
			AcceptedSeniorityLevels: []string{levels[i%5], levels[(i+1)%5]},
			Titles:                  new([]string{titles[i%8], titles[(i+3)%8]}),
			Countries:               new([]string{countries[i%5]}),
			RemoteEligibility:       new([]string{countries[i%5]}),
			Skills:                  new([]string{skills[i%8], skills[(i+1)%8], skills[(i+2)%8]}),
			Languages:               new([]string{"english"}),
			ExperienceYears:         new(float64(i % 10)),
		}
		prefs[i] = candidates.UserPreferences{UserID: "u"}
	}
	pool := make([]jobs.Job, 500)
	for i := range pool {
		country := r.pick(countries)
		pool[i] = jobs.Job{
			CompanyID:          "c1",
			Title:              new(r.pick(titles)),
			Seniority:          new(jobs.Seniority(r.pick(levels))),
			Country:            new(country),
			Location:           new([]string{"City, " + country}),
			RemotePolicy:       new([]jobs.RemotePolicy{jobs.Remote, jobs.Hybrid, jobs.Onsite}[r.IntN(3)]),
			RequiredSkills:     new([]string{r.pick(skills), r.pick(skills), r.pick(skills)}),
			PreferredSkills:    new([]string{r.pick(skills)}),
			Languages:          new([]string{"english"}),
			ExperienceMinYears: new(float64(r.IntN(8))),
		}
	}
	return profiles, prefs, pool
}

func BenchmarkMatchUsers(b *testing.B) {
	profiles, prefs, pool := benchmarkUsers(b)
	cfg := DefaultConfig()
	for _, filtered := range []bool{false, true} {
		name := "evaluate-only"
		if filtered {
			name = "prefilter"
		}
		b.Run(name, func(b *testing.B) {
			runMatchBenchmark(b, cfg, profiles, prefs, pool, filtered)
		})
	}
}

func runMatchBenchmark(b *testing.B, cfg Config, profiles []candidates.CandidateProfile, prefs []candidates.UserPreferences, pool []jobs.Job, filtered bool) {
	b.Helper()
	b.ReportAllocs()
	evaluated := 0
	for b.Loop() {
		evaluated = 0
		for u := range profiles {
			keep := func(jobs.Job) bool { return true }
			if filtered {
				keep = Prefilter(cfg, profiles[u], prefs[u])
			}
			for _, job := range pool {
				if keep(job) {
					Evaluate(cfg, profiles[u], prefs[u], job)
					evaluated++
				}
			}
		}
	}
	b.ReportMetric(float64(evaluated), "evaluations/op")
}
