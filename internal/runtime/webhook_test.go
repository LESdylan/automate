package runtime

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/univers42/jobRadar42/internal/config"
	"github.com/univers42/jobRadar42/internal/infrastructure/mock"
)

func webhookConfig(t *testing.T, url string) config.Config {
	t.Helper()
	c := telegramConfig(t, url)
	c.Telegram.Mode = "webhook"
	c.Telegram.Webhook.Secret = "hook-secret"
	return c
}

func mockCalls(t *testing.T, base string) map[string]int {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, base+"/_mock/calls", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var calls map[string]int
	if err := json.NewDecoder(resp.Body).Decode(&calls); err != nil {
		t.Fatal(err)
	}
	return calls
}

func postWebhook(t *testing.T, r *Runtime, body string) {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/telegram/webhook", strings.NewReader(body))
	req.Header.Set("X-Telegram-Bot-Api-Secret-Token", "hook-secret")
	w := httptest.NewRecorder()
	r.Webhook().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("webhook: status %d", w.Code)
	}
}

func TestWebhookModeNeedsAListenerAndAToken(t *testing.T) {
	for _, tc := range []struct {
		name, mode, token string
		opts              []Option
		refused           bool
	}{
		{"polling", "polling", "123456:mock-token", nil, false},
		{"webhook without a listener", "webhook", "123456:mock-token", nil, true},
		{"webhook without a token", "webhook", "", []Option{AllowWebhook()}, true},
		{"webhook with a listener", "webhook", "123456:mock-token", []Option{AllowWebhook()}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := webhookConfig(t, "http://127.0.0.1:1")
			c.Telegram.Mode, c.Telegram.Token = tc.mode, tc.token
			r, err := New(t.Context(), c, slog.New(slog.DiscardHandler), tc.opts...)
			if errors.Is(err, ErrWebhookMode) != tc.refused || (err != nil) != tc.refused {
				t.Fatalf("err = %v", err)
			}
			if err != nil {
				return
			}
			t.Cleanup(func() { _ = r.Close() })
			if (r.Webhook() != nil) != (tc.mode == "webhook") {
				t.Errorf("webhook handler present = %v in %s mode", r.Webhook() != nil, tc.mode)
			}
		})
	}
}

func TestWebhookUpdatesAreAnsweredOnceByTheTick(t *testing.T) {
	srv := httptest.NewServer(mock.New())
	defer srv.Close()
	r, err := New(t.Context(), webhookConfig(t, srv.URL), slog.New(slog.DiscardHandler), AllowWebhook())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	tick := func(want int) {
		t.Helper()
		if report, err := r.Run(t.Context()); err != nil || report.Outcome != "completed" {
			t.Fatal(report, err)
		}
		if got := len(mockSentMessages(t, srv.URL)); got != want {
			t.Fatalf("replies = %d, want %d", got, want)
		}
	}
	first := `{"update_id":1,"message":{"message_id":1,"from":{"id":1001},"chat":{"id":1001},"text":"/status"}}`
	postWebhook(t, r, first)
	if got := len(mockSentMessages(t, srv.URL)); got != 0 {
		t.Fatalf("the handler sent %d messages outside the tick", got)
	}
	tick(1)
	postWebhook(t, r, first)
	tick(1)
	postWebhook(t, r, strings.Replace(first, `"update_id":1`, `"update_id":2`, 1))
	tick(2)
	offset, err := r.store.GetTelegramOffset(t.Context())
	if err != nil || offset.NextUpdateID == nil || *offset.NextUpdateID != 3 {
		t.Fatalf("offset = %+v %v", offset, err)
	}
	if calls := mockCalls(t, srv.URL); calls["getUpdates"] != 0 || calls["setWebhook"] != 0 || calls["deleteWebhook"] != 0 {
		t.Errorf("calls = %v", calls)
	}
}
