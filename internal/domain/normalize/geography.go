package normalize

import (
	"regexp"
	"slices"
	"strings"
)

type regionEntry struct {
	key     string
	aliases []string
	members []string
}

func euMembers() []string {
	return []string{"AT", "BE", "BG", "HR", "CY", "CZ", "DK", "EE", "FI", "FR", "DE", "GR", "HU", "IE", "IT", "LV", "LT", "LU", "MT", "NL", "PL", "PT", "RO", "SK", "SI", "ES", "SE"}
}

func europeMembers() []string {
	return append(euMembers(), "GB", "CH", "NO", "IS", "LI", "AD", "MC", "SM", "UA")
}

func emeaMembers() []string {
	return append(europeMembers(), "TR", "IL", "AE", "ZA")
}

func americasMembers() []string {
	return []string{"US", "CA", "MX", "BR", "AR", "CL", "CO"}
}

var regionTable = []regionEntry{
	{"emea", nil, emeaMembers()},
	{"europe", nil, europeMembers()},
	{"eu", []string{"european union"}, euMembers()},
	{"dach", nil, []string{"DE", "AT", "CH"}},
	{"benelux", nil, []string{"BE", "NL", "LU"}},
	{"nordics", nil, []string{"SE", "NO", "DK", "FI", "IS"}},
	{"americas", []string{"amer"}, americasMembers()},
	{"north america", nil, []string{"US", "CA", "MX"}},
	{"latam", nil, []string{"MX", "BR", "AR", "CL", "CO"}},
	{"apac", nil, []string{"AU", "NZ", "JP", "CN", "IN", "SG"}},
}

func defaultRegions() map[string][]string {
	out := make(map[string][]string)
	for _, r := range regionTable {
		for _, name := range append([]string{r.key}, r.aliases...) {
			out[name] = slices.Clone(r.members)
		}
	}
	return out
}

func CountryOf(text string) (string, bool) {
	name := Text(text)
	if name == "" {
		return "", false
	}
	if len(name) == 2 {
		code := strings.ToUpper(name)
		for _, c := range countryTable {
			if c.code == code {
				return c.code, true
			}
		}
	}
	for _, c := range countryTable {
		if slices.Contains(c.names, name) {
			return c.code, true
		}
	}
	return "", false
}

func RegionOf(text string) (string, []string, bool) {
	name := Text(text)
	for _, r := range regionTable {
		if name == r.key || slices.Contains(r.aliases, name) {
			return r.key, slices.Clone(r.members), true
		}
	}
	return "", nil, false
}

var remoteGenericWords = regexp.MustCompile(`\b(?:fully remote|full remote|remote first|remote-first|work from home|work from anywhere|anywhere|worldwide|global|telecommute|remote|wfh)\b`)

var placeSeparators = strings.NewReplacer("(", ",", ")", ",", "[", ",", "]", ",", "|", ",", "&", ",")

func remoteRestrictions(locations []string, regions map[string][]string) *[]string {
	var out []string
	seen := map[string]bool{}
	for _, location := range locations {
		for _, segment := range strings.Split(location, ";") {
			for _, part := range strings.Split(segment, "/") {
				out = appendUniquePlaces(out, seen, extractPartPlaces(part, regions))
			}
		}
	}
	return listOrNil(out)
}

func appendUniquePlaces(out []string, seen map[string]bool, places []string) []string {
	for _, place := range places {
		if place != "" && !seen[place] {
			seen[place] = true
			out = append(out, place)
		}
	}
	return out
}

func extractPartPlaces(part string, regions map[string][]string) []string {
	cleaned := placeSeparators.Replace(remoteGenericWords.ReplaceAllString(Text(part), " "))
	var known, unknown []string
	for _, place := range strings.Split(cleaned, ",") {
		place = strings.Trim(place, " \t-–—:;.'\"")
		if place == "" {
			continue
		}
		if value, isKnown := classifyPlace(place, regions); isKnown {
			known = append(known, value)
			continue
		}
		unknown = append(unknown, place)
	}
	if len(known) > 0 {
		return known
	}
	return unknown
}

func classifyPlace(place string, regions map[string][]string) (string, bool) {
	if code, ok := CountryOf(place); ok {
		return code, true
	}
	if key, _, ok := RegionOf(place); ok {
		if _, listed := regions[key]; listed {
			return key, true
		}
	}
	return "", false
}
