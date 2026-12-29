package normalize

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"

	"github.com/univers42/jobRadar42/internal/domain/jobs"
)

func TestRemoteEligibilityRestrictions(t *testing.T) {
	for _, c := range []struct {
		name      string
		locations *[]string
		workplace *string
		want      []string
	}{
		{"remote alone", new([]string{"Remote"}), nil, nil},
		{"anywhere", new([]string{"Anywhere"}), nil, nil},
		{"worldwide", new([]string{"Worldwide"}), nil, nil},
		{"global", new([]string{"Global"}), nil, nil},
		{"fully remote", new([]string{"Fully Remote"}), nil, nil},
		{"remote worldwide", new([]string{"Remote, Worldwide"}), nil, nil},
		{"no locations", nil, nil, nil},
		{"empty locations", new([]string{}), nil, nil},
		{"country name", new([]string{"Remote, Spain"}), nil, []string{"ES"}},
		{"country code", new([]string{"Remote, ES"}), nil, []string{"ES"}},
		{"united states", new([]string{"Remote, United States"}), nil, []string{"US"}},
		{"usa", new([]string{"Remote, USA"}), nil, []string{"US"}},
		{"us with dash", new([]string{"Remote - US"}), nil, []string{"US"}},
		{"uk", new([]string{"Remote, UK"}), nil, []string{"GB"}},
		{"united kingdom", new([]string{"Remote, United Kingdom"}), nil, []string{"GB"}},
		{"singapore", new([]string{"Remote, Singapore"}), nil, []string{"SG"}},
		{"two places semicolon", new([]string{"Remote - US; Remote - Canada"}), nil, []string{"US", "CA"}},
		{"two places one string", new([]string{"Remote, Canada; Remote, United States"}), nil, []string{"CA", "US"}},
		{"slash separated", new([]string{"Remote/Spain"}), nil, []string{"ES"}},
		{"slash separated names", new([]string{"Remote, France/Allemagne"}), nil, []string{"FR", "DE"}},
		{"one satisfied alternative", new([]string{"Remote, United Kingdom; Remote, Spain"}), nil, []string{"GB", "ES"}},
		{"parenthesised region", new([]string{"Remote (Europe)"}), nil, []string{"europe"}},
		{"emea", new([]string{"Remote, EMEA"}), nil, []string{"emea"}},
		{"eu", new([]string{"Remote, eu"}), nil, []string{"eu"}},
		{"european union", new([]string{"Remote, European Union"}), nil, []string{"eu"}},
		{"dach", new([]string{"Remote, DACH"}), nil, []string{"dach"}},
		{"benelux", new([]string{"Remote, Benelux"}), nil, []string{"benelux"}},
		{"nordics", new([]string{"Remote, Nordics"}), nil, []string{"nordics"}},
		{"americas", new([]string{"Remote, Americas"}), nil, []string{"americas"}},
		{"amer", new([]string{"Remote, AMER"}), nil, []string{"americas"}},
		{"north america", new([]string{"Remote, North America"}), nil, []string{"north america"}},
		{"latam", new([]string{"Remote, LATAM"}), nil, []string{"latam"}},
		{"apac", new([]string{"Remote, APAC"}), nil, []string{"apac"}},
		{"unknown place", new([]string{"Remote, Narnia"}), nil, []string{"narnia"}},
		{"city with its country", new([]string{"Bangalore, India"}), nil, []string{"IN"}},
		{"city and country", new([]string{"Remote, Madrid, Spain"}), nil, []string{"ES"}},
		{"city only", new([]string{"Paris"}), nil, []string{"paris"}},
		{"accented country", new([]string{"Remote, España"}), nil, []string{"ES"}},
		{"hyphenated country name", new([]string{"Remote - Pays-Bas"}), nil, []string{"NL"}},
		{"repeated place", new([]string{"Remote, Spain; Remote, Spain"}), nil, []string{"ES"}},
		{"onsite keeps no restriction", new([]string{"Madrid, Spain"}), new("Onsite"), nil},
		{"hybrid keeps no restriction", new([]string{"Remote, Spain"}), new("Hybrid"), nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := jobs.Posting{ExternalID: "42", Locations: c.locations, Remote: new(true), WorkplaceType: c.workplace}
			if c.workplace != nil {
				p.Remote = nil
			}
			j := build(t, p)
			var got []string
			if j.RemoteEligibilityRestrictions != nil {
				got = *j.RemoteEligibilityRestrictions
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("restrictions = %v, want %v", got, c.want)
			}
			if j.ContentHash != jobs.ContentHash(j) {
				t.Error("content hash does not cover the restrictions")
			}
		})
	}
}

func TestRemoteRestrictionsDeterministic(t *testing.T) {
	p := jobs.Posting{ExternalID: "42", Locations: new([]string{"Remote - US; Remote, EMEA"}), Remote: new(true)}
	want := build(t, p)
	for range 10 {
		if got := build(t, p); !reflect.DeepEqual(got, want) {
			t.Fatalf("nondeterministic restrictions: %v", got.RemoteEligibilityRestrictions)
		}
	}
	changed := build(t, jobs.Posting{ExternalID: "42", Locations: new([]string{"Remote, EMEA"}), Remote: new(true)})
	if changed.ContentHash == want.ContentHash {
		t.Error("restrictions missing from the content hash")
	}
}

func TestCountryOf(t *testing.T) {
	for _, c := range []struct {
		text string
		code string
		ok   bool
	}{
		{"Spain", "ES", true},
		{"ES", "ES", true},
		{"españa", "ES", true},
		{"United States", "US", true},
		{"USA", "US", true},
		{"US", "US", true},
		{"UK", "GB", true},
		{"United Kingdom", "GB", true},
		{"Pays-Bas", "NL", true},
		{"Singapore", "SG", true},
		{"Narnia", "", false},
		{"Europe", "", false},
		{"", "", false},
	} {
		t.Run(c.text, func(t *testing.T) {
			code, ok := CountryOf(c.text)
			if code != c.code || ok != c.ok {
				t.Errorf("CountryOf(%q) = %q %t, want %q %t", c.text, code, ok, c.code, c.ok)
			}
		})
	}
}

func TestRegionOf(t *testing.T) {
	for _, c := range []struct {
		text    string
		key     string
		members []string
	}{
		{"EMEA", "emea", nil},
		{"Europe", "europe", nil},
		{"eu", "eu", nil},
		{"European Union", "eu", nil},
		{"DACH", "dach", []string{"DE", "AT", "CH"}},
		{"Benelux", "benelux", []string{"BE", "NL", "LU"}},
		{"Nordics", "nordics", []string{"SE", "NO", "DK", "FI", "IS"}},
		{"Americas", "americas", nil},
		{"AMER", "americas", nil},
		{"North America", "north america", []string{"US", "CA", "MX"}},
		{"LATAM", "latam", nil},
		{"APAC", "apac", nil},
	} {
		t.Run(c.text, func(t *testing.T) {
			key, members, ok := RegionOf(c.text)
			if !ok || key != c.key {
				t.Fatalf("RegionOf(%q) = %q %t, want %q true", c.text, key, ok, c.key)
			}
			if len(members) == 0 {
				t.Fatalf("RegionOf(%q) has no members", c.text)
			}
			if c.members != nil && !slices.Equal(members, c.members) {
				t.Errorf("members = %v, want %v", members, c.members)
			}
			if !slices.Contains(members, "ES") && (c.key == "europe" || c.key == "emea" || c.key == "eu") {
				t.Errorf("%s does not contain ES: %v", c.key, members)
			}
			if c.key == "americas" && !slices.Contains(members, "US") {
				t.Errorf("americas does not contain US: %v", members)
			}
			if c.key == "apac" && !slices.Contains(members, "SG") {
				t.Errorf("apac does not contain SG: %v", members)
			}
			if c.key == "latam" && !slices.Contains(members, "BR") {
				t.Errorf("latam does not contain BR: %v", members)
			}
		})
	}
	if _, _, ok := RegionOf("Narnia"); ok {
		t.Error("Narnia recognized as a region")
	}
}

func TestLexiconRegions(t *testing.T) {
	lex := DefaultLexicon()
	for _, name := range []string{"emea", "europe", "eu", "european union", "dach", "benelux", "nordics", "americas", "amer", "north america", "latam", "apac"} {
		members, ok := lex.Regions[name]
		if !ok || len(members) == 0 {
			t.Errorf("lexicon region %q missing or empty", name)
		}
	}
	if len(lex.Regions["eu"]) != 27 {
		t.Errorf("eu members = %d, want 27", len(lex.Regions["eu"]))
	}
	if slices.Contains(lex.Regions["eu"], "GB") {
		t.Error("eu contains GB")
	}
	var lex2 Lexicon
	raw := `{"languages":{"en":{"seniority":[{"value":"junior","words":["junior"]}]}},"regions":{"iberia":["ES","PT"]}}`
	if err := json.Unmarshal([]byte(raw), &lex2); err != nil {
		t.Fatal(err)
	}
	j, err := Job(lex2, src(), jobs.Posting{ExternalID: "42", Locations: new([]string{"Remote, Iberia"}), Remote: new(true)}, at())
	if err != nil {
		t.Fatal(err)
	}
	if j.RemoteEligibilityRestrictions == nil || !slices.Equal(*j.RemoteEligibilityRestrictions, []string{"iberia"}) {
		t.Errorf("custom region: %v", j.RemoteEligibilityRestrictions)
	}
	j, err = Job(lex2, src(), jobs.Posting{ExternalID: "42", Locations: new([]string{"Remote, European Union"}), Remote: new(true)}, at())
	if err != nil {
		t.Fatal(err)
	}
	if j.RemoteEligibilityRestrictions == nil || !slices.Equal(*j.RemoteEligibilityRestrictions, []string{"european union"}) {
		t.Errorf("region absent from the custom lexicon: %v", j.RemoteEligibilityRestrictions)
	}
}
