package config

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

func TestPostgresDriver(t *testing.T) {
	t.Setenv("JOBRADAR_CONFIG", "")
	for _, tc := range []struct {
		name, data string
		env        map[string]string
		ok         bool
	}{
		{"dsn from env", `{"storage":{"driver":"postgres"}}`, map[string]string{"JOBRADAR_POSTGRES_DSN": "postgres://127.0.0.1:5432/db"}, true},
		{"custom dsn env", `{"storage":{"driver":"postgres","dsn_env":"MY_DSN"}}`, map[string]string{"MY_DSN": "postgres://127.0.0.1:5432/db"}, true},
		{"missing variable", `{"storage":{"driver":"postgres"}}`, nil, false},
		{"empty variable", `{"storage":{"driver":"postgres"}}`, map[string]string{"JOBRADAR_POSTGRES_DSN": ""}, false},
		{"bad dsn env name", `{"storage":{"driver":"postgres","dsn_env":"9bad"}}`, map[string]string{"JOBRADAR_POSTGRES_DSN": "postgres://127.0.0.1/db"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("JOBRADAR_POSTGRES_DSN", "")
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			c, err := Load(t.Context(), file(t.Context(), t, tc.data))
			if (err == nil) != tc.ok {
				t.Fatal(c, err)
			}
			if tc.ok && c.Storage.DSN == "" {
				t.Fatal("dsn not read from the environment")
			}
			if err != nil && strings.Contains(err.Error(), "postgres://") {
				t.Fatalf("error leaks the dsn: %v", err)
			}
		})
	}
}

func TestPostgresMissingVariableNamesIt(t *testing.T) {
	t.Setenv("JOBRADAR_CONFIG", "")
	t.Setenv("JOBRADAR_POSTGRES_DSN", "")
	_, err := Load(t.Context(), file(t.Context(), t, `{"storage":{"driver":"postgres","dsn_env":"JOBRADAR_POSTGRES_DSN"}}`))
	if err == nil || !strings.Contains(err.Error(), "JOBRADAR_POSTGRES_DSN") {
		t.Fatalf("error must name the variable: %v", err)
	}
}

func TestPostgresDSNRedacted(t *testing.T) {
	t.Setenv("JOBRADAR_CONFIG", "")
	const sentinel = "sentinel-dsn-9f3a7c"
	t.Setenv("JOBRADAR_POSTGRES_DSN", "postgres://user:"+sentinel+"@127.0.0.1:5432/db")
	c, err := Load(t.Context(), file(t.Context(), t, `{"storage":{"driver":"postgres"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if c.Storage.DSN != "postgres://user:"+sentinel+"@127.0.0.1:5432/db" {
		t.Fatalf("dsn = %q", c.Storage.DSN)
	}
	b, err := json.Marshal(c.Redacted())
	if err != nil || strings.Contains(string(b), sentinel) {
		t.Fatalf("redacted leaks the dsn: %s %v", b, err)
	}
}

func TestFeedsValidation(t *testing.T) {
	t.Setenv("JOBRADAR_CONFIG", "")
	for _, tc := range []struct {
		name, data string
		ok         bool
	}{
		{"absent", `{}`, true},
		{"https feed", `{"providers":{"feeds":{"orbit":"https://example.com/feed.xml"}}}`, true},
		{"http blocked", `{"providers":{"feeds":{"orbit":"http://example.com/feed.xml"}}}`, false},
		{"http private allowed", `{"providers":{"allow_private_networks":true,"feeds":{"orbit":"http://mock:8081/feeds/orbit.xml"}}}`, true},
		{"token with dot", `{"providers":{"feeds":{"or.bit":"https://example.com/f.xml"}}}`, false},
		{"empty token", `{"providers":{"feeds":{"":"https://example.com/f.xml"}}}`, false},
		{"user info", `{"providers":{"feeds":{"orbit":"https://user:pass@example.com/f.xml"}}}`, false},
		{"no host", `{"providers":{"feeds":{"orbit":"https:///f.xml"}}}`, false},
		{"ftp scheme", `{"providers":{"feeds":{"orbit":"ftp://example.com/f.xml"}}}`, false},
		{"relative url", `{"providers":{"feeds":{"orbit":"/feeds/orbit.xml"}}}`, false},
		{"query kept", `{"providers":{"feeds":{"orbit":"https://example.com/f.xml?x=1"}}}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := Load(t.Context(), file(t.Context(), t, tc.data))
			if (err == nil) != tc.ok {
				t.Fatal(c, err)
			}
		})
	}
}

func TestFeedsCap(t *testing.T) {
	t.Setenv("JOBRADAR_CONFIG", "")
	feeds := make(map[string]string, 51)
	for i := range 51 {
		feeds["board"+strings.Repeat("a", i+1)] = "https://example.com/f.xml"
	}
	raw, err := json.Marshal(map[string]any{"providers": map[string]any{"feeds": feeds}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Load(t.Context(), file(t.Context(), t, string(raw))); err == nil {
		t.Fatal("accepted more than 50 feeds")
	}
}

func TestCandidatePreferencesFields(t *testing.T) {
	t.Setenv("JOBRADAR_CONFIG", "")
	const identity = `"user_id":"u1","telegram_user_id":"42"`
	for _, tc := range []struct {
		name, data string
		ok         bool
	}{
		{"relocation true", `{"candidate":{` + identity + `,"accepts_relocation":true}}`, true},
		{"relocation not bool", `{"candidate":{` + identity + `,"accepts_relocation":"yes"}}`, false},
		{"remote eligibility", `{"candidate":{` + identity + `,"remote_eligibility":["France","Europe"]}}`, true},
		{"remote eligibility empty", `{"candidate":{` + identity + `,"remote_eligibility":[""]}}`, false},
		{"excluded companies", `{"candidate":{` + identity + `,"excluded_company_ids":["co-x"]}}`, true},
		{"excluded companies empty", `{"candidate":{` + identity + `,"excluded_company_ids":[""]}}`, false},
		{"excluded keywords", `{"candidate":{` + identity + `,"excluded_title_keywords":["senior"]}}`, true},
		{"excluded keywords empty", `{"candidate":{` + identity + `,"excluded_title_keywords":[""]}}`, false},
		{"skill aliases", `{"candidate":{` + identity + `,"skill_aliases":{"go":["golang"]}}}`, true},
		{"skill aliases empty key", `{"candidate":{` + identity + `,"skill_aliases":{"":["golang"]}}}`, false},
		{"skill aliases empty value", `{"candidate":{` + identity + `,"skill_aliases":{"go":[""]}}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := Load(t.Context(), file(t.Context(), t, tc.data))
			if (err == nil) != tc.ok {
				t.Fatal(c, err)
			}
		})
	}
}

func TestCandidatePreferencesConversion(t *testing.T) {
	t.Setenv("JOBRADAR_CONFIG", file(t.Context(), t, `{"candidate":{"user_id":"u1","telegram_user_id":"42","accepts_relocation":true,"remote_eligibility":["France"],"excluded_company_ids":["co-x"],"excluded_title_keywords":["senior"],"skill_aliases":{"go":["golang"]}}}`))
	c, err := Load(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	profile := c.CandidateProfile()
	if profile.RemoteEligibility == nil || (*profile.RemoteEligibility)[0] != "France" || profile.SkillAliases["go"][0] != "golang" {
		t.Fatalf("profile = %+v", profile)
	}
	prefs := c.CandidatePreferences()
	if !prefs.AcceptsRelocation || len(prefs.ExcludedCompanyIDs) != 1 || prefs.ExcludedCompanyIDs[0] != "co-x" || len(prefs.ExcludedTitleKeywords) != 1 || prefs.ExcludedTitleKeywords[0] != "senior" {
		t.Fatalf("preferences = %+v", prefs)
	}
}

func TestExtendedConfigLoads(t *testing.T) {
	t.Setenv("JOBRADAR_CONFIG", "")
	t.Setenv("JOBRADAR_POSTGRES_DSN", "postgres://127.0.0.1:5432/db")
	c, err := Load(t.Context(), "../../configs/jobradar.extended.json")
	if err != nil || c.Storage.Driver != "postgres" || len(c.Discovery.Seeds) != 1 {
		t.Fatal(c, err)
	}
}

func TestMaxClockAdvance(t *testing.T) {
	t.Setenv("JOBRADAR_CONFIG", "")
	for _, tc := range []struct {
		name, data string
		env        string
		ok         bool
		want       time.Duration
	}{
		{"default empty", `{}`, "", true, 0},
		{"explicit", `{"governor":{"max_clock_advance":"36h"}}`, "", true, 36 * time.Hour},
		{"bad duration", `{"governor":{"max_clock_advance":"soon"}}`, "", false, 0},
		{"negative", `{"governor":{"max_clock_advance":"-1h"}}`, "", false, 0},
		{"env override", `{}`, "12h", true, 12 * time.Hour},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_ = os.Unsetenv("JOBRADAR_GOVERNOR_MAX_CLOCK_ADVANCE")
			if tc.env != "" {
				t.Setenv("JOBRADAR_GOVERNOR_MAX_CLOCK_ADVANCE", tc.env)
			}
			c, err := Load(t.Context(), file(t.Context(), t, tc.data))
			if (err == nil) != tc.ok {
				t.Fatal(c, err)
			}
			if tc.ok && c.Policy().MaxClockAdvance != tc.want {
				t.Fatalf("max clock advance = %s, want %s", c.Policy().MaxClockAdvance, tc.want)
			}
		})
	}
}
