package config

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

func TestLoad(t *testing.T) {
	t.Setenv("JOBRADAR_CONFIG", "")
	c, err := Load(t.Context(), "")
	if err != nil || c.HTTP.Listen != "127.0.0.1:8080" || c.Tick.Interval != time.Minute || c.Providers.AllowPrivateNetworks || c.Storage.Driver != "memory" {
		t.Fatal(c, err)
	}
	for _, tc := range []struct{ name, data string }{
		{"incomplete", `{"governor":{"limits":[{"resource":"ticks"}]}}`},
		{"cutoff", `{"governor":{"limits":[{"resource":"ticks","period":"month","class":"application","limit":10,"cutoff_basis_points":9900}]}}`},
		{"unknown", `{"http":{"port":80}}`},
		{"secret", `{"telegram":{"token":"secret"}}`},
		{"duration", `{"tick":{"interval":"0s"}}`},
		{"lease", `{"tick":{"lease_ttl":"1s"}}`},
		{"driver", `{"storage":{"driver":"sqlite"}}`},
		{"dynamo", `{"storage":{"driver":"dynamodb"}}`},
		{"url", `{"providers":{"lever":"http://localhost"}}`},
		{"policy", `{"governor":{"limits":[]}}`},
		{"log", `{"log":{"level":"bad"}}`},
		{"trailing", "{}{}"},
		{"null", "null"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(t.Context(), file(t.Context(), t, tc.data))
			if err == nil {
				t.Fatal("accepted invalid config")
			}
		})
	}
}

func TestStorage(t *testing.T) {
	t.Setenv("JOBRADAR_CONFIG", "")
	for _, tc := range []struct {
		name, data string
		ok         bool
	}{
		{"memory", `{"storage":{"driver":"memory"}}`, true},
		{"sqlite", `{"storage":{"driver":"sqlite","path":"/data/jobradar.db"}}`, true},
		{"sqlite without path", `{"storage":{"driver":"sqlite","path":""}}`, false},
		{"dynamodb", `{"storage":{"driver":"dynamodb","path":"jobradar"}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := Load(t.Context(), file(t.Context(), t, tc.data))
			if (err == nil) != tc.ok || tc.ok && c.Storage.Driver == "" {
				t.Fatal(c, err)
			}
		})
	}
}

func file(_ context.Context, t *testing.T, data string) string {
	t.Helper()
	p := t.TempDir() + "/config.json"
	if err := os.WriteFile(p, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestPrecedence(t *testing.T) {
	t.Setenv("JOBRADAR_CONFIG", file(t.Context(), t, `{"tick":{"interval":"2m","deadline":"5s"},"telegram":{"token_env":"MY_TOKEN","allowed_user_ids":[42]}}`))
	t.Setenv("JOBRADAR_TICK_INTERVAL", "3m")
	t.Setenv("MY_TOKEN", "hidden-value")
	c, err := Load(t.Context(), "")
	if err != nil || c.Tick.Interval != 3*time.Minute || c.Tick.Deadline != 5*time.Second || c.Telegram.TokenEnv != "MY_TOKEN" {
		t.Fatal(c, err)
	}
	b, err := json.Marshal(c.Redacted())
	if err != nil || strings.Contains(string(b), "hidden-value") || strings.Contains(string(b), "MY_TOKEN") {
		t.Fatal(string(b), err)
	}
	if c, err = Load(t.Context(), "../../configs/jobradar.example.json"); err != nil || c.Tick.Deadline != 12*time.Second {
		t.Fatal(c, err)
	}
}

func TestTelegramTokenComesOnlyFromTheEnvironment(t *testing.T) {
	t.Setenv("JOBRADAR_CONFIG", file(t.Context(), t, `{"telegram":{"token_env":"MY_TOKEN","chat_id":-100123,"max_messages_per_tick":4,"allowed_user_ids":[42]}}`))
	t.Setenv("MY_TOKEN", "env-token")
	c, err := Load(t.Context(), "")
	if err != nil || c.Telegram.Token != "env-token" || c.Telegram.ChatID != -100123 || c.Telegram.MaxMessagesPerTick != 4 {
		t.Fatal(c, err)
	}
	t.Setenv("MY_TOKEN", "")
	if c, err = Load(t.Context(), ""); err != nil || c.Telegram.Token != "" {
		t.Fatal(c, err)
	}
}

func TestTelegramMessageCap(t *testing.T) {
	t.Setenv("JOBRADAR_CONFIG", "")
	for _, tc := range []struct {
		name, data string
		ok         bool
	}{
		{"default", `{}`, true},
		{"explicit", `{"telegram":{"max_messages_per_tick":1}}`, true},
		{"zero", `{"telegram":{"max_messages_per_tick":0}}`, false},
		{"negative", `{"telegram":{"max_messages_per_tick":-1}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := Load(t.Context(), file(t.Context(), t, tc.data))
			if (err == nil) != tc.ok {
				t.Fatal(c, err)
			}
			if tc.ok && c.Telegram.MaxMessagesPerTick <= 0 {
				t.Fatal(c)
			}
		})
	}
}

func TestCandidateValidation(t *testing.T) {
	t.Setenv("JOBRADAR_CONFIG", "")
	for _, tc := range []struct {
		name, data string
		ok         bool
	}{
		{"absent", `{}`, true},
		{"identity", `{"candidate":{"user_id":"u1","telegram_user_id":"42"}}`, true},
		{"no telegram identity", `{"candidate":{"user_id":"u1"}}`, false},
		{"no user", `{"candidate":{"telegram_user_id":"42"}}`, false},
		{"non numeric telegram identity", `{"candidate":{"user_id":"u1","telegram_user_id":"abc"}}`, false},
		{"bad seniority", `{"candidate":{"user_id":"u1","telegram_user_id":"42","seniority":"wizard"}}`, false},
		{"bad remote policy", `{"candidate":{"user_id":"u1","telegram_user_id":"42","remote_policies":["teleport"]}}`, false},
		{"negative experience", `{"candidate":{"user_id":"u1","telegram_user_id":"42","experience_years":-1}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := Load(t.Context(), file(t.Context(), t, tc.data))
			if (err == nil) != tc.ok {
				t.Fatal(c, err)
			}
		})
	}
}

func TestCandidateConversion(t *testing.T) {
	t.Setenv("JOBRADAR_CONFIG", file(t.Context(), t, `{"discovery":{"notify_threshold":70},"candidate":{"user_id":"u1","telegram_user_id":"42","chat_id":"42","enabled":true,"threshold":70,"accepted_seniority_levels":["junior"],"skills":["Go"],"locations":["paris"],"remote_policies":["remote"],"experience_years":1.5,"seniority":"junior"}}`))
	c, err := Load(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	user := c.CandidateUser()
	if user.UserID != "u1" || user.TelegramUserID != "42" || user.ChatID == nil || *user.ChatID != "42" || !user.Enabled {
		t.Fatalf("user = %+v", user)
	}
	profile := c.CandidateProfile()
	if profile.Skills == nil || len(*profile.Skills) != 1 || profile.ExperienceYears == nil || *profile.ExperienceYears != 1.5 || profile.Seniority == nil || *profile.Seniority != "junior" || profile.Categories != nil {
		t.Fatalf("profile = %+v", profile)
	}
	prefs := c.CandidatePreferences()
	if prefs.Threshold != 70 || !prefs.AlertsEnabled || prefs.Locations == nil || (*prefs.Locations)[0] != "paris" || prefs.EmploymentTypes != nil {
		t.Fatalf("preferences = %+v", prefs)
	}
}

func TestMaxPostingAgeDays(t *testing.T) {
	if got := Default().Discovery.MaxPostingAgeDays; got != 30 {
		t.Fatalf("default MaxPostingAgeDays = %d, want 30", got)
	}
	for _, tc := range []struct {
		name string
		data string
		ok   bool
		want int
	}{
		{"default", `{}`, true, 30},
		{"zero disables limit", `{"discovery":{"max_posting_age_days":0}}`, true, 0},
		{"positive", `{"discovery":{"max_posting_age_days":14}}`, true, 14},
		{"negative rejected", `{"discovery":{"max_posting_age_days":-1}}`, false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := Parse(t.Context(), []byte(tc.data))
			if (err == nil) != tc.ok {
				t.Fatalf("Parse(%s) err = %v, ok = %v", tc.data, err, tc.ok)
			}
			if tc.ok && c.Discovery.MaxPostingAgeDays != tc.want {
				t.Fatalf("MaxPostingAgeDays = %d, want %d", c.Discovery.MaxPostingAgeDays, tc.want)
			}
		})
	}
}

func TestProvidersUserAgent(t *testing.T) {
	if got := Default().Providers.UserAgent; got == "" || strings.HasPrefix(got, "Go-http-client") {
		t.Fatalf("default user agent = %q, want a descriptive one", got)
	}
	for _, tc := range []struct {
		name string
		data string
		ok   bool
		want string
	}{
		{"default", `{}`, true, Default().Providers.UserAgent},
		{"configured", `{"providers":{"user_agent":"example-bot/1.0 (https://example.org/contact)"}}`, true, "example-bot/1.0 (https://example.org/contact)"},
		{"empty rejected", `{"providers":{"user_agent":""}}`, false, ""},
		{"line break rejected", `{"providers":{"user_agent":"a\r\nX-Injected: 1"}}`, false, ""},
		{"non ASCII rejected", `{"providers":{"user_agent":"b\u00f6t"}}`, false, ""},
		{"too long rejected", `{"providers":{"user_agent":"` + strings.Repeat("a", 201) + `"}}`, false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := Parse(t.Context(), []byte(tc.data))
			if (err == nil) != tc.ok {
				t.Fatalf("Parse(%s) err = %v, ok = %v", tc.data, err, tc.ok)
			}
			if tc.ok && c.Providers.UserAgent != tc.want {
				t.Fatalf("UserAgent = %q, want %q", c.Providers.UserAgent, tc.want)
			}
		})
	}
}

func TestTelegramPlacePhotos(t *testing.T) {
	if !Default().Telegram.PlacePhotos {
		t.Fatal("default Telegram.PlacePhotos = false, want true")
	}
	c, err := Parse(t.Context(), []byte(`{"telegram":{"place_photos":false}}`))
	if err != nil || c.Telegram.PlacePhotos {
		t.Fatalf("json override: c=%+v err=%v", c.Telegram, err)
	}
	t.Setenv("JOBRADAR_TELEGRAM_PLACE_PHOTOS", "false")
	c, err = Parse(t.Context(), []byte(`{}`))
	if err != nil || c.Telegram.PlacePhotos {
		t.Fatalf("env override: c=%+v err=%v", c.Telegram, err)
	}
}
