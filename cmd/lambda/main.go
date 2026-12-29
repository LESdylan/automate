package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"

	"github.com/aws/aws-lambda-go/lambda"
	"github.com/univers42/jobRadar42/internal/config"
	awsclient "github.com/univers42/jobRadar42/internal/infrastructure/aws/client"
	"github.com/univers42/jobRadar42/internal/infrastructure/aws/ssm"
	"github.com/univers42/jobRadar42/internal/runtime"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	lambda.Start(&handler{log: logger, margin: lambdaMargin, build: load})
}

func load(ctx context.Context) (invocation, error) {
	c, err := config.Parse(ctx, []byte(os.Getenv("JOBRADAR_CONFIG_JSON")))
	if err != nil {
		return invocation{}, fmt.Errorf("configuration: %w", err)
	}
	if c.Storage.Driver != "dynamodb" {
		return invocation{}, fmt.Errorf("lambda requires the dynamodb storage driver, got %q", c.Storage.Driver)
	}
	if err := c.Validate(); err != nil {
		return invocation{}, fmt.Errorf("configuration: %w", err)
	}
	region := c.AWS.Region
	if region == "" {
		region = c.Storage.Region
	}
	options := awsclient.Options{Region: region, Endpoint: c.AWS.Endpoint, Emulation: c.AWS.Emulation}
	secret := c.Telegram.Token
	if c.AWS.TelegramTokenParam != "" {
		client, err := awsclient.SSM(ctx, options)
		if err != nil {
			return invocation{}, err
		}
		token, err := ssm.Token(ctx, client, c.AWS.TelegramTokenParam)
		if err != nil {
			return invocation{}, err
		}
		c.Telegram.Token, secret = token, token
	}
	rt, err := runtime.New(ctx, c, slog.New(slog.DiscardHandler))
	if err != nil {
		return invocation{}, fmt.Errorf("runtime: %w", err)
	}
	return invocation{rt: rt, secret: secret, memoryMB: c.AWS.MemoryMB}, nil
}
