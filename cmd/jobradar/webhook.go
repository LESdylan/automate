package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"

	"github.com/univers42/jobRadar42/internal/config"
	"github.com/univers42/jobRadar42/internal/infrastructure/telegram"
	"github.com/univers42/jobRadar42/internal/runtime"
)

func telegramWebhook(ctx context.Context, c config.Config, operation, target string, out io.Writer) error {
	if c.Telegram.Token == "" {
		return errors.New("telegram-webhook requires a bot token in " + c.Telegram.TokenEnv)
	}
	client, err := telegram.New(telegram.Config{BaseURL: c.Telegram.APIBaseURL, Token: c.Telegram.Token})
	if err != nil {
		return fmt.Errorf("telegram client: %w", err)
	}
	var result any = map[string]bool{"ok": true}
	switch operation {
	case "set":
		if err := c.CheckWebhookSecret(); err != nil {
			return err
		}
		err = client.SetWebhook(ctx, target, c.Telegram.Webhook.Secret)
	case "delete":
		err = client.DeleteWebhook(ctx)
	case "info":
		result, err = client.WebhookInfo(ctx)
	default:
		return errors.New("unknown telegram-webhook operation")
	}
	if err != nil {
		return err
	}
	if err := json.NewEncoder(out).Encode(result); err != nil {
		return fmt.Errorf("telegram-webhook output: %w", err)
	}
	return nil
}

func scheduler(ctx context.Context, r *runtime.Runtime, c config.Config, logger *slog.Logger) (func(context.Context) error, error) {
	hook := r.Webhook()
	if hook == nil {
		return r.Serve, nil
	}
	var lc net.ListenConfig
	l, err := lc.Listen(ctx, "tcp", c.Telegram.Webhook.Listen)
	if err != nil {
		return nil, fmt.Errorf("telegram webhook listener: %w", err)
	}
	return func(ctx context.Context) error {
		return serve(ctx, l, hook, r.Serve, logger, hook.Apply)
	}, nil
}
