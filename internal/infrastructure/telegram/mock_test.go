package telegram_test

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	app "github.com/univers42/jobRadar42/internal/application"
	"github.com/univers42/jobRadar42/internal/infrastructure/mock"
	"github.com/univers42/jobRadar42/internal/infrastructure/telegram"
)

const mockToken = "123456:mock-token"

func mockClient(t *testing.T) (*telegram.Client, string) {
	t.Helper()
	srv := httptest.NewServer(mock.New())
	t.Cleanup(srv.Close)
	c, err := telegram.New(telegram.Config{BaseURL: srv.URL, Token: mockToken, Timeout: 5 * time.Second, MaxBodyBytes: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	return c, srv.URL
}

func mockPost(t *testing.T, url, body string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("%s: status %d", url, resp.StatusCode)
	}
}

func mockSent(t *testing.T, base string) []map[string]any {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, base+"/_mock/sent", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	var sent []map[string]any
	if err := json.Unmarshal(raw, &sent); err != nil {
		t.Fatalf("%s: %v", raw, err)
	}
	return sent
}

func TestMockPoll(t *testing.T) {
	c, base := mockClient(t)
	ctx := t.Context()
	for _, body := range []string{
		`{"update_id":1,"message":{"message_id":5,"from":{"id":7},"chat":{"id":42},"text":"/help"}}`,
		`{"update_id":2,"callback_query":{"id":"cb-1","from":{"id":7},"data":"save:42","message":{"message_id":5,"chat":{"id":42}}}}`,
		`{"update_id":3,"poll_answer":{"poll_id":"p"}}`,
	} {
		mockPost(t, base+"/_mock/updates", body)
	}
	for _, tc := range []struct {
		name   string
		offset int64
		want   []app.Update
	}{
		{
			name: "all",
			want: []app.Update{
				{ID: 1, UserID: 7, ChatID: 42, Text: "/help", MessageID: 5},
				{ID: 2, UserID: 7, ChatID: 42, Callback: "save:42", CallbackID: "cb-1", MessageID: 5},
				{ID: 3},
			},
		},
		{name: "offset", offset: 3, want: []app.Update{{ID: 3}}},
		{name: "past the end", offset: 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := c.Poll(ctx, tc.offset, 100)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("updates = %#v, want %#v", got, tc.want)
			}
		})
	}
}

func TestMockSendAndAcknowledge(t *testing.T) {
	c, base := mockClient(t)
	ctx := t.Context()
	if err := c.Send(ctx, app.Message{ChatID: 42, Text: "hello &amp; welcome", Buttons: [][]app.Button{
		{{Text: "Apply", URL: "https://example.org/apply"}},
		{{Text: "Save", Data: "save:42"}},
	}}); err != nil {
		t.Fatal(err)
	}
	if err := c.Acknowledge(ctx, "cb-1", "Saved"); err != nil {
		t.Fatal(err)
	}
	sent := mockSent(t, base)
	want := []map[string]any{
		{
			"method": "sendMessage", "chat_id": float64(42), "text": "hello &amp; welcome", "parse_mode": "HTML",
			"link_preview_options": map[string]any{"is_disabled": true},
			"reply_markup": map[string]any{"inline_keyboard": []any{
				[]any{map[string]any{"text": "Apply", "url": "https://example.org/apply"}},
				[]any{map[string]any{"text": "Save", "callback_data": "save:42"}},
			}},
		},
		{"method": "answerCallbackQuery", "callback_query_id": "cb-1", "text": "Saved"},
	}
	if !reflect.DeepEqual(sent, want) {
		t.Errorf("sent = %#v, want %#v", sent, want)
	}
}

func TestMockRateLimited(t *testing.T) {
	c, base := mockClient(t)
	mockPost(t, base+"/_mock/failures", `{"path":"/bot`+mockToken+`/sendMessage","status":429,"retry_after":"5"}`)
	err := c.Send(t.Context(), app.Message{ChatID: 42, Text: "hello"})
	var e *telegram.Error
	if !errors.As(err, &e) {
		t.Fatalf("err = %v, want a telegram error", err)
	}
	if e.Code != 429 || telegram.Permanent(err) || telegram.Uncertain(err) {
		t.Errorf("error = %+v", e)
	}
	if strings.Contains(err.Error(), mockToken) {
		t.Errorf("error leaks the token: %v", err)
	}
}

func TestMockOversized(t *testing.T) {
	c, base := mockClient(t)
	mockPost(t, base+"/_mock/failures", `{"path":"/bot`+mockToken+`/getUpdates","oversized":true}`)
	_, err := c.Poll(t.Context(), 0, 100)
	if err == nil || !telegram.Uncertain(err) {
		t.Fatalf("err = %v, want an uncertain error", err)
	}
	if strings.Contains(err.Error(), mockToken) {
		t.Errorf("error leaks the token: %v", err)
	}
}
