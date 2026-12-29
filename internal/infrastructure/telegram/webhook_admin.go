package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
)

type WebhookInfo struct {
	URL                string   `json:"url"`
	PendingUpdateCount int64    `json:"pending_update_count"`
	LastErrorDate      int64    `json:"last_error_date,omitempty"`
	LastErrorMessage   string   `json:"last_error_message,omitempty"`
	AllowedUpdates     []string `json:"allowed_updates,omitempty"`
}

func (c *Client) SetWebhook(ctx context.Context, target, secret string) error {
	u, err := url.Parse(target)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return invalid("setWebhook", "url must be an absolute https url without credentials or fragment")
	}
	if secret == "" {
		return invalid("setWebhook", "secret is empty")
	}
	_, err = c.call(ctx, "setWebhook", map[string]any{"url": target, "secret_token": secret, "allowed_updates": allowedUpdates(), "max_connections": 1})
	var e *Error
	if errors.As(err, &e) {
		e.Description = strings.ReplaceAll(e.Description, secret, "[redacted]")
	}
	return err
}

func (c *Client) DeleteWebhook(ctx context.Context) error {
	_, err := c.call(ctx, "deleteWebhook", map[string]any{})
	return err
}

func (c *Client) WebhookInfo(ctx context.Context) (WebhookInfo, error) {
	result, err := c.call(ctx, "getWebhookInfo", map[string]any{})
	if err != nil {
		return WebhookInfo{}, err
	}
	var info WebhookInfo
	if err := json.Unmarshal(result, &info); err != nil {
		return WebhookInfo{}, &Error{Method: "getWebhookInfo", Description: "malformed webhook info", Err: err}
	}
	info.URL, info.LastErrorMessage = c.redact(info.URL), c.redact(info.LastErrorMessage)
	return info, nil
}
