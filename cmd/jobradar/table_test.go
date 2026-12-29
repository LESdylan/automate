package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"os"
	"testing"

	sdk "github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/univers42/jobRadar42/internal/config"
	awsclient "github.com/univers42/jobRadar42/internal/infrastructure/aws/client"
)

func TestCreateTableRequiresACustomEndpoint(t *testing.T) {
	for _, tc := range []struct {
		name     string
		driver   string
		endpoint string
	}{
		{"no endpoint", "dynamodb", ""},
		{"blank endpoint", "dynamodb", "  "},
		{"wrong driver", "sqlite", "http://127.0.0.1:1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := config.Default()
			c.Storage.Driver, c.Storage.Table, c.Storage.Region, c.Storage.Endpoint = tc.driver, "jobradar", "us-east-1", tc.endpoint
			var out bytes.Buffer
			if err := createTable(t.Context(), c, &out); err == nil || out.Len() != 0 {
				t.Fatalf("err = %v, out = %s", err, out.String())
			}
		})
	}
}

func TestCreateTableAgainstTheEmulator(t *testing.T) {
	endpoint := os.Getenv("DYNAMODB_ENDPOINT")
	if endpoint == "" {
		t.Skip("DYNAMODB_ENDPOINT is unset")
	}
	ctx := t.Context()
	table := "radar" + rand.Text()
	c := config.Default()
	c.Storage.Driver, c.Storage.Table, c.Storage.Region, c.Storage.Endpoint = "dynamodb", table, "us-east-1", endpoint
	c.AWS.Emulation, c.AWS.Endpoint, c.AWS.Region = true, endpoint, "us-east-1"
	var out bytes.Buffer
	if err := createTable(ctx, c, &out); err != nil {
		t.Fatal(err)
	}
	var created struct {
		Table      string `json:"table"`
		ReadUnits  int64  `json:"read_units"`
		WriteUnits int64  `json:"write_units"`
	}
	if err := json.Unmarshal(out.Bytes(), &created); err != nil || created.Table != table || created.ReadUnits != 10 || created.WriteUnits != 15 {
		t.Fatalf("output = %s, err = %v", out.String(), err)
	}
	client, err := awsclient.DynamoDB(ctx, awsclient.Options{Region: "us-east-1", Endpoint: endpoint, Emulation: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := client.DeleteTable(context.WithoutCancel(ctx), &sdk.DeleteTableInput{TableName: &table}); err != nil {
			t.Errorf("delete table: %v", err)
		}
	})
	out.Reset()
	if err := createTable(ctx, c, &out); err != nil {
		t.Fatalf("second create-table: %v", err)
	}
}
