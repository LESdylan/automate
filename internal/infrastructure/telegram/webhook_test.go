package telegram_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	app "github.com/univers42/jobRadar42/internal/application"
	"github.com/univers42/jobRadar42/internal/infrastructure/telegram"
)

const (
	hookPath      = "/telegram/webhook"
	hookSecret    = "hook_secret-42"
	webhookHeader = "X-Telegram-Bot-Api-Secret-Token"
)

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

func newHook(t *testing.T, log *slog.Logger) (*telegram.Webhook, *telegram.Inbox) {
	t.Helper()
	inbox := &telegram.Inbox{}
	h, err := telegram.NewWebhook(telegram.WebhookConfig{Path: hookPath, Secret: hookSecret, AllowedUserIDs: []int64{7}, Log: log}, inbox)
	if err != nil {
		t.Fatal(err)
	}
	return h, inbox
}

func deliver(t *testing.T, h http.Handler, method, path, secret, remote string, body io.Reader) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), method, path, body)
	if secret != "" {
		r.Header.Set(webhookHeader, secret)
	}
	if remote != "" {
		r.RemoteAddr = remote
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func messageUpdate(id, user int64) string {
	return fmt.Sprintf(`{"update_id":%d,"message":{"message_id":5,"from":{"id":%d},"chat":{"id":42},"text":"private words"}}`, id, user)
}

func TestWebhookRequests(t *testing.T) {
	for _, tc := range []struct {
		name, method, path, secret, body string
		want                             int
		queued                           []int64
	}{
		{"message", "POST", hookPath, hookSecret, messageUpdate(3, 7), 200, []int64{3}},
		{"callback", "POST", hookPath, hookSecret, `{"update_id":4,"callback_query":{"id":"cb","from":{"id":7},"data":"save:1"}}`, 200, []int64{4}},
		{"missing secret", "POST", hookPath, "", messageUpdate(3, 7), 401, []int64{}},
		{"wrong secret", "POST", hookPath, hookSecret + "x", messageUpdate(3, 7), 401, []int64{}},
		{"get", "GET", hookPath, hookSecret, "", 405, []int64{}},
		{"put", "PUT", hookPath, hookSecret, messageUpdate(3, 7), 405, []int64{}},
		{"other path", "POST", "/other", hookSecret, messageUpdate(3, 7), 404, []int64{}},
		{"trailing slash", "POST", hookPath + "/", hookSecret, messageUpdate(3, 7), 404, []int64{}},
		{"user outside the allowlist", "POST", hookPath, hookSecret, messageUpdate(3, 8), 200, []int64{}},
		{"update without a user", "POST", hookPath, hookSecret, `{"update_id":3,"poll_answer":{}}`, 200, []int64{}},
		{"malformed", "POST", hookPath, hookSecret, `{"update_id":`, 400, []int64{}},
		{"no update ID", "POST", hookPath, hookSecret, `{"message":{"from":{"id":7}}}`, 400, []int64{}},
		{"body at the cap", "POST", hookPath, hookSecret, messageUpdate(3, 7) + strings.Repeat(" ", 1<<20-len(messageUpdate(3, 7))), 200, []int64{3}},
		{"body over the cap", "POST", hookPath, hookSecret, messageUpdate(3, 7) + strings.Repeat(" ", 1<<20), 413, []int64{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, inbox := newHook(t, nil)
			w := deliver(t, h, tc.method, tc.path, tc.secret, "", strings.NewReader(tc.body))
			if w.Code != tc.want || w.Body.Len() != 0 {
				t.Errorf("status = %d body = %q, want %d and no body", w.Code, w.Body, tc.want)
			}
			got, err := inbox.Poll(t.Context(), 0, 100)
			if err != nil || !reflect.DeepEqual(updateIDs(got), tc.queued) {
				t.Errorf("queued = %v %v, want %v", got, err, tc.queued)
			}
		})
	}
}

func TestWebhookDecodesLikePolling(t *testing.T) {
	c, base := mockClient(t)
	h, inbox := newHook(t, nil)
	mockPost(t, base+"/_mock/updates", messageUpdate(3, 7))
	polled, err := c.Poll(t.Context(), 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	deliver(t, h, "POST", hookPath, hookSecret, "", strings.NewReader(messageUpdate(3, 7)))
	queued, err := inbox.Poll(t.Context(), 0, 100)
	if err != nil || len(queued) != 1 || !reflect.DeepEqual(polled, queued) {
		t.Errorf("queued = %+v %v, polled = %+v", queued, err, polled)
	}
}

func TestWebhookDuplicateAndFullInbox(t *testing.T) {
	h, inbox := newHook(t, nil)
	post := func(id int64) int {
		return deliver(t, h, "POST", hookPath, hookSecret, "", strings.NewReader(messageUpdate(id, 7))).Code
	}
	if first, second := post(1), post(1); first != 200 || second != 200 {
		t.Fatalf("duplicate: %d %d", first, second)
	}
	if got, err := inbox.Poll(t.Context(), 0, 100); err != nil || len(got) != 1 {
		t.Fatalf("duplicate queued: %v %v", got, err)
	}
	for id := range int64(199) {
		inbox.Add(app.Update{ID: id + 2})
	}
	if code := post(201); code != http.StatusServiceUnavailable {
		t.Errorf("full inbox: status %d", code)
	}
}

func TestWebhookRateLimitsFailuresPerAddress(t *testing.T) {
	h, _ := newHook(t, nil)
	post := func(secret, remote string) int {
		return deliver(t, h, "POST", hookPath, secret, remote, strings.NewReader(messageUpdate(1, 7))).Code
	}
	for i := range 5 {
		if code := post("wrong", fmt.Sprintf("192.0.2.1:%d", 1000+i)); code != 401 {
			t.Fatalf("failure %d: status %d", i, code)
		}
	}
	for _, tc := range []struct {
		name, secret, remote string
		want                 int
	}{
		{"limited", "wrong", "192.0.2.1:2000", 429},
		{"other address", "wrong", "192.0.2.2:2000", 401},
		{"right secret behind the same proxy", hookSecret, "192.0.2.1:2001", 200},
	} {
		if code := post(tc.secret, tc.remote); code != tc.want {
			t.Errorf("%s: status %d, want %d", tc.name, code, tc.want)
		}
	}
}

type gatedBody struct {
	entered chan<- struct{}
	release <-chan struct{}
}

func (b gatedBody) Read([]byte) (int, error) {
	b.entered <- struct{}{}
	<-b.release
	return 0, errors.New("released")
}

func TestWebhookInFlightCap(t *testing.T) {
	h, _ := newHook(t, nil)
	entered, release, done := make(chan struct{}), make(chan struct{}), make(chan int)
	for range 8 {
		go func() {
			done <- deliver(t, h, "POST", hookPath, hookSecret, "", gatedBody{entered, release}).Code
		}()
	}
	for range 8 {
		select {
		case <-entered:
		case <-time.After(5 * time.Second):
			t.Fatal("request never read its body")
		}
	}
	if w := deliver(t, h, "POST", hookPath, hookSecret, "", strings.NewReader(messageUpdate(1, 7))); w.Code != 503 {
		t.Errorf("ninth request: status %d", w.Code)
	}
	close(release)
	for range 8 {
		if code := <-done; code != 400 {
			t.Errorf("released request: status %d", code)
		}
	}
	if w := deliver(t, h, "POST", hookPath, hookSecret, "", strings.NewReader(messageUpdate(1, 7))); w.Code != 200 {
		t.Errorf("after release: status %d", w.Code)
	}
}

func TestWebhookLogsOnlyTheUpdateID(t *testing.T) {
	var logs bytes.Buffer
	h, _ := newHook(t, slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	for _, user := range []int64{7, 987654} {
		deliver(t, h, "POST", hookPath, hookSecret, "192.0.2.1:1", strings.NewReader(messageUpdate(31337, user)))
	}
	deliver(t, h, "POST", hookPath, "wrong-value", "192.0.2.1:1", strings.NewReader(messageUpdate(31337, 7)))
	deliver(t, h, "POST", hookPath, hookSecret, "192.0.2.1:1", strings.NewReader("private words"))
	if !strings.Contains(logs.String(), `"update_id":31337`) {
		t.Errorf("update ID not logged: %s", &logs)
	}
	for _, private := range []string{"private words", "987654", "192.0.2.1", hookSecret, "wrong-value"} {
		if strings.Contains(logs.String(), private) {
			t.Errorf("logs contain %q: %s", private, &logs)
		}
	}
}

func TestWebhookServerLimits(t *testing.T) {
	h, _ := newHook(t, nil)
	srv := &http.Server{ReadHeaderTimeout: time.Hour}
	h.Apply(srv)
	for name, d := range map[string]time.Duration{"read": srv.ReadTimeout, "header": srv.ReadHeaderTimeout, "write": srv.WriteTimeout, "idle": srv.IdleTimeout} {
		if d <= 0 || d > time.Minute {
			t.Errorf("%s timeout = %s", name, d)
		}
	}
	if srv.MaxHeaderBytes <= 0 || srv.ErrorLog == nil {
		t.Error("header cap or error log not set")
	}
}

func TestNewWebhookRejects(t *testing.T) {
	for _, cfg := range []telegram.WebhookConfig{{Path: hookPath}, {Secret: hookSecret}, {Path: "relative", Secret: hookSecret}} {
		if _, err := telegram.NewWebhook(cfg, &telegram.Inbox{}); err == nil {
			t.Errorf("accepted path %q with secret set=%v", cfg.Path, cfg.Secret != "")
		}
	}
}

func TestWebhookAdministration(t *testing.T) {
	c, base := mockClient(t)
	ctx := t.Context()
	if err := c.SetWebhook(ctx, "https://bot.example.org/telegram/webhook", hookSecret); err != nil {
		t.Fatal(err)
	}
	info, err := c.WebhookInfo(ctx)
	if err != nil || info.URL != "https://bot.example.org/telegram/webhook" {
		t.Fatalf("info = %+v %v", info, err)
	}
	if err := c.DeleteWebhook(ctx); err != nil {
		t.Fatal(err)
	}
	if info, err = c.WebhookInfo(ctx); err != nil || info.URL != "" {
		t.Fatalf("info after delete = %+v %v", info, err)
	}
	want := []map[string]any{
		{"method": "setWebhook", "url": "https://bot.example.org/telegram/webhook", "secret_token": hookSecret, "allowed_updates": []any{"message", "callback_query"}, "max_connections": float64(1)},
		{"method": "deleteWebhook"},
	}
	if sent := mockSent(t, base); !reflect.DeepEqual(sent, want) {
		t.Errorf("sent = %#v, want %#v", sent, want)
	}
}

func TestSetWebhookRefuses(t *testing.T) {
	c, base := mockClient(t)
	for _, tc := range []struct{ name, url, secret string }{
		{"empty", "", hookSecret},
		{"http", "http://bot.example.org/hook", hookSecret},
		{"no host", "https:///hook", hookSecret},
		{"relative", "/hook", hookSecret},
		{"credentials", "https://user:pass@bot.example.org/hook", hookSecret},
		{"fragment", "https://bot.example.org/hook#x", hookSecret},
		{"no secret", "https://bot.example.org/hook", ""},
	} {
		if err := c.SetWebhook(t.Context(), tc.url, tc.secret); !telegram.Permanent(err) {
			t.Errorf("%s: err = %v", tc.name, err)
		}
	}
	if calls := mockCalls(t, base); len(calls) != 0 {
		t.Errorf("calls = %v", calls)
	}
}

func TestWebhookAdministrationRedacts(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "getWebhookInfo") {
			_, _ = io.WriteString(w, `{"ok":true,"result":{"url":"https://bot.example.org/`+mockToken+`","last_error_message":"at `+mockToken+`"}}`)
			return
		}
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"ok":false,"error_code":400,"description":"bad `+mockToken+` `+hookSecret+`"}`)
	}))
	defer srv.Close()
	c, err := telegram.New(telegram.Config{BaseURL: srv.URL, Token: mockToken})
	if err != nil {
		t.Fatal(err)
	}
	err = c.SetWebhook(t.Context(), "https://bot.example.org/hook", hookSecret)
	if err == nil || strings.Contains(err.Error(), mockToken) || strings.Contains(err.Error(), hookSecret) {
		t.Errorf("set: err = %v", err)
	}
	if err := c.DeleteWebhook(t.Context()); err == nil || strings.Contains(err.Error(), mockToken) {
		t.Errorf("delete: err = %v", err)
	}
	info, err := c.WebhookInfo(t.Context())
	if err != nil || strings.Contains(fmt.Sprintf("%+v", info), mockToken) {
		t.Errorf("info = %+v %v", info, err)
	}
}
