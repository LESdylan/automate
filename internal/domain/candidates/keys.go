package candidates

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/LESdylan/automate/internal/domain/jobs"
)

const (
	MaxKeyValues   = 60
	MaxKeyValueLen = 80
)

type keySpec struct {
	name      string
	inProfile bool
	single    bool
	read      func(CandidateProfile, UserPreferences) []string
	write     func(*CandidateProfile, *UserPreferences, []string)
	normalize func(string) (string, error)
	copy      func(*CandidateProfile, *UserPreferences, CandidateProfile, UserPreferences)
}

var searchKeySpecs = []keySpec{
	{
		name:      "titles",
		inProfile: true,
		read:      func(p CandidateProfile, _ UserPreferences) []string { return derefSlice(p.Titles) },
		write:     func(p *CandidateProfile, _ *UserPreferences, v []string) { p.Titles = optionalList(v) },
		normalize: normalizeTextValue,
		copy: func(dp *CandidateProfile, _ *UserPreferences, sp CandidateProfile, _ UserPreferences) {
			dp.Titles = clonePtrSlice(sp.Titles)
		},
	},
	{
		name:      "levels",
		inProfile: true,
		read:      func(p CandidateProfile, _ UserPreferences) []string { return slices.Clone(p.AcceptedSeniorityLevels) },
		write:     func(p *CandidateProfile, _ *UserPreferences, v []string) { p.AcceptedSeniorityLevels = v },
		normalize: normalizeSeniorityValue,
		copy: func(dp *CandidateProfile, _ *UserPreferences, sp CandidateProfile, _ UserPreferences) {
			dp.AcceptedSeniorityLevels = slices.Clone(sp.AcceptedSeniorityLevels)
		},
	},
	{
		name:      "skills",
		inProfile: true,
		read:      func(p CandidateProfile, _ UserPreferences) []string { return derefSlice(p.Skills) },
		write:     func(p *CandidateProfile, _ *UserPreferences, v []string) { p.Skills = optionalList(v) },
		normalize: normalizeTextValue,
		copy: func(dp *CandidateProfile, _ *UserPreferences, sp CandidateProfile, _ UserPreferences) {
			dp.Skills = clonePtrSlice(sp.Skills)
		},
	},
	{
		name:      "countries",
		inProfile: true,
		read:      func(p CandidateProfile, _ UserPreferences) []string { return derefSlice(p.Countries) },
		write:     func(p *CandidateProfile, _ *UserPreferences, v []string) { p.Countries = optionalList(v) },
		normalize: normalizeTextValue,
		copy: func(dp *CandidateProfile, _ *UserPreferences, sp CandidateProfile, _ UserPreferences) {
			dp.Countries = clonePtrSlice(sp.Countries)
		},
	},
	{
		name:      "places",
		inProfile: false,
		read:      func(_ CandidateProfile, pr UserPreferences) []string { return derefSlice(pr.Locations) },
		write:     func(_ *CandidateProfile, pr *UserPreferences, v []string) { pr.Locations = optionalList(v) },
		normalize: normalizeTextValue,
		copy: func(_ *CandidateProfile, dpr *UserPreferences, _ CandidateProfile, spr UserPreferences) {
			dpr.Locations = clonePtrSlice(spr.Locations)
		},
	},
	{
		name:      "remote",
		inProfile: false,
		read:      func(_ CandidateProfile, pr UserPreferences) []string { return derefSlice(pr.RemotePolicies) },
		write:     func(_ *CandidateProfile, pr *UserPreferences, v []string) { pr.RemotePolicies = optionalList(v) },
		normalize: normalizeRemoteValue,
		copy: func(_ *CandidateProfile, dpr *UserPreferences, _ CandidateProfile, spr UserPreferences) {
			dpr.RemotePolicies = clonePtrSlice(spr.RemotePolicies)
		},
	},
	{
		name:      "exclude",
		inProfile: false,
		read:      func(_ CandidateProfile, pr UserPreferences) []string { return slices.Clone(pr.ExcludedTitleKeywords) },
		write:     func(_ *CandidateProfile, pr *UserPreferences, v []string) { pr.ExcludedTitleKeywords = v },
		normalize: normalizeTextValue,
		copy: func(_ *CandidateProfile, dpr *UserPreferences, _ CandidateProfile, spr UserPreferences) {
			dpr.ExcludedTitleKeywords = slices.Clone(spr.ExcludedTitleKeywords)
		},
	},
	{
		name:   "threshold",
		single: true,
		read: func(_ CandidateProfile, pr UserPreferences) []string {
			return []string{strconv.FormatFloat(pr.Threshold, 'f', -1, 64)}
		},
		write: func(_ *CandidateProfile, pr *UserPreferences, v []string) {
			n, _ := strconv.ParseFloat(v[0], 64)
			pr.Threshold = n
		},
		normalize: normalizeThresholdValue,
		copy: func(_ *CandidateProfile, dpr *UserPreferences, _ CandidateProfile, spr UserPreferences) {
			dpr.Threshold = spr.Threshold
		},
	},
}

func SearchKeys() []string {
	out := make([]string, len(searchKeySpecs))
	for i, s := range searchKeySpecs {
		out[i] = s.name
	}
	return out
}

func IsSearchKey(name string) bool {
	_, ok := lookupKey(name)
	return ok
}

func IsProfileKey(name string) bool {
	s, ok := lookupKey(name)
	return ok && s.inProfile
}

func ReadKey(profile CandidateProfile, prefs UserPreferences, key string) ([]string, error) {
	s, ok := lookupKey(key)
	if !ok {
		return nil, fmt.Errorf("unknown key %q", key)
	}
	return s.read(profile, prefs), nil
}

func ApplyKey(profile CandidateProfile, prefs UserPreferences, key, verb string, values []string) (CandidateProfile, UserPreferences, error) {
	s, ok := lookupKey(key)
	if !ok {
		return profile, prefs, fmt.Errorf("unknown key %q", key)
	}
	if s.single && verb != "set" {
		return profile, prefs, fmt.Errorf("key %q supports only set and reset", s.name)
	}
	if verb != "add" && verb != "remove" && verb != "set" {
		return profile, prefs, fmt.Errorf("unknown verb %q: expected add, remove, set or reset", verb)
	}
	if len(values) == 0 {
		return profile, prefs, errors.New("at least one value is required")
	}
	if s.single && len(values) != 1 {
		return profile, prefs, fmt.Errorf("key %q requires a single number from 1 to 100", s.name)
	}
	current := s.read(profile, prefs)
	next, err := changedValues(s, current, verb, values)
	if err != nil {
		return profile, prefs, err
	}
	if slices.Equal(current, next) {
		return profile, prefs, fmt.Errorf("nothing to change in %s", s.name)
	}
	if len(next) > MaxKeyValues {
		return profile, prefs, fmt.Errorf("at most %d values are allowed per key", MaxKeyValues)
	}
	s.write(&profile, &prefs, next)
	if s.inProfile {
		profile.ChatKeys = appendUnique(profile.ChatKeys, s.name)
	} else {
		prefs.ChatKeys = appendUnique(prefs.ChatKeys, s.name)
	}
	return profile, prefs, nil
}

func changedValues(s keySpec, current []string, verb string, values []string) ([]string, error) {
	clean := make([]string, 0, len(values))
	for _, raw := range values {
		v, err := s.normalize(raw)
		if err != nil {
			return nil, err
		}
		clean = append(clean, v)
	}
	switch verb {
	case "add":
		return mergeUnique(current, clean), nil
	case "set":
		return mergeUnique(nil, clean), nil
	default:
		return removeMatching(current, clean), nil
	}
}

func CopyKey(dstProfile CandidateProfile, dstPrefs UserPreferences, srcProfile CandidateProfile, srcPrefs UserPreferences, key string) (CandidateProfile, UserPreferences, error) {
	s, ok := lookupKey(key)
	if !ok {
		return dstProfile, dstPrefs, fmt.Errorf("unknown key %q", key)
	}
	s.copy(&dstProfile, &dstPrefs, srcProfile, srcPrefs)
	return dstProfile, dstPrefs, nil
}

func ResetKey(profile CandidateProfile, prefs UserPreferences, cfgProfile CandidateProfile, cfgPrefs UserPreferences, key string) (CandidateProfile, UserPreferences, error) {
	s, ok := lookupKey(key)
	if !ok {
		return profile, prefs, fmt.Errorf("unknown key %q", key)
	}
	s.copy(&profile, &prefs, cfgProfile, cfgPrefs)
	if s.inProfile {
		profile.ChatKeys = removeString(profile.ChatKeys, s.name)
	} else {
		prefs.ChatKeys = removeString(prefs.ChatKeys, s.name)
	}
	return profile, prefs, nil
}

func lookupKey(name string) (keySpec, bool) {
	for _, s := range searchKeySpecs {
		if s.name == name {
			return s, true
		}
	}
	return keySpec{}, false
}

func validateChatKeys(keys []string, inProfile bool) error {
	seen := make(map[string]struct{}, len(keys))
	for _, k := range keys {
		s, ok := lookupKey(k)
		if !ok || s.inProfile != inProfile {
			return fmt.Errorf("unknown chat key %q", k)
		}
		if _, dup := seen[k]; dup {
			return fmt.Errorf("duplicate chat key %q", k)
		}
		seen[k] = struct{}{}
	}
	return nil
}

func normalizeTextValue(raw string) (string, error) {
	v := strings.TrimSpace(raw)
	n := utf8.RuneCountInString(v)
	if n < 1 || n > MaxKeyValueLen {
		return "", fmt.Errorf("each value must be 1 to %d characters", MaxKeyValueLen)
	}
	for _, r := range v {
		if unicode.IsControl(r) {
			return "", errors.New("values cannot contain control characters")
		}
	}
	return v, nil
}

func normalizeSeniorityValue(raw string) (string, error) {
	v, err := normalizeTextValue(raw)
	if err != nil {
		return "", err
	}
	lower := strings.ToLower(v)
	switch jobs.Seniority(lower) {
	case jobs.Intern, jobs.Entry, jobs.Junior, jobs.Associate, jobs.Mid, jobs.Senior,
		jobs.Lead, jobs.Staff, jobs.Principal, jobs.Manager, jobs.Director, jobs.Executive:
		return lower, nil
	default:
		return "", fmt.Errorf("unknown seniority level %q", v)
	}
}

func normalizeRemoteValue(raw string) (string, error) {
	v, err := normalizeTextValue(raw)
	if err != nil {
		return "", err
	}
	lower := strings.ToLower(v)
	if !validRemotePolicy(lower) {
		return "", fmt.Errorf("unknown remote policy %q: expected remote, hybrid or onsite", v)
	}
	return lower, nil
}

func normalizeThresholdValue(raw string) (string, error) {
	v, err := normalizeTextValue(raw)
	if err != nil {
		return "", err
	}
	n, err := strconv.ParseFloat(v, 64)
	if err != nil || math.IsNaN(n) || n < 1 || n > 100 {
		return "", errors.New("threshold must be a number from 1 to 100")
	}
	return strconv.FormatFloat(n, 'f', -1, 64), nil
}

func mergeUnique(base, add []string) []string {
	out := slices.Clone(base)
	for _, v := range add {
		if !containsFold(out, v) {
			out = append(out, v)
		}
	}
	return out
}

func removeMatching(base, remove []string) []string {
	out := make([]string, 0, len(base))
	for _, v := range base {
		if !containsFold(remove, v) {
			out = append(out, v)
		}
	}
	return out
}

func containsFold(list []string, target string) bool {
	for _, item := range list {
		if strings.EqualFold(item, target) {
			return true
		}
	}
	return false
}

func appendUnique(list []string, item string) []string {
	if slices.Contains(list, item) {
		return list
	}
	return append(slices.Clone(list), item)
}

func removeString(list []string, item string) []string {
	out := make([]string, 0, len(list))
	for _, v := range list {
		if v != item {
			out = append(out, v)
		}
	}
	return out
}

func optionalList(v []string) *[]string {
	if len(v) == 0 {
		return nil
	}
	return &v
}

func derefSlice(v *[]string) []string {
	if v == nil {
		return nil
	}
	return slices.Clone(*v)
}

func clonePtrSlice(v *[]string) *[]string {
	if v == nil {
		return nil
	}
	return new(slices.Clone(*v))
}
