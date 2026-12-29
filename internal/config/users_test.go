package config

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
)

func userJSON(id string, telegram int, role string) string {
	return fmt.Sprintf(`{"user_id":%q,"telegram_user_id":"%d","enabled":true,"role":%q}`, id, telegram, role)
}

func usersJSON(entries ...string) string {
	return `"users":[` + strings.Join(entries, ",") + `]`
}

func parseText(t *testing.T, text string) (Config, error) {
	t.Helper()
	return Parse(context.Background(), []byte(text))
}

func TestUsersDeriveIdentityLists(t *testing.T) {
	c, err := parseText(t, `{`+usersJSON(userJSON("u1", 1001, "admin"), userJSON("u2", 1002, "member"), userJSON("u3", 1003, "admin"))+`}`)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(c.Discovery.UserIDs, []string{"u1", "u2", "u3"}) {
		t.Errorf("discovery users = %v", c.Discovery.UserIDs)
	}
	if !slices.Equal(c.Telegram.AllowedUserIDs, []int64{1001, 1002, 1003}) {
		t.Errorf("allowed = %v", c.Telegram.AllowedUserIDs)
	}
	if !slices.Equal(c.Telegram.AdminUserIDs, []int64{1001, 1003}) {
		t.Errorf("admins = %v", c.Telegram.AdminUserIDs)
	}
	before, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	c.Derive()
	after, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Error("a second derivation changed the configuration")
	}
}

func TestUsersKeepExplicitLists(t *testing.T) {
	c, err := parseText(t, `{"discovery":{"user_ids":["u2"]},"telegram":{"allowed_user_ids":[1002,1001],"admin_user_ids":[1001]},`+
		usersJSON(userJSON("u1", 1001, "admin"), userJSON("u2", 1002, "member"))+`}`)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(c.Discovery.UserIDs, []string{"u2"}) || !slices.Equal(c.Telegram.AllowedUserIDs, []int64{1002, 1001}) {
		t.Errorf("explicit lists replaced: %v %v", c.Discovery.UserIDs, c.Telegram.AllowedUserIDs)
	}
}

func TestUserEntriesHaveCandidateDefaults(t *testing.T) {
	c, err := parseText(t, `{`+usersJSON(userJSON("u1", 1001, "admin"),
		`{"user_id":"u2","telegram_user_id":"1002","chat_id":"2002","role":"member","alerts_enabled":false,"threshold":75,"countries":["FR"]}`)+`}`)
	if err != nil {
		t.Fatal(err)
	}
	users := c.EffectiveUsers()
	if len(users) != 2 {
		t.Fatalf("users = %d", len(users))
	}
	if prefs := users[0].Preferences(c.Discovery.NotifyThreshold); !prefs.AlertsEnabled || prefs.Threshold != 60 {
		t.Errorf("defaults = %+v", prefs)
	}
	if chat := users[0].Account().ChatID; chat == nil || *chat != "1001" {
		t.Errorf("a user without a chat must default to their own Telegram ID, got %v", chat)
	}
	second := users[1]
	if prefs := second.Preferences(c.Discovery.NotifyThreshold); prefs.AlertsEnabled || prefs.Threshold != 75 {
		t.Errorf("explicit preferences = %+v", prefs)
	}
	if chat := second.Account().ChatID; chat == nil || *chat != "2002" {
		t.Errorf("chat = %v", chat)
	}
	if countries := second.Profile().Countries; countries == nil || !slices.Equal(*countries, []string{"FR"}) {
		t.Errorf("countries = %v", countries)
	}
}

func TestCandidateBlockIsOneAdmin(t *testing.T) {
	c, err := parseText(t, `{"candidate":{"user_id":"u1","telegram_user_id":"1001","enabled":true}}`)
	if err != nil {
		t.Fatal(err)
	}
	users := c.EffectiveUsers()
	if len(users) != 1 || users[0].UserID != "u1" || users[0].Role != RoleAdmin {
		t.Fatalf("users = %+v", users)
	}
	if !slices.Equal(c.Telegram.AdminUserIDs, []int64{1001}) || !slices.Equal(c.Telegram.AllowedUserIDs, []int64{1001}) || !slices.Equal(c.Discovery.UserIDs, []string{"u1"}) {
		t.Errorf("derived = %v %v %v", c.Telegram.AdminUserIDs, c.Telegram.AllowedUserIDs, c.Discovery.UserIDs)
	}
}

func TestCandidateOutsideExplicitAllowlistStaysValid(t *testing.T) {
	c, err := parseText(t, `{"telegram":{"allowed_user_ids":[1009]},"candidate":{"user_id":"u1","telegram_user_id":"1001","enabled":true}}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Telegram.AdminUserIDs) != 0 {
		t.Errorf("admins = %v", c.Telegram.AdminUserIDs)
	}
}

func TestNoUsersDerivesNothing(t *testing.T) {
	c, err := parseText(t, `{"telegram":{"allowed_user_ids":[1001]}}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.EffectiveUsers()) != 0 || len(c.Telegram.AdminUserIDs) != 0 || len(c.Discovery.UserIDs) != 0 {
		t.Error("an allowlist alone must not create users or admins")
	}
}

func TestUsersValidation(t *testing.T) {
	many := func(n int) string {
		entries := make([]string, n)
		for i := range entries {
			entries[i] = userJSON(fmt.Sprintf("u%d", i), 1001+i, "member")
		}
		return `{` + usersJSON(entries...) + `}`
	}
	admin, member := userJSON("u1", 1001, "admin"), userJSON("u2", 1002, "member")
	for _, tc := range []struct{ name, text, want string }{
		{"valid", `{` + usersJSON(admin, member) + `}`, ""},
		{"fifty", many(50), ""},
		{"fifty-one", many(51), "at most 50 users"},
		{"both blocks", `{"candidate":{"user_id":"u9","telegram_user_id":"1009"},` + usersJSON(admin) + `}`, "either candidate or users"},
		{"both blocks without a candidate ID", `{"candidate":{"enabled":true},` + usersJSON(admin) + `}`, "either candidate or users"},
		{"duplicate user ID", `{` + usersJSON(admin, userJSON("u1", 1002, "member")) + `}`, "duplicate user ID"},
		{"duplicate Telegram ID", `{` + usersJSON(admin, userJSON("u2", 1001, "member")) + `}`, "duplicate Telegram user ID"},
		{"padded Telegram ID", `{` + usersJSON(`{"user_id":"u1","telegram_user_id":"01001","role":"admin"}`) + `}`, "Telegram user ID"},
		{"bad role", `{` + usersJSON(userJSON("u1", 1001, "owner")) + `}`, "role"},
		{"missing role", `{` + usersJSON(`{"user_id":"u1","telegram_user_id":"1001"}`) + `}`, "role"},
		{"missing user ID", `{` + usersJSON(userJSON("", 1001, "admin")) + `}`, "user ID required"},
		{"blank user ID", `{` + usersJSON(userJSON(" ", 1001, "admin")) + `}`, "user ID required"},
		{"unknown field", `{` + usersJSON(`{"user_id":"u1","telegram_user_id":"1001","role":"admin","rank":1}`) + `}`, "unknown field"},
		{"foreign chat", `{` + usersJSON(admin, `{"user_id":"u2","telegram_user_id":"1002","chat_id":"1001","role":"member"}`) + `}`, "chat ID"},
		{"shared chat", `{` + usersJSON(`{"user_id":"u1","telegram_user_id":"1001","chat_id":"-5","role":"admin"}`, `{"user_id":"u2","telegram_user_id":"1002","chat_id":"-5","role":"member"}`) + `}`, "chat ID"},
		{"admin list names a member", `{"telegram":{"admin_user_ids":[1001,1002]},` + usersJSON(admin, member) + `}`, "disagree"},
		{"admin list misses an admin", `{"telegram":{"admin_user_ids":[1001]},` + usersJSON(admin, userJSON("u2", 1002, "admin")) + `}`, "disagree"},
		{"admin outside allowlist", `{"telegram":{"allowed_user_ids":[1002]},` + usersJSON(admin, member) + `}`, "subset"},
		{"unknown discovery user", `{"discovery":{"user_ids":["u7"]},` + usersJSON(admin) + `}`, "discovery user"},
		{"negative match budget", `{"discovery":{"max_matches_per_user_per_tick":-1}}`, "matches per user"},
		{"negative notification budget", `{"telegram":{"max_notifications_per_user_per_day":-1}}`, "notifications per user"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseText(t, tc.text)
			if tc.want == "" && err != nil {
				t.Fatal(err)
			}
			if tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestPerUserBudgetDefaults(t *testing.T) {
	candidate := `"candidate":{"user_id":"u1","telegram_user_id":"1001"}`
	limits := `"discovery":{"max_matches_per_user_per_tick":7},"telegram":{"max_notifications_per_user_per_day":3}`
	for _, tc := range []struct {
		name, text    string
		matches, sent int
	}{
		{"users", `{` + usersJSON(userJSON("u1", 1001, "admin")) + `}`, 200, 20},
		{"users with limits", `{` + limits + `,` + usersJSON(userJSON("u1", 1001, "admin")) + `}`, 7, 3},
		{"candidate stays unlimited", `{` + candidate + `}`, 0, 0},
		{"candidate with limits", `{` + limits + `,` + candidate + `}`, 7, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := parseText(t, tc.text)
			if err != nil {
				t.Fatal(err)
			}
			if c.Discovery.MaxMatchesPerUserPerTick != tc.matches || c.Telegram.MaxNotificationsPerUserPerDay != tc.sent {
				t.Errorf("budgets = %d %d", c.Discovery.MaxMatchesPerUserPerTick, c.Telegram.MaxNotificationsPerUserPerDay)
			}
		})
	}
}

func TestMultiUserExample(t *testing.T) {
	data, err := os.ReadFile("../../configs/jobradar.multi-user.json")
	if err != nil {
		t.Fatal(err)
	}
	c, err := Parse(context.Background(), data)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.EffectiveUsers()) != 3 || len(c.Telegram.AdminUserIDs) != 1 {
		t.Errorf("users = %d, admins = %d", len(c.EffectiveUsers()), len(c.Telegram.AdminUserIDs))
	}
}
