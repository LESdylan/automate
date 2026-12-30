package config

import (
	"errors"
	"strings"
	"testing"
)

func TestWebhookDefaults(t *testing.T) {
	c := Default().Telegram
	if c.Mode != "polling" || c.Webhook.Listen != "127.0.0.1:8443" || c.Webhook.Path != "/telegram/webhook" || c.Webhook.SecretEnv != "JOBRADAR_TELEGRAM_WEBHOOK_SECRET" {
		t.Fatalf("defaults = %+v", c)
	}
}

type webhookTestCase struct {
	name, data, secret string
	ok, secretError    bool
}

func assertWebhookCase(t *testing.T, tc webhookTestCase) {
	t.Helper()
	t.Setenv("JOBRADAR_TELEGRAM_WEBHOOK_SECRET", tc.secret)
	c, err := Parse(t.Context(), []byte(tc.data))
	if (err == nil) != tc.ok || errors.Is(err, ErrWebhookSecret) != tc.secretError {
		t.Fatalf("err = %v", err)
	}
	if tc.ok && c.Telegram.Webhook.Secret != tc.secret {
		t.Error("secret not read from the environment")
	}
	if tc.secretError {
		if !strings.Contains(err.Error(), "JOBRADAR_TELEGRAM_WEBHOOK_SECRET") || tc.secret != "" && strings.Contains(err.Error(), tc.secret) {
			t.Errorf("message must name the variable and hide the value: %v", err)
		}
	}
}

func TestWebhookMode(t *testing.T) {
	t.Setenv("JOBRADAR_CONFIG", "")
	for _, tc := range []webhookTestCase{
		{"polling needs no secret", `{}`, "", true, false},
		{"polling ignores a malformed secret", `{}`, "not valid!", true, false},
		{"webhook", `{"telegram":{"mode":"webhook"}}`, "aZ09_-", true, false},
		{"longest secret", `{"telegram":{"mode":"webhook"}}`, strings.Repeat("a", 256), true, false},
		{"missing secret", `{"telegram":{"mode":"webhook"}}`, "", false, true},
		{"long secret", `{"telegram":{"mode":"webhook"}}`, strings.Repeat("a", 257), false, true},
		{"malformed secret", `{"telegram":{"mode":"webhook"}}`, "hidden value", false, true},
		{"trailing newline", `{"telegram":{"mode":"webhook"}}`, "hidden\n", false, true},
		{"unknown mode", `{"telegram":{"mode":"push"}}`, "good", false, false},
		{"empty mode", `{"telegram":{"mode":""}}`, "good", false, false},
		{"bad listen", `{"telegram":{"webhook":{"listen":"8443"}}}`, "good", false, false},
		{"bad port", `{"telegram":{"webhook":{"listen":"127.0.0.1:x"}}}`, "good", false, false},
		{"relative path", `{"telegram":{"webhook":{"path":"hook"}}}`, "good", false, false},
		{"path with a query", `{"telegram":{"webhook":{"path":"/hook?x=1"}}}`, "good", false, false},
		{"path with dot segments", `{"telegram":{"webhook":{"path":"/a/../b"}}}`, "good", false, false},
		{"bad variable name", `{"telegram":{"webhook":{"secret_env":"bad-name"}}}`, "good", false, false},
		{"secret in the file", `{"telegram":{"webhook":{"secret":"x"}}}`, "good", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertWebhookCase(t, tc)
		})
	}
}

func TestWebhookEnvOverride(t *testing.T) {
	t.Setenv("JOBRADAR_CONFIG", "")
	t.Setenv("JOBRADAR_TELEGRAM_MODE", "webhook")
	t.Setenv("JOBRADAR_TELEGRAM_WEBHOOK_LISTEN", "127.0.0.1:9443")
	t.Setenv("JOBRADAR_TELEGRAM_WEBHOOK_PATH", "/hook")
	t.Setenv("JOBRADAR_TELEGRAM_WEBHOOK_SECRET_ENV", "OTHER_SECRET")
	t.Setenv("OTHER_SECRET", "good")
	c, err := Parse(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if w := c.Telegram.Webhook; c.Telegram.Mode != "webhook" || w.Listen != "127.0.0.1:9443" || w.Path != "/hook" || w.Secret != "good" {
		t.Errorf("telegram = mode %q listen %q path %q", c.Telegram.Mode, w.Listen, w.Path)
	}
}
