package matching

import (
	"slices"
	"strings"

	"github.com/LESdylan/automate/internal/domain/candidates"
	"github.com/LESdylan/automate/internal/domain/jobs"
	normalizer "github.com/LESdylan/automate/internal/domain/normalize"
)

type prefilter struct {
	levels, categories, places, policies         map[string]bool
	placeCodes, countryCodes                     map[string]bool
	titles                                       [][]string
	countries, eligibility                       []string
	filterLevels, filterCategories, filterTitles bool
	filterPolicies, filterPlaces, relocates      bool
	cfg                                          Config
}

func Prefilter(cfg Config, profile candidates.CandidateProfile, preferences candidates.UserPreferences) func(jobs.Job) bool {
	if cfg.Validate() != nil {
		return func(jobs.Job) bool { return true }
	}
	f := prefilter{cfg: cfg, relocates: preferences.AcceptsRelocation}
	if slices.Contains(cfg.HardDimensions, Seniority) {
		f.levels = membership(textSet(profile.AcceptedSeniorityLevels))
		f.filterLevels = len(profile.AcceptedSeniorityLevels) > 0
	}
	if slices.Contains(cfg.HardDimensions, Category) {
		f.categories = membership(textSet(derefStrings(profile.Categories)))
		f.filterCategories, f.filterTitles = profile.Categories != nil, profile.Titles != nil
		for _, title := range textSet(derefStrings(profile.Titles)) {
			if tokens := titleTokens(title); len(tokens) > 0 {
				f.titles = append(f.titles, tokens)
			}
		}
	}
	if slices.Contains(cfg.HardDimensions, Geography) {
		locations := textSet(derefStrings(preferences.Locations))
		f.countries = textSet(derefStrings(profile.Countries))
		f.eligibility = textSet(derefStrings(profile.RemoteEligibility))
		f.places = membership(append(slices.Clone(locations), f.countries...))
		f.placeCodes = membership(countryCodes(f.countries))
		f.countryCodes = membership(countryCodes(append(slices.Clone(locations), f.countries...)))
		f.policies = membership(textSet(derefStrings(preferences.RemotePolicies)))
		f.filterPolicies = preferences.RemotePolicies != nil
		f.filterPlaces = preferences.Locations != nil || profile.Countries != nil
	}
	return f.keep
}

func (f prefilter) keep(job jobs.Job) bool {
	return f.keepLevel(job) && f.keepPolicy(job) && f.keepRole(job) && f.keepPlace(job)
}

func (f prefilter) keepLevel(job jobs.Job) bool {
	if !f.filterLevels || job.Seniority == nil {
		return true
	}
	level := normalize(string(*job.Seniority))
	if f.levels[level] {
		return true
	}
	_, known := seniorityRank(level)
	return !known
}

func (f prefilter) keepPolicy(job jobs.Job) bool {
	return !f.filterPolicies || job.RemotePolicy == nil || f.policies[normalize(string(*job.RemotePolicy))]
}

func (f prefilter) keepRole(job jobs.Job) bool {
	hasComparable := false
	if category := normalize(deref(job.Category)); f.filterCategories && category != "" {
		if f.categories[category] {
			return true
		}
		hasComparable = true
	}
	if title := normalize(deref(job.Title)); f.filterTitles && title != "" {
		have := titleTokens(title)
		for _, want := range f.titles {
			if containsAll(have, want) {
				return true
			}
		}
		hasComparable = true
	}
	return !hasComparable
}

func (f prefilter) keepPlace(job jobs.Job) bool {
	if job.RemotePolicy == nil {
		return true
	}
	switch *job.RemotePolicy {
	case jobs.Remote:
		return f.keepRemote(job)
	case jobs.Onsite, jobs.Hybrid:
		return f.keepOnsite(job)
	default:
		return true
	}
}

func (f prefilter) keepRemote(job jobs.Job) bool {
	if len(f.countries) == 0 && len(f.eligibility) == 0 {
		return true
	}
	restrictions := textSet(derefStrings(job.RemoteEligibilityRestrictions))
	if len(restrictions) == 0 || f.acceptsPlace(job) {
		return true
	}
	return remoteRestrictionVerdict(f.cfg, restrictions, f.countries, f.eligibility).Verdict != candidates.Incompatible
}

func (f prefilter) keepOnsite(job jobs.Job) bool {
	if !f.filterPlaces || f.relocates && (job.RelocationSupport == nil || *job.RelocationSupport) {
		return true
	}
	if normalize(deref(job.Country)) == "" && len(textSet(derefStrings(job.Location))) == 0 {
		return true
	}
	return f.acceptsPlace(job)
}

func (f prefilter) acceptsPlace(job jobs.Job) bool {
	if country := normalize(deref(job.Country)); country != "" {
		if f.places[country] || knownCode(f.countryCodes, country) {
			return true
		}
	}
	for _, location := range derefStrings(job.Location) {
		for _, part := range strings.Split(normalize(location), ",") {
			if part = normalize(part); part != "" && (f.places[part] || knownCode(f.placeCodes, part)) {
				return true
			}
		}
	}
	return false
}

func knownCode(codes map[string]bool, place string) bool {
	if len(codes) == 0 {
		return false
	}
	code, known := normalizer.CountryOf(place)
	return known && codes[code]
}
