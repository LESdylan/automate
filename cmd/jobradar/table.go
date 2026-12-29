package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/univers42/jobRadar42/internal/config"
	awsclient "github.com/univers42/jobRadar42/internal/infrastructure/aws/client"
	"github.com/univers42/jobRadar42/internal/infrastructure/dynamodb"
)

const createTableWait = time.Minute

func createTable(ctx context.Context, c config.Config, out io.Writer) error {
	if c.Storage.Driver != "dynamodb" {
		return errors.New("create-table requires the dynamodb storage driver")
	}
	if strings.TrimSpace(c.Storage.Endpoint) == "" {
		return errors.New("create-table requires a custom endpoint and never creates a table in a real account")
	}
	client, err := awsclient.DynamoDB(ctx, awsclient.Options{Region: c.Storage.Region, Endpoint: c.Storage.Endpoint, Emulation: c.AWS.Emulation})
	if err != nil {
		return fmt.Errorf("dynamodb client: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, createTableWait)
	defer cancel()
	for {
		err := dynamodb.CreateTable(ctx, client, c.Storage.Table, c.Storage.ReadUnits, c.Storage.WriteUnits)
		var inUse *types.ResourceInUseException
		if err == nil || errors.As(err, &inUse) {
			if err := json.NewEncoder(out).Encode(map[string]any{"table": c.Storage.Table, "read_units": c.Storage.ReadUnits, "write_units": c.Storage.WriteUnits}); err != nil {
				return fmt.Errorf("create table output: %w", err)
			}
			return nil
		}
		if ctx.Err() != nil {
			return fmt.Errorf("create table: %w", err)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("create table: %w", ctx.Err())
		case <-time.After(time.Second):
		}
	}
}
