package runtime

import (
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/LESdylan/automate/internal/config"
	"github.com/LESdylan/automate/internal/infrastructure/mock"
)

func countingMock(t *testing.T) (string, *atomic.Int64) {
	t.Helper()
	handler, requests := mock.New(), new(atomic.Int64)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/_mock/") && !strings.HasPrefix(r.URL.Path, "/bot") {
			requests.Add(1)
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv.URL, requests
}

func sharedBoardConfig(t *testing.T, url string, users ...config.User) config.Config {
	t.Helper()
	c := telegramConfig(t, url)
	c.Candidate, c.Users = config.Default().Candidate, users
	c.Discovery.UserIDs, c.Telegram.AllowedUserIDs, c.Telegram.ChatID = nil, nil, 0
	return c
}

func titledUser(id, telegram, role, title string) config.User {
	u := exampleUser(id, telegram, role)
	u.Titles, u.AcceptedSeniorityLevels = []string{title}, []string{"junior"}
	return u
}

func threeUsers() []config.User {
	return []config.User{
		titledUser("u1", "1001", config.RoleAdmin, "Backend Engineer"),
		titledUser("u2", "1002", config.RoleMember, "Data Scientist"),
		titledUser("u3", "1003", config.RoleMember, "Product Designer"),
	}
}

func TestThreeUsersOnOneBoardEachReceiveTheirJobOnce(t *testing.T) {
	url, _ := countingMock(t)
	c := sharedBoardConfig(t, url, threeUsers()...)
	r := newWiredRuntime(t, c)
	runTick(t, r)
	if got := mockSentMessages(t, url); len(got) != 0 {
		t.Fatalf("the silent baseline sent %+v", got)
	}
	want := map[float64]string{1001: "backend engineer", 1002: "data scientist", 1003: "product designer"}
	publishTitledJob(t, url, "31", "junior "+want[1001])
	publishTitledJob(t, url, "32", "junior "+want[1002])
	publishTitledJob(t, url, "33", "junior "+want[1003])
	redueSource(t, r, "greenhouse:orbit")
	runTick(t, r)
	runTick(t, r)
	assertUserMessages(t, url, want, "first run")
	assertNoForeignMatches(t, r, c.Users)
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	restarted := newWiredRuntime(t, c)
	redueSource(t, restarted, "greenhouse:orbit")
	for range 3 {
		runTick(t, restarted)
	}
	assertUserMessages(t, url, want, "after a restart")
}

func assertUserMessages(t *testing.T, url string, want map[float64]string, stage string) {
	t.Helper()
	messages := mockSentMessages(t, url)
	got := make(map[float64]string)
	for _, m := range messages {
		chat, _ := m["chat_id"].(float64)
		got[chat] += fmt.Sprint(m["text"])
	}
	if len(messages) != 3 {
		t.Fatalf("%s: %d messages, want 3: %+v", stage, len(messages), messages)
	}
	for chat, title := range want {
		for other, foreign := range want {
			if strings.Contains(got[chat], foreign) != (other == chat) {
				t.Errorf("%s: chat %v received %q, want only %q", stage, chat, got[chat], title)
			}
		}
	}
}

func assertNoForeignMatches(t *testing.T, r *Runtime, users []config.User) {
	t.Helper()
	foreignJob := map[string]string{"u1": "32", "u2": "33", "u3": "31"}
	for _, u := range users {
		page, err := r.matches.ListMatches(t.Context(), u.UserID, 100, "")
		if err != nil {
			t.Fatal(err)
		}
		badID := jobIDFor(t, r, foreignJob[u.UserID])
		for _, m := range page.Items {
			if m.JobID == badID {
				t.Errorf("%s has a match for a job that does not fit", u.UserID)
			}
		}
	}
}

func TestUsersShareOneFetchPerBoard(t *testing.T) {
	measure := func(users ...config.User) int64 {
		url, requests := countingMock(t)
		r := newWiredRuntime(t, sharedBoardConfig(t, url, users...))
		runTick(t, r)
		publishTitledJob(t, url, "31", "Junior Backend Engineer")
		redueSource(t, r, "greenhouse:orbit")
		runTick(t, r)
		return requests.Load()
	}
	one, three := measure(threeUsers()[0]), measure(threeUsers()...)
	if one == 0 || three != one {
		t.Errorf("provider requests: %d for three users, %d for one", three, one)
	}
}

func TestDisabledUserReceivesNothingFromTheRuntime(t *testing.T) {
	url, _ := countingMock(t)
	users := []config.User{threeUsers()[0], titledUser("u2", "1002", config.RoleMember, "Backend Engineer")}
	users[1].Enabled = false
	r := newWiredRuntime(t, sharedBoardConfig(t, url, users...))
	runTick(t, r)
	publishTitledJob(t, url, "31", "Junior Backend Engineer")
	redueSource(t, r, "greenhouse:orbit")
	runTick(t, r)
	messages := mockSentMessages(t, url)
	if len(messages) != 1 || messages[0]["chat_id"] != float64(1001) {
		t.Errorf("messages = %+v, want one for the enabled user", messages)
	}
	page, err := r.matches.ListMatches(t.Context(), "u2", 100, "")
	if err != nil || len(page.Items) != 0 {
		t.Errorf("disabled user matches = %+v, %v", page.Items, err)
	}
}

func TestDerivedAllowlistAndRolesReachTheWebhook(t *testing.T) {
	url, _ := countingMock(t)
	c := sharedBoardConfig(t, url, threeUsers()...)
	c.Users[2].Enabled = false
	c.Telegram.Mode, c.Telegram.Webhook.Secret = "webhook", "hook-secret"
	r, err := New(t.Context(), c, slog.New(slog.DiscardHandler), AllowWebhook())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	for i, from := range []int{1002, 1001, 1003, 9999} {
		postWebhook(t, r, fmt.Sprintf(`{"update_id":%d,"message":{"message_id":1,"from":{"id":%d},"chat":{"id":%d},"text":"/budget"}}`, i+1, from, from))
	}
	runTick(t, r)
	replies := make(map[float64]string)
	for _, m := range mockSentMessages(t, url) {
		chat, _ := m["chat_id"].(float64)
		replies[chat] = fmt.Sprint(m["text"])
	}
	if len(replies) != 3 || !strings.HasPrefix(replies[1001], "Budget") ||
		!strings.Contains(replies[1002], "Only admins") || !strings.Contains(replies[1003], "disabled") {
		t.Errorf("replies = %+v", replies)
	}
}

func TestDailyBudgetIsWiredPerUser(t *testing.T) {
	url, _ := countingMock(t)
	users := []config.User{threeUsers()[0], titledUser("u2", "1002", config.RoleMember, "Data Scientist")}
	c := sharedBoardConfig(t, url, users...)
	c.Telegram.MaxNotificationsPerUserPerDay = 1
	r := newWiredRuntime(t, c)
	runTick(t, r)
	for i, title := range []string{"Junior Backend Engineer", "Junior Backend Engineer Payments", "Junior Data Scientist"} {
		publishTitledJob(t, url, fmt.Sprint(31+i), title)
	}
	redueSource(t, r, "greenhouse:orbit")
	runTick(t, r)
	runTick(t, r)
	chats := make(map[any]int)
	for _, m := range mockSentMessages(t, url) {
		chats[m["chat_id"]]++
	}
	if len(chats) != 2 || chats[float64(1001)] != 1 || chats[float64(1002)] != 1 {
		t.Errorf("messages per chat = %v, want one each", chats)
	}
}
