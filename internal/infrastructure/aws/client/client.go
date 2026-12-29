package client

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/feature/ec2/imds"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/freetier"
	"github.com/aws/aws-sdk-go-v2/service/scheduler"
	"github.com/aws/aws-sdk-go-v2/service/ssm"
)

const maxAttempts = 3

type Options struct {
	Region    string
	Endpoint  string
	Emulation bool
}

func Load(ctx context.Context, o Options) (aws.Config, error) {
	if strings.TrimSpace(o.Region) == "" {
		return aws.Config{}, errors.New("aws region required")
	}
	if o.Emulation && strings.TrimSpace(o.Endpoint) == "" {
		return aws.Config{}, errors.New("aws emulation requires an explicit endpoint")
	}
	opts := []func(*config.LoadOptions) error{
		config.WithRegion(o.Region),
		config.WithRetryMaxAttempts(maxAttempts),
	}
	if o.Endpoint != "" {
		opts = append(opts, config.WithBaseEndpoint(o.Endpoint))
	}
	if o.Emulation {
		opts = append(opts,
			config.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("emulation", "emulation", "")),
			config.WithEC2IMDSClientEnableState(imds.ClientDisabled),
		)
	}
	cfg, err := config.LoadDefaultConfig(ctx, opts...)
	if err != nil {
		return aws.Config{}, fmt.Errorf("load aws config: %w", err)
	}
	return cfg, nil
}

func DynamoDB(ctx context.Context, o Options) (*dynamodb.Client, error) {
	cfg, err := Load(ctx, o)
	if err != nil {
		return nil, err
	}
	return dynamodb.NewFromConfig(cfg), nil
}

func SSM(ctx context.Context, o Options) (*ssm.Client, error) {
	cfg, err := Load(ctx, o)
	if err != nil {
		return nil, err
	}
	return ssm.NewFromConfig(cfg), nil
}

func FreeTier(ctx context.Context, o Options) (*freetier.Client, error) {
	cfg, err := Load(ctx, o)
	if err != nil {
		return nil, err
	}
	return freetier.NewFromConfig(cfg), nil
}

func Scheduler(ctx context.Context, o Options) (*scheduler.Client, error) {
	cfg, err := Load(ctx, o)
	if err != nil {
		return nil, err
	}
	return scheduler.NewFromConfig(cfg), nil
}
