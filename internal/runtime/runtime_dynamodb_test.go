package runtime

import (
	"context"
	"crypto/rand"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/LESdylan/automate/internal/config"
	awsclient "github.com/LESdylan/automate/internal/infrastructure/aws/client"
	"github.com/LESdylan/automate/internal/infrastructure/dynamodb"
	sdk "github.com/aws/aws-sdk-go-v2/service/dynamodb"
)

func dynamoConfig(t *testing.T) config.Config {
	t.Helper()
	endpoint := os.Getenv("DYNAMODB_ENDPOINT")
	if endpoint == "" {
		t.Skip("DYNAMODB_ENDPOINT is unset")
	}
	ctx := t.Context()
	client, err := awsclient.DynamoDB(ctx, awsclient.Options{Region: "us-east-1", Endpoint: endpoint, Emulation: true})
	if err != nil {
		t.Fatal(err)
	}
	table := "radar" + rand.Text()
	if err := dynamodb.CreateTable(ctx, client, table, 10, 15); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := client.DeleteTable(context.WithoutCancel(ctx), &sdk.DeleteTableInput{TableName: &table}); err != nil {
			t.Errorf("delete table: %v", err)
		}
	})
	c := config.Default()
	c.Storage.Driver, c.Storage.Table, c.Storage.Endpoint, c.Storage.Region = "dynamodb", table, endpoint, "us-east-1"
	c.AWS.Emulation, c.AWS.Endpoint, c.AWS.Region = true, endpoint, "us-east-1"
	c.Governor.Limits = append(c.Governor.Limits,
		config.Limit{Resource: "lambda_requests", Period: "month", Class: "billing", Limit: 1_000_000, CutoffBasisPoints: 9000},
		config.Limit{Resource: "lambda_gb_seconds", Period: "month", Class: "billing", Limit: 400_000, CutoffBasisPoints: 9000},
		config.Limit{Resource: "dynamodb_read_units", Period: "month", Class: "application", Limit: 26_784_000, CutoffBasisPoints: 9000},
		config.Limit{Resource: "dynamodb_write_units", Period: "month", Class: "application", Limit: 40_176_000, CutoffBasisPoints: 9000},
	)
	return c
}

func TestDynamoDBRuntime(t *testing.T) {
	c := dynamoConfig(t)
	ctx := t.Context()
	build := func() *Runtime {
		t.Helper()
		r, err := New(ctx, c, slog.New(slog.DiscardHandler))
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	r := build()
	assertInitialDynamoRun(t, ctx, r)
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	restarted := build()
	t.Cleanup(func() { _ = restarted.Close() })
	assertDynamoUsage(t, ctx, restarted, 1, "state lost on restart")
	if _, _, err := restarted.RunMeasured(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	assertDynamoUsage(t, ctx, restarted, 2, "usage")
}

func assertInitialDynamoRun(t *testing.T, ctx context.Context, r *Runtime) {
	t.Helper()
	report, measured, err := r.RunMeasured(ctx, time.Now())
	if err != nil || report.Outcome != "completed" {
		t.Fatalf("report = %+v, err = %v", report, err)
	}
	if measured["lambda_requests"] != 1 || measured["lambda_gb_seconds"] < 1 {
		t.Fatalf("lambda cost = %v", measured)
	}
	if measured["dynamodb_read_units"] <= 0 || measured["dynamodb_write_units"] <= 0 {
		t.Fatalf("consumed capacity not measured: %v", measured)
	}
	usage, err := r.Governor.GetUsage(ctx)
	if err != nil || usage.Used["scheduler_invocations"] != 1 || usage.Used["dynamodb_write_units"] <= 0 {
		t.Fatalf("usage = %+v, err = %v", usage, err)
	}
}

func assertDynamoUsage(t *testing.T, ctx context.Context, r *Runtime, want int64, label string) {
	t.Helper()
	usage, err := r.Governor.GetUsage(ctx)
	if err != nil || usage.Used["scheduler_invocations"] != want {
		t.Fatalf("%s: %+v, err = %v", label, usage, err)
	}
}

func TestDynamoDBPauseSurvivesRestart(t *testing.T) {
	c := dynamoConfig(t)
	ctx := t.Context()
	r, err := New(ctx, c, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Control.Pause(ctx, "maintenance", "admin"); err != nil {
		t.Fatal(err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	restarted, err := New(ctx, c, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = restarted.Close() })
	report, err := restarted.Run(ctx)
	if err != nil || report.Outcome != "skipped_paused" {
		t.Fatalf("report = %+v, err = %v", report, err)
	}
	if err := restarted.Control.Resume(ctx, "admin"); err != nil {
		t.Fatal(err)
	}
	if report, err := restarted.Run(ctx); err != nil || report.Outcome != "completed" {
		t.Fatalf("report = %+v, err = %v", report, err)
	}
}

func TestDynamoDBPausedRunsAreNotChargedToTheNextRun(t *testing.T) {
	c := dynamoConfig(t)
	ctx := t.Context()
	r, err := New(ctx, c, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	if err := r.Control.Pause(ctx, "maintenance", "admin"); err != nil {
		t.Fatal(err)
	}
	for range 20 {
		if report, err := r.Run(ctx); err != nil || report.Outcome != "skipped_paused" {
			t.Fatalf("report = %+v, err = %v", report, err)
		}
	}
	if err := r.Control.Resume(ctx, "admin"); err != nil {
		t.Fatal(err)
	}
	report, measured, err := r.RunMeasured(ctx, time.Now())
	if err != nil || report.Outcome != "completed" {
		t.Fatalf("report = %+v, err = %v", report, err)
	}
	pause, err := r.Governor.PauseState(ctx)
	if err != nil || pause.Paused {
		t.Fatalf("the run after a paused stretch tripped the governor: %+v, measured %v, err %v", pause, measured, err)
	}
}
