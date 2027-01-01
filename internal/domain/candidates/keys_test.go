package candidates

import (
	"slices"
	"strings"
	"testing"
)

func TestSearchKeysList(t *testing.T) {
	want := []string{"titles", "levels", "skills", "countries", "places", "remote", "exclude", "threshold"}
	got := SearchKeys()
	if !slices.Equal(got, want) {
		t.Fatalf("SearchKeys() = %v, want %v", got, want)
	}
	for _, k := range want {
		if !IsSearchKey(k) {
			t.Errorf("IsSearchKey(%q) = false, want true", k)
		}
	}
	if IsSearchKey("unknown") {
		t.Error("IsSearchKey(\"unknown\") = true, want false")
	}
}

type applyKeyCase struct {
	name    string
	profile CandidateProfile
	prefs   UserPreferences
	key     string
	verb    string
	values  []string
	want    []string
	wantErr bool
}

func TestApplyKey(t *testing.T) {
	for _, tc := range []applyKeyCase{
		{name: "titles add to nil", key: "titles", verb: "add", values: []string{"QA Engineer", "Data Engineer"}, want: []string{"QA Engineer", "Data Engineer"}},
		{name: "titles add ignores case-insensitive duplicate", profile: CandidateProfile{Titles: new([]string{"QA Engineer"})}, key: "titles", verb: "add", values: []string{"qa engineer", "Backend Engineer"}, want: []string{"QA Engineer", "Backend Engineer"}},
		{name: "titles remove case-insensitive", profile: CandidateProfile{Titles: new([]string{"QA Engineer", "Data Engineer"})}, key: "titles", verb: "remove", values: []string{"qa engineer"}, want: []string{"Data Engineer"}},
		{name: "titles set replaces", profile: CandidateProfile{Titles: new([]string{"Old"})}, key: "titles", verb: "set", values: []string{"New One", "new one", "New Two"}, want: []string{"New One", "New Two"}},
		{name: "levels set valid seniority", key: "levels", verb: "set", values: []string{"Intern", "junior"}, want: []string{"intern", "junior"}},
		{name: "levels rejects invalid seniority", key: "levels", verb: "add", values: []string{"wizard"}, wantErr: true},
		{name: "skills add and remove", profile: CandidateProfile{Skills: new([]string{"Go", "SQL"})}, key: "skills", verb: "remove", values: []string{"sql"}, want: []string{"Go"}},
		{name: "countries set", key: "countries", verb: "set", values: []string{"FR", "DE"}, want: []string{"FR", "DE"}},
		{name: "places add", prefs: UserPreferences{Locations: new([]string{"Paris"})}, key: "places", verb: "add", values: []string{"Lyon"}, want: []string{"Paris", "Lyon"}},
		{name: "remote set valid", key: "remote", verb: "set", values: []string{"Remote", "hybrid"}, want: []string{"remote", "hybrid"}},
		{name: "remote rejects invalid", key: "remote", verb: "set", values: []string{"anywhere"}, wantErr: true},
		{name: "exclude add", key: "exclude", verb: "add", values: []string{"Sales", "Intern"}, want: []string{"Sales", "Intern"}},
		{name: "threshold set valid", prefs: UserPreferences{Threshold: 60}, key: "threshold", verb: "set", values: []string{"55"}, want: []string{"55"}},
		{name: "threshold rejects zero, which would mean the default", prefs: UserPreferences{Threshold: 60}, key: "threshold", verb: "set", values: []string{"0"}, wantErr: true},
		{name: "remove of an absent value changes nothing", profile: CandidateProfile{Titles: new([]string{"QA Engineer"})}, key: "titles", verb: "remove", values: []string{"Typo"}, wantErr: true},
		{name: "add of a present value changes nothing", profile: CandidateProfile{Titles: new([]string{"QA Engineer"})}, key: "titles", verb: "add", values: []string{"qa engineer"}, wantErr: true},
		{name: "threshold rejects add", key: "threshold", verb: "add", values: []string{"55"}, wantErr: true},
		{name: "threshold rejects remove", key: "threshold", verb: "remove", values: []string{"55"}, wantErr: true},
		{name: "threshold rejects out of range", key: "threshold", verb: "set", values: []string{"101"}, wantErr: true},
		{name: "threshold rejects negative", key: "threshold", verb: "set", values: []string{"-1"}, wantErr: true},
		{name: "threshold rejects multiple values", key: "threshold", verb: "set", values: []string{"50", "60"}, wantErr: true},
		{name: "rejects unknown key", key: "bogus", verb: "set", values: []string{"x"}, wantErr: true},
		{name: "rejects unknown verb", key: "titles", verb: "clear", values: []string{"x"}, wantErr: true},
		{name: "rejects empty value after trim", key: "titles", verb: "add", values: []string{"   "}, wantErr: true},
		{name: "rejects value over 80 runes", key: "titles", verb: "add", values: []string{strings.Repeat("a", 81)}, wantErr: true},
		{name: "accepts value of 80 runes", key: "titles", verb: "add", values: []string{strings.Repeat("é", 80)}, want: []string{strings.Repeat("é", 80)}},
		{name: "rejects control characters", key: "titles", verb: "add", values: []string{"Go\nEngineer"}, wantErr: true},
		{name: "rejects over 60 values", key: "titles", verb: "set", values: sixtyOneValues(), wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runApplyKeyCase(t, tc)
		})
	}
}

func runApplyKeyCase(t *testing.T, tc applyKeyCase) {
	t.Helper()
	tc.profile.UserID, tc.prefs.UserID = "u1", "u1"
	p, pr, err := ApplyKey(tc.profile, tc.prefs, tc.key, tc.verb, tc.values)
	if (err != nil) != tc.wantErr {
		t.Fatalf("ApplyKey() error = %v, wantErr %v", err, tc.wantErr)
	}
	if tc.wantErr {
		return
	}
	got, err := ReadKey(p, pr, tc.key)
	if err != nil {
		t.Fatalf("ReadKey() error = %v", err)
	}
	if !slices.Equal(got, tc.want) {
		t.Errorf("ReadKey() = %v, want %v", got, tc.want)
	}
	if !slices.Contains(p.ChatKeys, tc.key) && !slices.Contains(pr.ChatKeys, tc.key) {
		t.Errorf("ChatKeys did not record %q (profile=%v, prefs=%v)", tc.key, p.ChatKeys, pr.ChatKeys)
	}
}

func sixtyOneValues() []string {
	out := make([]string, 61)
	for i := range out {
		out[i] = "v" + string(rune('a'+i/26)) + string(rune('a'+i%26))
	}
	return out
}

func TestChatKeysValidation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		entity interface{ Validate() error }
		ok     bool
	}{
		{
			name:   "profile valid chat keys",
			entity: CandidateProfile{UserID: "u", ChatKeys: []string{"titles", "levels"}},
			ok:     true,
		},
		{
			name:   "profile duplicate chat key",
			entity: CandidateProfile{UserID: "u", ChatKeys: []string{"titles", "titles"}},
			ok:     false,
		},
		{
			name:   "profile unknown chat key",
			entity: CandidateProfile{UserID: "u", ChatKeys: []string{"bogus"}},
			ok:     false,
		},
		{
			name:   "profile rejects preferences key",
			entity: CandidateProfile{UserID: "u", ChatKeys: []string{"places"}},
			ok:     false,
		},
		{
			name:   "preferences valid chat keys",
			entity: UserPreferences{UserID: "u", ChatKeys: []string{"places", "threshold"}},
			ok:     true,
		},
		{
			name:   "preferences duplicate chat key",
			entity: UserPreferences{UserID: "u", ChatKeys: []string{"places", "places"}},
			ok:     false,
		},
		{
			name:   "preferences unknown chat key",
			entity: UserPreferences{UserID: "u", ChatKeys: []string{"bogus"}},
			ok:     false,
		},
		{
			name:   "preferences rejects profile key",
			entity: UserPreferences{UserID: "u", ChatKeys: []string{"titles"}},
			ok:     false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.entity.Validate(); (err == nil) != tc.ok {
				t.Errorf("Validate() = %v, want ok=%v", err, tc.ok)
			}
		})
	}
}

func TestRemovingTheLastValueLeavesTheKeyUnstated(t *testing.T) {
	one := func() *[]string { return new([]string{"only"}) }
	profile := CandidateProfile{UserID: "u1", Titles: one(), Skills: one(), Countries: one(), AcceptedSeniorityLevels: []string{"junior"}}
	prefs := UserPreferences{UserID: "u1", Locations: one(), RemotePolicies: new([]string{"remote"}), ExcludedTitleKeywords: []string{"only"}}
	for key, value := range map[string]string{
		"titles": "only", "skills": "only", "countries": "only", "places": "only", "remote": "remote", "levels": "junior", "exclude": "only",
	} {
		var err error
		profile, prefs, err = ApplyKey(profile, prefs, key, "remove", []string{value})
		if err != nil {
			t.Fatalf("%s: %v", key, err)
		}
	}
	if profile.Titles != nil || profile.Skills != nil || profile.Countries != nil || prefs.Locations != nil || prefs.RemotePolicies != nil {
		t.Errorf("an emptied list must be unstated, not an empty list: %+v %+v", profile, prefs)
	}
	if len(profile.AcceptedSeniorityLevels) != 0 || len(prefs.ExcludedTitleKeywords) != 0 {
		t.Errorf("levels and exclude were not emptied: %+v %+v", profile, prefs)
	}
}
