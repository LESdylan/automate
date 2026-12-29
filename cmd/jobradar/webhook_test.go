package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/univers42/jobRadar42/internal/infrastructure/mock"
)

const (
	testToken     = "123456:mock-token"
	testHookValue = "hidden-hook-secret"
)

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func webhookEnv(t *testing.T, mode string) string {
	t.Helper()
	srv := httptest.NewServer(mock.New())
	t.Cleanup(srv.Close)
	for key, value := range map[string]string{
		"CONFIG":                           "",
		"HTTP_LISTEN":                      "127.0.0.1:0",
		"TICK_INTERVAL":                    "10ms",
		"LOG_LEVEL":                        "debug",
		"PROVIDERS_ALLOW_PRIVATE_NETWORKS": "true",
		"TELEGRAM_API_BASE_URL":            srv.URL,
		"TELEGRAM_TOKEN":                   testToken,
		"TELEGRAM_ALLOWED_USER_IDS":        "[1001]",
		"TELEGRAM_MODE":                    mode,
		"TELEGRAM_WEBHOOK_LISTEN":          "127.0.0.1:0",
		"TELEGRAM_WEBHOOK_SECRET":          testHookValue,
	} {
		t.Setenv("JOBRADAR_"+key, value)
	}
	return srv.URL
}

func mockJSON(t *testing.T, url string, v any) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if err := json.NewDecoder(resp.Body).Decode(v); err != nil {
		t.Fatal(err)
	}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func listenLocal(t *testing.T) net.Listener {
	t.Helper()
	var lc net.ListenConfig
	l, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return l
}

func startServe(t *testing.T) (*syncBuffer, func() int) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	logs := &syncBuffer{}
	done := make(chan int, 1)
	go func() { done <- run(ctx, []string{"serve"}, io.Discard, logs) }()
	stop := sync.OnceValue(func() int {
		cancel()
		select {
		case code := <-done:
			return code
		case <-time.After(10 * time.Second):
			return -1
		}
	})
	t.Cleanup(func() { stop() })
	return logs, stop
}

func TestServeWebhook(t *testing.T) {
	base := webhookEnv(t, "webhook")
	reserved := listenLocal(t)
	address := reserved.Addr().String()
	if err := reserved.Close(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JOBRADAR_TELEGRAM_WEBHOOK_LISTEN", address)
	logs, stop := startServe(t)
	eventually(t, "the webhook to accept an update", func() bool {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://"+address+"/telegram/webhook",
			strings.NewReader(`{"update_id":1,"message":{"message_id":1,"from":{"id":1001},"chat":{"id":1001},"text":"/status"}}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-Telegram-Bot-Api-Secret-Token", testHookValue)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return false
		}
		defer func() { _ = resp.Body.Close() }()
		return resp.StatusCode == http.StatusOK
	})
	var calls map[string]int
	eventually(t, "the reply", func() bool {
		calls = nil
		mockJSON(t, base+"/_mock/calls", &calls)
		return calls["sendMessage"] > 0
	})
	ticks := strings.Count(logs.String(), "correlation_id")
	eventually(t, "two more ticks", func() bool { return strings.Count(logs.String(), "correlation_id") >= ticks+2 })
	if code := stop(); code != 0 {
		t.Fatalf("exit code %d: %s", code, logs)
	}
	calls = nil
	mockJSON(t, base+"/_mock/calls", &calls)
	if want := map[string]int{"sendMessage": 1}; !reflect.DeepEqual(calls, want) {
		t.Errorf("calls = %v, want %v", calls, want)
	}
	if strings.Contains(logs.String(), testHookValue) || strings.Contains(logs.String(), testToken) {
		t.Error("a secret reached the logs")
	}
}

func TestWebhookListenerFollowsTheMode(t *testing.T) {
	for _, mode := range []string{"polling", "webhook"} {
		t.Run(mode, func(t *testing.T) {
			base := webhookEnv(t, mode)
			t.Setenv("JOBRADAR_TELEGRAM_WEBHOOK_LISTEN", listenLocal(t).Addr().String())
			if mode == "webhook" {
				if code := run(t.Context(), []string{"serve"}, io.Discard, io.Discard); code != 1 {
					t.Fatalf("exit code %d with the webhook address in use", code)
				}
				return
			}
			logs, stop := startServe(t)
			eventually(t, "a poll", func() bool {
				var calls map[string]int
				mockJSON(t, base+"/_mock/calls", &calls)
				return calls["getUpdates"] > 0
			})
			if code := stop(); code != 0 {
				t.Fatalf("exit code %d: %s", code, logs)
			}
		})
	}
}

func TestWebhookStartupFailures(t *testing.T) {
	for _, tc := range []struct {
		name, command, secret, token, want string
	}{
		{"tick", "tick", testHookValue, testToken, "needs a listener"},
		{"missing secret", "serve", "", testToken, "JOBRADAR_TELEGRAM_WEBHOOK_SECRET"},
		{"malformed secret", "serve", "bad value", testToken, "JOBRADAR_TELEGRAM_WEBHOOK_SECRET"},
		{"missing token", "serve", testHookValue, "", "JOBRADAR_TELEGRAM_TOKEN"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := webhookEnv(t, "webhook")
			t.Setenv("JOBRADAR_TELEGRAM_WEBHOOK_SECRET", tc.secret)
			t.Setenv("JOBRADAR_TELEGRAM_TOKEN", tc.token)
			var logs bytes.Buffer
			if code := run(t.Context(), []string{tc.command}, io.Discard, &logs); code != 1 || !strings.Contains(logs.String(), tc.want) {
				t.Errorf("exit code %d, logs %s", code, &logs)
			}
			if tc.secret != "" && strings.Contains(logs.String(), tc.secret) {
				t.Error("the secret reached the logs")
			}
			var calls map[string]int
			if mockJSON(t, base+"/_mock/calls", &calls); len(calls) != 0 {
				t.Errorf("calls = %v", calls)
			}
		})
	}
}

func TestAdminTelegramWebhook(t *testing.T) {
	const target = "https://bot.example.org/telegram/webhook"
	base := webhookEnv(t, "polling")
	for _, tc := range []struct {
		args string
		code int
		out  string
	}{
		{"set -url " + target, 0, `"ok":true`},
		{"info", 0, target},
		{"delete", 0, `"ok":true`},
		{"set -url http://bot.example.org/hook", 1, ""},
		{"set", 1, ""},
		{"set " + target, 2, ""},
		{"delete -url " + target, 2, ""},
		{"unknown", 2, ""},
		{"", 2, ""},
	} {
		var out, logs bytes.Buffer
		if code := run(t.Context(), strings.Fields("admin telegram-webhook "+tc.args), &out, &logs); code != tc.code || !strings.Contains(out.String(), tc.out) {
			t.Errorf("%q: exit code %d, out %s, logs %s", tc.args, code, &out, &logs)
		}
		if all := out.String() + logs.String(); strings.Contains(all, testHookValue) || strings.Contains(all, testToken) {
			t.Errorf("%q printed a secret", tc.args)
		}
	}
	var sent []map[string]any
	mockJSON(t, base+"/_mock/sent", &sent)
	want := []map[string]any{
		{"method": "setWebhook", "url": target, "secret_token": testHookValue, "allowed_updates": []any{"message", "callback_query"}, "max_connections": float64(1)},
		{"method": "deleteWebhook"},
	}
	if !reflect.DeepEqual(sent, want) {
		t.Errorf("sent = %v, want %v", sent, want)
	}
	for key, value := range map[string]string{"JOBRADAR_TELEGRAM_WEBHOOK_SECRET": "", "JOBRADAR_TELEGRAM_TOKEN": ""} {
		t.Run("without "+key, func(t *testing.T) {
			t.Setenv(key, value)
			var logs bytes.Buffer
			if code := run(t.Context(), []string{"admin", "telegram-webhook", "set", "-url", target}, io.Discard, &logs); code != 1 || !strings.Contains(logs.String(), key) {
				t.Errorf("exit code %d, logs %s", code, &logs)
			}
		})
	}
}
