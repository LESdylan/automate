package matching

import (
	"fmt"
	"slices"
	"strings"

	"github.com/univers42/jobRadar42/internal/domain/candidates"
	"github.com/univers42/jobRadar42/internal/domain/jobs"
)

func dimensionResult(d Dimension, verdict candidates.Result, score float64, reason string) DimensionResult {
	return DimensionResult{Dimension: d, Verdict: verdict, Score: score, Reason: reason}
}

func unknown(d Dimension, cfg Config, reason string) DimensionResult {
	return dimensionResult(d, candidates.Unknown, cfg.UnknownScore, reason)
}

func excludedBy(p candidates.UserPreferences, j jobs.Job) string {
	if j.CompanyID != "" && slices.Contains(p.ExcludedCompanyIDs, j.CompanyID) {
		return fmt.Sprintf("excluded company %q", j.CompanyID)
	}
	title := normalize(deref(j.Title))
	for _, keyword := range textSet(p.ExcludedTitleKeywords) {
		if strings.Contains(title, keyword) {
			return fmt.Sprintf("excluded title keyword %q", keyword)
		}
	}
	return ""
}

func evaluateCategory(cfg Config, profile candidates.CandidateProfile, job jobs.Job) DimensionResult {
	category := normalize(deref(job.Category))
	title := normalize(deref(job.Title))
	comparable := false
	if category != "" && profile.Categories != nil {
		comparable = true
		if slices.Contains(textSet(*profile.Categories), category) {
			return dimensionResult(Category, candidates.Compatible, 1, fmt.Sprintf("category %q is accepted", category))
		}
	}
	if title != "" && profile.Titles != nil {
		comparable = true
		for _, accepted := range textSet(*profile.Titles) {
			if strings.Contains(title, accepted) || strings.Contains(accepted, title) {
				return dimensionResult(Category, candidates.Compatible, 1, fmt.Sprintf("title %q matches accepted title %q", title, accepted))
			}
		}
	}
	if !comparable {
		if category == "" && title == "" {
			return unknown(Category, cfg, "no job category or title")
		}
		return unknown(Category, cfg, "no accepted categories or titles")
	}
	return dimensionResult(Category, candidates.Incompatible, 0, "job category and title are outside the accepted lists")
}

func evaluateSeniority(cfg Config, profile candidates.CandidateProfile, job jobs.Job) DimensionResult {
	if job.Seniority == nil {
		return unknown(Seniority, cfg, "no job seniority level")
	}
	jobLevel := normalize(string(*job.Seniority))
	jobRank, jobKnown := seniorityRank(jobLevel)
	if !jobKnown {
		return unknown(Seniority, cfg, "unrecognized seniority level")
	}
	if len(profile.AcceptedSeniorityLevels) > 0 {
		if slices.Contains(textSet(profile.AcceptedSeniorityLevels), jobLevel) {
			return dimensionResult(Seniority, candidates.Compatible, 1, fmt.Sprintf("job level %s is explicitly accepted", jobLevel))
		}
		return dimensionResult(Seniority, candidates.Incompatible, 0, fmt.Sprintf("job level %s is outside accepted levels", jobLevel))
	}
	if profile.Seniority == nil {
		return unknown(Seniority, cfg, "no candidate seniority level")
	}
	acceptedLevel := normalize(*profile.Seniority)
	acceptedRank, acceptedKnown := seniorityRank(acceptedLevel)
	if !acceptedKnown {
		return unknown(Seniority, cfg, "unrecognized seniority level")
	}
	if jobRank <= acceptedRank {
		return dimensionResult(Seniority, candidates.Compatible, 1, fmt.Sprintf("job level %s is at or below accepted level %s", jobLevel, acceptedLevel))
	}
	return dimensionResult(Seniority, candidates.Incompatible, 0, fmt.Sprintf("job level %s is above accepted level %s", jobLevel, acceptedLevel))
}

func evaluateEmploymentType(cfg Config, preferences candidates.UserPreferences, job jobs.Job) DimensionResult {
	if job.EmploymentType == nil {
		return unknown(EmploymentType, cfg, "no job employment type")
	}
	if preferences.EmploymentTypes == nil {
		return unknown(EmploymentType, cfg, "no accepted employment types")
	}
	kind := normalize(string(*job.EmploymentType))
	if slices.Contains(textSet(*preferences.EmploymentTypes), kind) {
		return dimensionResult(EmploymentType, candidates.Compatible, 1, fmt.Sprintf("employment type %s is accepted", kind))
	}
	return dimensionResult(EmploymentType, candidates.Incompatible, 0, fmt.Sprintf("employment type %s is not accepted", kind))
}

func evaluateGeography(cfg Config, profile candidates.CandidateProfile, preferences candidates.UserPreferences, job jobs.Job) DimensionResult {
	cities := textSet(derefStrings(job.Location))
	country := normalize(deref(job.Country))
	var acceptedLocations, acceptedCountries, eligibility []string
	if preferences.Locations != nil {
		acceptedLocations = textSet(*preferences.Locations)
	}
	if profile.Countries != nil {
		acceptedCountries = textSet(*profile.Countries)
	}
	if profile.RemoteEligibility != nil {
		eligibility = textSet(*profile.RemoteEligibility)
	}
	hasLocation := len(cities) > 0 || country != ""
	hasAcceptedPlaces := preferences.Locations != nil || profile.Countries != nil
	if !hasLocation && job.RemotePolicy == nil {
		return unknown(Geography, cfg, "no job location or remote policy")
	}
	if job.RemotePolicy != nil && preferences.RemotePolicies != nil {
		policy := normalize(string(*job.RemotePolicy))
		if !slices.Contains(textSet(*preferences.RemotePolicies), policy) {
			return dimensionResult(Geography, candidates.Incompatible, 0, fmt.Sprintf("remote policy %s is not accepted", policy))
		}
	}
	if hasLocation && hasAcceptedPlaces {
		for _, city := range cities {
			if slices.Contains(acceptedLocations, city) || slices.Contains(acceptedCountries, city) {
				return dimensionResult(Geography, candidates.Compatible, 1, fmt.Sprintf("location %s is accepted", city))
			}
		}
		if country != "" && (slices.Contains(acceptedLocations, country) || slices.Contains(acceptedCountries, country)) {
			return dimensionResult(Geography, candidates.Compatible, 1, fmt.Sprintf("country %s is accepted", country))
		}
	}
	if job.RemotePolicy != nil && *job.RemotePolicy == jobs.Remote {
		restrictions := textSet(derefStrings(job.RemoteEligibilityRestrictions))
		if len(restrictions) == 0 {
			if len(eligibility) == 0 {
				return dimensionResult(Geography, candidates.Compatible, 1, "remote job without eligibility restrictions")
			}
			return unknown(Geography, cfg, "remote job without eligibility restrictions; candidate requires confirmed eligibility")
		}
		if len(eligibility) == 0 && len(acceptedCountries) == 0 {
			return unknown(Geography, cfg, "remote eligibility restrictions without candidate evidence")
		}
		for _, region := range restrictions {
			if slices.Contains(eligibility, region) || slices.Contains(acceptedCountries, region) {
				return dimensionResult(Geography, candidates.Compatible, 1, fmt.Sprintf("remote eligibility region %s is accepted", region))
			}
		}
		return dimensionResult(Geography, candidates.Incompatible, 0, fmt.Sprintf("remote eligibility restricted to %s", strings.Join(restrictions, ", ")))
	}
	if job.RemotePolicy != nil && (*job.RemotePolicy == jobs.Onsite || *job.RemotePolicy == jobs.Hybrid) && hasLocation && hasAcceptedPlaces {
		place := fmt.Sprintf("%s job in %s is outside accepted places", *job.RemotePolicy, strings.Join(locationEvidence(cities, country), ", "))
		switch {
		case !preferences.AcceptsRelocation:
			return dimensionResult(Geography, candidates.Incompatible, 0, place+" and the candidate declines relocation")
		case job.RelocationSupport == nil:
			return unknown(Geography, cfg, place+" and relocation support is unknown")
		case !*job.RelocationSupport:
			return dimensionResult(Geography, candidates.Incompatible, 0, place+" and offers no relocation support")
		default:
			return dimensionResult(Geography, candidates.Compatible, 0.75, place+" with accepted relocation support")
		}
	}
	if !hasLocation {
		return unknown(Geography, cfg, "no job location")
	}
	if !hasAcceptedPlaces {
		return unknown(Geography, cfg, "no accepted locations or countries")
	}
	return unknown(Geography, cfg, "job location is outside accepted places and the remote policy is unknown")
}

func locationEvidence(cities []string, country string) []string {
	out := append([]string(nil), cities...)
	if country != "" {
		out = append(out, country)
	}
	return out
}

func evaluateSkills(cfg Config, profile candidates.CandidateProfile, job jobs.Job) (DimensionResult, []string, []string) {
	canonical := skillResolver(profile.SkillAliases)
	required, requiredIgnored := mandatory(derefStrings(job.RequiredSkills), canonical)
	preferredAll, preferredIgnored := mandatory(derefStrings(job.PreferredSkills), canonical)
	preferred := difference(preferredAll, required)
	ignored := union(requiredIgnored, preferredIgnored)
	if len(required) == 0 && len(preferred) == 0 {
		reason := "no listed skills"
		if len(ignored) > 0 {
			reason = "no mandatory skills; negated requirements ignored: " + strings.Join(ignored, ", ")
		}
		return unknown(Skills, cfg, reason), nil, nil
	}
	var spoken map[string]bool
	if profile.Skills != nil {
		spoken = membership(normalizedSet(*profile.Skills, canonical))
	}
	matchedRequired, missingRequired := partition(required, spoken)
	matchedPreferred, missingPreferred := partition(preferred, spoken)
	matched := union(matchedRequired, matchedPreferred)
	missing := union(missingRequired, missingPreferred)
	reason := fmt.Sprintf("matched %d of %d required and %d of %d preferred skills", len(matchedRequired), len(required), len(matchedPreferred), len(preferred))
	if len(ignored) > 0 {
		reason += "; negated requirements ignored: " + strings.Join(ignored, ", ")
	}
	if profile.Skills == nil {
		return unknown(Skills, cfg, "no candidate skills documented; "+reason), matched, missing
	}
	if len(missingRequired) > 0 {
		return dimensionResult(Skills, candidates.Incompatible, 0, reason), matched, missing
	}
	score := float64(2*len(matchedRequired)+len(matchedPreferred)) / float64(2*len(required)+len(preferred))
	return dimensionResult(Skills, candidates.Compatible, score, reason), matched, missing
}

func evaluateExperience(cfg Config, profile candidates.CandidateProfile, job jobs.Job) DimensionResult {
	if job.ExperienceMinYears == nil {
		return unknown(Experience, cfg, "no stated minimum experience")
	}
	if profile.ExperienceYears == nil {
		return unknown(Experience, cfg, "no candidate experience")
	}
	required, have := *job.ExperienceMinYears, *profile.ExperienceYears
	if required <= have {
		return dimensionResult(Experience, candidates.Compatible, 1, fmt.Sprintf("required %s years is within candidate %s years", years(required), years(have)))
	}
	gap := required - have
	tolerance := float64(cfg.ExperienceTolerance)
	if tolerance > 0 && gap <= tolerance {
		return dimensionResult(Experience, candidates.Compatible, 1-gap/tolerance, fmt.Sprintf("required %s years exceeds candidate %s years by %s within tolerance %d", years(required), years(have), years(gap), cfg.ExperienceTolerance))
	}
	return dimensionResult(Experience, candidates.Incompatible, 0, fmt.Sprintf("required %s years exceeds candidate %s years by %s above tolerance %d", years(required), years(have), years(gap), cfg.ExperienceTolerance))
}

func evaluateLanguages(cfg Config, profile candidates.CandidateProfile, job jobs.Job) DimensionResult {
	required, ignored := mandatory(derefStrings(job.Languages), canonicalLanguage)
	if len(required) == 0 {
		if len(ignored) > 0 {
			return unknown(Languages, cfg, "no mandatory languages; negated requirements ignored: "+strings.Join(ignored, ", "))
		}
		return unknown(Languages, cfg, "no required languages")
	}
	if profile.Languages == nil {
		return unknown(Languages, cfg, "no candidate languages")
	}
	matched, missing := partition(required, membership(languageSet(*profile.Languages)))
	if len(missing) > 0 {
		return dimensionResult(Languages, candidates.Incompatible, 0, "missing required languages: "+strings.Join(missing, ", "))
	}
	return dimensionResult(Languages, candidates.Compatible, 1, "required languages matched: "+strings.Join(matched, ", "))
}
