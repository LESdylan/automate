package matching

import (
	"fmt"
	"slices"
	"strings"

	"github.com/LESdylan/automate/internal/domain/candidates"
	normalizer "github.com/LESdylan/automate/internal/domain/normalize"
)

func locationParts(value string) []string {
	var out []string
	for _, part := range strings.Split(value, ",") {
		if p := normalize(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func sameCountry(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if a == b {
		return true
	}
	left, leftKnown := normalizer.CountryOf(a)
	right, rightKnown := normalizer.CountryOf(b)
	return leftKnown && rightKnown && left == right
}

func containsCountry(values []string, place string) bool {
	for _, value := range values {
		if sameCountry(place, value) {
			return true
		}
	}
	return false
}

func countryCodes(values []string) []string {
	var out []string
	for _, value := range values {
		if code, ok := normalizer.CountryOf(value); ok && !slices.Contains(out, code) {
			out = append(out, code)
		}
	}
	return out
}

func eligibilityCountry(eligibility []string, code string) bool {
	for _, entry := range eligibility {
		if named, ok := normalizer.CountryOf(entry); ok && named == code {
			return true
		}
	}
	return false
}

func remoteRestrictionVerdict(cfg Config, restrictions, countries, eligibility []string) DimensionResult {
	candidateCountries := countryCodes(countries)
	unknownWord := ""
	for _, restriction := range restrictions {
		if code, ok := normalizer.CountryOf(restriction); ok {
			if slices.Contains(candidateCountries, code) || eligibilityCountry(eligibility, code) {
				return dimensionResult(Geography, candidates.Compatible, 1, fmt.Sprintf("remote eligibility country %s is accepted", code))
			}
			continue
		}
		if res, known, matched := matchRestrictionRegion(restriction, candidateCountries, eligibility); known {
			if matched {
				return res
			}
			continue
		}
		if unknownWord == "" {
			unknownWord = restriction
		}
	}
	if unknownWord != "" {
		return unknown(Geography, cfg, fmt.Sprintf("remote eligibility restriction %q is not a known country or region", unknownWord))
	}
	return dimensionResult(Geography, candidates.Incompatible, 0, fmt.Sprintf("remote eligibility restricted to %s", strings.Join(restrictions, ", ")))
}

func matchRestrictionRegion(restriction string, candidateCountries, eligibility []string) (DimensionResult, bool, bool) {
	region, members, ok := normalizer.RegionOf(restriction)
	if !ok {
		return DimensionResult{}, false, false
	}
	for _, code := range candidateCountries {
		if slices.Contains(members, code) {
			return dimensionResult(Geography, candidates.Compatible, 1, fmt.Sprintf("remote eligibility region %s includes candidate country %s", region, code)), true, true
		}
	}
	for _, entry := range eligibility {
		if named, _, ok := normalizer.RegionOf(entry); ok && named == region {
			return dimensionResult(Geography, candidates.Compatible, 1, fmt.Sprintf("remote eligibility region %s is accepted", region)), true, true
		}
	}
	return DimensionResult{}, true, false
}
