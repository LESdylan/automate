package telegram_test

import (
	"reflect"
	"testing"

	app "github.com/univers42/jobRadar42/internal/application"
	"github.com/univers42/jobRadar42/internal/infrastructure/telegram"
)

func updateIDs(updates []app.Update) []int64 {
	ids := []int64{}
	for _, u := range updates {
		ids = append(ids, u.ID)
	}
	return ids
}

func TestInboxPoll(t *testing.T) {
	inbox := &telegram.Inbox{}
	for _, id := range []int64{12, 10, 11, 13, 11} {
		if !inbox.Add(app.Update{ID: id}) {
			t.Fatalf("update %d refused", id)
		}
	}
	for _, tc := range []struct {
		name   string
		offset int64
		limit  int
		want   []int64
	}{
		{"all in order", 0, 100, []int64{10, 11, 12, 13}},
		{"limit keeps the rest", 0, 2, []int64{10, 11}},
		{"unconfirmed updates are returned again", 0, 100, []int64{10, 11, 12, 13}},
		{"next update ID is included", 11, 100, []int64{11, 12, 13}},
		{"confirmed updates are gone", 0, 100, []int64{11, 12, 13}},
		{"past the end", 14, 100, []int64{}},
		{"empty", 0, 100, []int64{}},
	} {
		got, err := inbox.Poll(t.Context(), tc.offset, tc.limit)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if !reflect.DeepEqual(updateIDs(got), tc.want) {
			t.Fatalf("%s: ids = %v, want %v", tc.name, updateIDs(got), tc.want)
		}
	}
	for _, limit := range []int{0, 101} {
		if _, err := inbox.Poll(t.Context(), 0, limit); !telegram.Permanent(err) {
			t.Errorf("limit %d: err = %v", limit, err)
		}
	}
}

func TestInboxFull(t *testing.T) {
	inbox := &telegram.Inbox{}
	for id := range int64(200) {
		if !inbox.Add(app.Update{ID: id + 1}) {
			t.Fatalf("update %d refused", id+1)
		}
	}
	if inbox.Add(app.Update{ID: 201}) {
		t.Error("a full inbox accepted a new update")
	}
	if !inbox.Add(app.Update{ID: 200}) {
		t.Error("a full inbox refused a duplicate")
	}
	if _, err := inbox.Poll(t.Context(), 2, 100); err != nil {
		t.Fatal(err)
	}
	if !inbox.Add(app.Update{ID: 201}) {
		t.Error("a confirmed update did not free its place")
	}
}

func TestInboxMessenger(t *testing.T) {
	c, base := mockClient(t)
	inbox := &telegram.Inbox{}
	inbox.Add(app.Update{ID: 5, Text: "/help"})
	m := inbox.Messenger(c)
	got, err := m.Poll(t.Context(), 0, 100)
	if err != nil || !reflect.DeepEqual(updateIDs(got), []int64{5}) {
		t.Fatalf("poll = %v %v", got, err)
	}
	if err := m.Send(t.Context(), app.Message{ChatID: 42, Text: "hello"}); err != nil {
		t.Fatal(err)
	}
	if err := m.Acknowledge(t.Context(), "cb-1", "Saved"); err != nil {
		t.Fatal(err)
	}
	want := map[string]int{"sendMessage": 1, "answerCallbackQuery": 1}
	if calls := mockCalls(t, base); !reflect.DeepEqual(calls, want) {
		t.Errorf("calls = %v, want %v", calls, want)
	}
}
