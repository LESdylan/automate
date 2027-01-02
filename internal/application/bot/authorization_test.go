package bot_test

import (
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/application/bot"
	"github.com/LESdylan/automate/internal/domain/applications"
	"github.com/LESdylan/automate/internal/domain/candidates"
	"github.com/LESdylan/automate/internal/domain/sources"
	"github.com/LESdylan/automate/internal/domain/tasks"
)

const (
	memberTelegram = int64(1002)
	memberUser     = "u2"
	adminRefusal   = "Only admins can use this command."
	disabledReply  = "This account is disabled."
)

func expectedCommandRoles() map[string]string {
	return map[string]string{
		"start": "member", "help": "member", "latest": "member", "top": "member",
		"saved": "member", "applied": "member", "preferences": "member", "keys": "member", "companies": "member",
		"suggest": "member", "sources": "member", "stats": "member",
		"addcompany": "admin", "removecompany": "admin", "approve": "admin", "reject": "admin",
		"prep": "admin", "health": "admin", "budget": "admin", "pause": "admin", "resume": "admin",
	}
}

func expectedCallbackRoles() map[string]string {
	return map[string]string{"save": "member", "ignore": "member", "applied": "member", "more": "member", "less": "member", "prep": "admin"}
}

func commandArguments(name string) string {
	switch name {
	case "addcompany":
		return " lever newboard"
	case "removecompany":
		return " greenhouse orbit"
	case "suggest", "approve", "reject":
		return " greenhouse:pending"
	case "prep":
		return " " + jobA
	default:
		return ""
	}
}

func sharedFixture(t *testing.T) botFixture {
	t.Helper()
	f := newBotFixture(t).withDiscovery(t, []int64{allowedUser})
	f.seedCandidate(t, "greenhouse:pending", sources.Pending)
	seedJob(t, f.store, jobC, "Private Title", epoch().Add(-3*time.Hour))
	if err := f.store.PutUser(t.Context(), candidates.User{UserID: memberUser, TelegramUserID: "1002", ChatID: ptr("1002"), Enabled: true}, 0); err != nil {
		t.Fatal(err)
	}
	f.cfg.AllowedUserIDs = []int64{allowedUser, memberTelegram}
	f.cfg.UserIDs = []string{domainUser, memberUser}
	return f
}

func (f botFixture) send(t *testing.T, id, from int64, text string) string {
	t.Helper()
	before := len(f.messenger.messages())
	f.messenger.updates = []app.Update{{ID: id, UserID: from, ChatID: from, Text: text}}
	f.run(t)
	sent := f.messenger.messages()[before:]
	if len(sent) != 1 || sent[0].ChatID != from {
		t.Fatalf("%s: replies = %+v, want one to %d", text, sent, from)
	}
	return sent[0].Text
}

func (f botFixture) pressAs(t *testing.T, id, from int64, data string) string {
	t.Helper()
	before := len(f.messenger.acknowledgements())
	f.messenger.updates = []app.Update{{ID: id, UserID: from, ChatID: from, Callback: data, CallbackID: "cb"}}
	f.run(t)
	acks := f.messenger.acknowledgements()[before:]
	if len(acks) != 1 {
		t.Fatalf("%s: acknowledgements = %+v, want one", data, acks)
	}
	return acks[0].text
}

func encoded(t *testing.T, values ...any) string {
	t.Helper()
	raw, err := json.Marshal(values)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func (f botFixture) personal(t *testing.T, userID string) string {
	t.Helper()
	ctx := t.Context()
	user, _ := f.store.GetUser(ctx, userID)
	profile, _ := f.store.GetProfile(ctx, userID)
	prefs, _ := f.store.GetPreferences(ctx, userID)
	matches, err := f.store.ListMatches(ctx, userID, 100, "")
	if err != nil {
		t.Fatal(err)
	}
	list, err := f.store.ListApplications(ctx, userID, 100, "")
	if err != nil {
		t.Fatal(err)
	}
	var feedback []candidates.UserFeedback
	for _, jobID := range []string{jobA, jobB, jobC} {
		if entry, err := f.store.GetFeedback(ctx, userID, jobID); err == nil {
			feedback = append(feedback, entry)
		}
	}
	return encoded(t, user, profile, prefs, matches, list, feedback)
}

func (f botFixture) shared(t *testing.T) string {
	t.Helper()
	list, err := f.store.ListSources(t.Context(), 100, "")
	if err != nil {
		t.Fatal(err)
	}
	return encoded(t, list, len(f.control.pauses), len(f.control.resumes))
}

func TestAuthorizationTableIsComplete(t *testing.T) {
	if got := bot.CommandRoles(); !maps.Equal(got, expectedCommandRoles()) {
		t.Errorf("registered commands = %v, want %v", got, expectedCommandRoles())
	}
	if got := bot.CallbackRoles(); !maps.Equal(got, expectedCallbackRoles()) {
		t.Errorf("registered callbacks = %v, want %v", got, expectedCallbackRoles())
	}
	var listed []string
	for _, line := range regexp.MustCompile(`(?m)^/([a-z]+)`).FindAllStringSubmatch(bot.HelpText, -1) {
		listed = append(listed, line[1])
	}
	slices.Sort(listed)
	if want := slices.Sorted(maps.Keys(expectedCommandRoles())); !slices.Equal(listed, want) {
		t.Errorf("help lists %v, want %v", listed, want)
	}
}

func TestRolesAreEnforced(t *testing.T) {
	for name, role := range expectedCommandRoles() {
		t.Run(name, func(t *testing.T) {
			f := sharedFixture(t)
			text := "/" + name + commandArguments(name)
			before := f.shared(t)
			reply := f.send(t, 30, memberTelegram, text)
			if (reply == adminRefusal) != (role == "admin") {
				t.Errorf("member reply = %q for role %s", reply, role)
			}
			if role == "admin" && f.shared(t) != before {
				t.Error("a refused command changed shared state")
			}
			if f.send(t, 31, allowedUser, text) == adminRefusal {
				t.Error("an admin was refused")
			}
		})
	}
}

func TestMemberCannotReachAdminCommandsByVariation(t *testing.T) {
	for _, text := range []string{"/PAUSE", "/pause@somebot", "pause", "  /pause now", "/Resume@x"} {
		f := sharedFixture(t)
		before := f.shared(t)
		if reply := f.send(t, 30, memberTelegram, text); reply != adminRefusal {
			t.Errorf("%q: reply = %q", text, reply)
		}
		if f.shared(t) != before {
			t.Errorf("%q changed shared state", text)
		}
	}
}

func TestCommandsNeverTouchAnotherUser(t *testing.T) {
	for name := range expectedCommandRoles() {
		t.Run(name, func(t *testing.T) {
			assertCommandExposesNothing(t, sharedFixture(t), name)
		})
	}
	f := sharedFixture(t)
	if reply := f.send(t, 40, memberTelegram, "/stats"); !strings.Contains(reply, "\nmatches: 0\nnotifications: 0\napplications: 0") {
		t.Errorf("member statistics = %q", reply)
	}
}

func assertCommandExposesNothing(t *testing.T, f botFixture, name string) {
	t.Helper()
	before := f.personal(t, domainUser)
	for i, args := range []string{commandArguments(name), " " + domainUser, " " + jobA} {
		reply := f.send(t, int64(30+i), memberTelegram, "/"+name+args)
		for _, private := range []string{"Backend Engineer", "Platform Engineer", jobA, jobB, "paris", "1001"} {
			if strings.Contains(reply, private) {
				t.Errorf("reply to %q exposes %q: %s", args, private, reply)
			}
		}
	}
	if f.personal(t, domainUser) != before {
		t.Error("another user's records changed")
	}
}

func TestForgedCallbacksNeverTouchAnotherUser(t *testing.T) {
	for action := range expectedCallbackRoles() {
		t.Run(action, func(t *testing.T) {
			assertForgedCallback(t, sharedFixture(t), action)
		})
	}
}

func assertForgedCallback(t *testing.T, f botFixture, action string) {
	t.Helper()
	if err := f.store.PutFeedback(t.Context(), candidates.UserFeedback{
		UserID: domainUser, JobID: jobA, Preference: candidates.More, ChangedAt: epoch(), ActionID: "seed",
	}, 0); err != nil {
		t.Fatal(err)
	}
	before := f.personal(t, domainUser)
	for i, target := range []string{
		jobA, jobB, domainUser, "notice-" + jobA, domainUser + "/" + jobA, domainUser + "#" + jobA,
		domainUser + ":" + jobA, "../" + domainUser + "/" + jobA,
	} {
		f.pressAs(t, int64(30+i), memberTelegram, action+":"+target)
		if f.personal(t, domainUser) != before {
			t.Fatalf("%s:%s changed another user's records", action, target)
		}
	}
	if action == "prep" {
		if open, err := f.store.ListTasks(t.Context(), tasks.Open, 100); err != nil || len(open) != 0 {
			t.Errorf("a member queued a draft: %+v, %v", open, err)
		}
		return
	}
	if action == "more" || action == "less" {
		if _, err := f.store.GetFeedback(t.Context(), memberUser, jobA); err != nil {
			t.Errorf("the sender's own feedback is missing: %v", err)
		}
		return
	}
	own, err := f.store.GetApplication(t.Context(), memberUser, jobA)
	if err != nil {
		t.Fatal(err)
	}
	if own.UserID != memberUser || own.History[len(own.History)-1].Actor != strconv.FormatInt(memberTelegram, 10) {
		t.Errorf("own application = %+v", own)
	}
}

func TestSharedChatIDNeverSelectsAnotherAccount(t *testing.T) {
	f := sharedFixture(t)
	user, err := f.store.GetUser(t.Context(), domainUser)
	if err != nil {
		t.Fatal(err)
	}
	user.ChatID = ptr("1002")
	if err := f.store.PutUser(t.Context(), user, user.Version); err != nil {
		t.Fatal(err)
	}
	if reply := f.send(t, 30, memberTelegram, "/latest"); reply != "No open matches above your threshold." {
		t.Errorf("reply = %q", reply)
	}
}

func TestDisabledAccountsAreRefusedEverything(t *testing.T) {
	for telegram, id := range map[int64]string{memberTelegram: memberUser, allowedUser: domainUser} {
		assertDisabledAccountRefused(t, telegram, id)
	}
}

func assertDisabledAccountRefused(t *testing.T, telegram int64, id string) {
	t.Helper()
	f := sharedFixture(t)
	user, err := f.store.GetUser(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	user.Enabled = false
	if err := f.store.PutUser(t.Context(), user, user.Version); err != nil {
		t.Fatal(err)
	}
	before, own := f.shared(t), f.personal(t, id)
	update := int64(30)
	for name := range expectedCommandRoles() {
		if reply := f.send(t, update, telegram, "/"+name+commandArguments(name)); reply != disabledReply {
			t.Errorf("%s /%s: reply = %q", id, name, reply)
		}
		update++
	}
	if reply := f.send(t, update, telegram, "/unknown"); reply != disabledReply {
		t.Errorf("%s /unknown: reply = %q", id, reply)
	}
	for action := range expectedCallbackRoles() {
		update++
		if ack := f.pressAs(t, update, telegram, action+":"+jobC); ack != disabledReply {
			t.Errorf("%s %s: ack = %q", id, action, ack)
		}
	}
	if f.shared(t) != before || f.personal(t, id) != own {
		t.Errorf("%s: a disabled account changed records", id)
	}
}

func TestSavedListsShowOnlyTheSendersJobs(t *testing.T) {
	f := sharedFixture(t)
	f.pressAs(t, 30, memberTelegram, "save:"+jobC)
	if got, err := f.store.GetApplication(t.Context(), memberUser, jobC); err != nil || got.State != applications.Saved {
		t.Fatalf("application = %+v, %v", got, err)
	}
	if reply := f.send(t, 31, memberTelegram, "/saved"); !strings.Contains(reply, "Private Title") || strings.Contains(reply, "Backend") {
		t.Errorf("member list = %q", reply)
	}
	if reply := f.send(t, 32, allowedUser, "/saved"); strings.Contains(reply, "Private Title") || !strings.Contains(reply, "Backend") {
		t.Errorf("admin list = %q", reply)
	}
}

func TestAmbiguousChatIDSelectsNoAccount(t *testing.T) {
	f := sharedFixture(t)
	for _, id := range []string{domainUser, memberUser} {
		user, err := f.store.GetUser(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		user.ChatID = ptr("1003")
		if err := f.store.PutUser(t.Context(), user, user.Version); err != nil {
			t.Fatal(err)
		}
	}
	f.cfg.AllowedUserIDs = append(f.cfg.AllowedUserIDs, 1003)
	if reply := f.send(t, 30, 1003, "/latest"); !strings.HasPrefix(reply, "No candidate profile") {
		t.Errorf("reply = %q", reply)
	}
}
