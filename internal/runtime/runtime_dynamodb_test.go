package runtime

import (
	"context"
	"crypto/rand"
	"log/slog"
	"net/http/httptest"
	"os"
	"strconv"
	"testing"
	"time"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/config"
	"github.com/LESdylan/automate/internal/domain/jobs"
	"github.com/LESdylan/automate/internal/domain/sources"
	awsclient "github.com/LESdylan/automate/internal/infrastructure/aws/client"
	"github.com/LESdylan/automate/internal/infrastructure/dynamodb"
	"github.com/LESdylan/automate/internal/infrastructure/mock"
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

func TestDynamoDBLargeBoardStaysInsideTheReservation(t *testing.T) {
	for _, size := range []int{80, 300} {
		t.Run(strconv.Itoa(size), func(t *testing.T) {
			assertLargeBoard(t, size)
		})
	}
}

func assertLargeBoard(t *testing.T, size int) {
	t.Helper()
	srv := httptest.NewServer(mock.New())
	t.Cleanup(srv.Close)
	stored := dynamoConfig(t)
	c := telegramConfig(t, srv.URL)
	c.Storage, c.AWS, c.Governor = stored.Storage, stored.AWS, stored.Governor
	for id := 1; id <= size; id++ {
		publishTitledJob(t, srv.URL, strconv.Itoa(id), "Junior Engineer "+strconv.Itoa(id))
	}
	r := newWiredRuntime(t, c)
	var peak dynamodb.Capacity
	runs := baselineLargeBoard(t, r, srv.URL, &peak)
	t.Logf("%d postings: %d runs, peak read %.0f of %d, peak write %.0f of %d", size, runs, peak.Read, r.cost["dynamodb_read_units"], peak.Write, r.cost["dynamodb_write_units"])
	if got := activeMembers(t, r); got != size {
		t.Fatalf("stored memberships = %d, want %d", got, size)
	}
	assertOneMatchPerJob(t, r, size)
	assertAdditionsNotifyOnce(t, r, srv.URL, size, 1, &peak)
	assertAdditionsNotifyOnce(t, r, srv.URL, size+1, 40, &peak)
	t.Logf("%d postings with additions: peak read %.0f, peak write %.0f", size, peak.Read, peak.Write)
}

func baselineLargeBoard(t *testing.T, r *Runtime, base string, peak *dynamodb.Capacity) int {
	t.Helper()
	runs := 0
	for done := false; !done; runs++ {
		if runs == 60 {
			t.Fatalf("baseline still incomplete after %d runs", runs)
		}
		runInsideReservation(t, r, peak)
		source := boardSource(t, r)
		if source.FailureCount != 0 || source.State != sources.Active || source.CooldownUntil != nil {
			t.Fatalf("run %d counted as a failure: %+v", runs+1, source)
		}
		if messages, queued := len(mockSentMessages(t, base)), queuedNotices(t, r); messages != 0 || queued != 0 {
			t.Fatalf("run %d of the baseline sent %d messages and queued %d", runs+1, messages, queued)
		}
		done = source.BaselineComplete && !source.SyncPending
	}
	return runs
}

func assertAdditionsNotifyOnce(t *testing.T, r *Runtime, base string, stored, added int, peak *dynamodb.Capacity) {
	t.Helper()
	before, total := len(mockSentMessages(t, base)), stored+added
	for id := stored + 1; id <= total; id++ {
		publishTitledJob(t, base, strconv.Itoa(id), "Junior Engineer "+strconv.Itoa(id))
	}
	redueSource(t, r, "greenhouse:orbit")
	runInsideReservation(t, r, peak)
	if added > 1 && activeMembers(t, r) == total {
		t.Fatalf("%d new postings were not split across runs", added)
	}
	for extra := 0; extra < 15 && len(mockSentMessages(t, base)) < before+added; extra++ {
		runInsideReservation(t, r, peak)
	}
	for range 2 {
		redueSource(t, r, "greenhouse:orbit")
		runInsideReservation(t, r, peak)
	}
	assertOneMessagePerPosting(t, mockSentMessages(t, base), before+added)
	assertOneMatchPerJob(t, r, total)
}

func assertOneMessagePerPosting(t *testing.T, messages []map[string]any, want int) {
	t.Helper()
	texts := make(map[any]bool)
	for _, message := range messages {
		texts[message["text"]] = true
	}
	if len(messages) != want || len(texts) != want {
		t.Fatalf("messages = %d, distinct = %d, want %d", len(messages), len(texts), want)
	}
}

func assertOneMatchPerJob(t *testing.T, r *Runtime, want int) {
	t.Helper()
	matched, count, cursor := make(map[string]bool), 0, ""
	for {
		page, err := r.matches.ListMatches(t.Context(), "u1", 100, cursor)
		if err != nil {
			t.Fatal(err)
		}
		for _, match := range page.Items {
			matched[match.JobID] = true
			count++
		}
		if page.Cursor == "" {
			break
		}
		cursor = page.Cursor
	}
	for id := 1; id <= want; id++ {
		if job := jobs.NewID("greenhouse:orbit", strconv.Itoa(id)); !matched[job] {
			t.Fatalf("posting %d has no match", id)
		}
	}
	if count != want {
		t.Fatalf("matches = %d, want %d", count, want)
	}
}

func runInsideReservation(t *testing.T, r *Runtime, peak *dynamodb.Capacity) {
	t.Helper()
	report, measured, err := r.RunMeasured(t.Context(), time.Now())
	if err != nil || report.Outcome != "completed" {
		t.Fatalf("report = %+v, measured %v, err = %v", report, measured, err)
	}
	pause, err := r.Governor.PauseState(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, resource := range []string{"dynamodb_read_units", "dynamodb_write_units"} {
		if measured[resource] > r.cost[resource] {
			t.Errorf("%s = %d, reserved %d", resource, measured[resource], r.cost[resource])
		}
	}
	if pause.Paused || t.Failed() {
		t.Fatalf("pause = %+v", pause)
	}
	peak.Read = max(peak.Read, float64(measured["dynamodb_read_units"]))
	peak.Write = max(peak.Write, float64(measured["dynamodb_write_units"]))
}

func boardSource(t *testing.T, r *Runtime) sources.Source {
	t.Helper()
	source, err := r.sources.GetSource(t.Context(), "greenhouse:orbit")
	if err != nil {
		t.Fatal(err)
	}
	return source
}

func queuedNotices(t *testing.T, r *Runtime) int {
	t.Helper()
	page, err := r.store.(app.OutboxStore).ListDue(t.Context(), time.Now().Add(24*time.Hour), 100, "")
	if err != nil {
		t.Fatal(err)
	}
	return len(page.Items)
}

func activeMembers(t *testing.T, r *Runtime) int {
	t.Helper()
	count, cursor := 0, ""
	for {
		page, err := r.jobs.ListMemberships(t.Context(), "greenhouse:orbit", 100, cursor)
		if err != nil {
			t.Fatal(err)
		}
		for _, member := range page.Items {
			if member.State == "active" && !member.PendingMatch {
				count++
			}
		}
		if page.Cursor == "" {
			return count
		}
		cursor = page.Cursor
	}
}

func TestDynamoDBSteadyRunReadsAccountingRowsOnce(t *testing.T) {
	c := dynamoConfig(t)
	ctx := t.Context()
	r, err := New(ctx, c, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	if _, err := r.Run(ctx); err != nil {
		t.Fatal(err)
	}
	report, measured, err := r.RunMeasured(ctx, time.Now())
	if err != nil || report.Outcome != "completed" {
		t.Fatalf("report = %+v, err = %v", report, err)
	}
	if got := measured["dynamodb_read_units"]; got > 40 {
		t.Fatalf("an idle run read %d units, want at most 40", got)
	}
}

type operatorStep func(context.Context, *Runtime) error

func dynamoRuntime(t *testing.T, c config.Config) *Runtime {
	t.Helper()
	r, err := New(t.Context(), c, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	return r
}

func assertPause(t *testing.T, ctx context.Context, r *Runtime, label string, want bool) {
	t.Helper()
	got, err := r.Governor.PauseState(ctx)
	if err != nil || got.Paused != want {
		t.Fatalf("%s pause = %+v, err = %v, want paused %t", label, got, err, want)
	}
}

func runOperatorCase(t *testing.T, before, elsewhere, command operatorStep, wantPaused bool) {
	t.Helper()
	c := dynamoConfig(t)
	ctx := t.Context()
	r, other := dynamoRuntime(t, c), dynamoRuntime(t, c)
	run := dynamodb.WithReadCache(ctx)
	read := func(ctx context.Context, r *Runtime) error {
		_, err := r.Governor.PauseState(ctx)
		return err
	}
	for i, err := range []func() error{
		func() error { return before(ctx, r) },
		func() error { return read(run, r) },
		func() error { return elsewhere(ctx, other) },
		func() error { return command(run, r) },
	} {
		if err := err(); err != nil {
			t.Fatalf("step %d: %v", i, err)
		}
	}
	assertPause(t, ctx, other, "stored", wantPaused)
	assertPause(t, run, r, "run's", wantPaused)
}

func TestDynamoDBOperatorCommandsActOnStoredStateInsideARun(t *testing.T) {
	pause := func(reason, actor string) operatorStep {
		return func(ctx context.Context, r *Runtime) error { return r.Control.Pause(ctx, reason, actor) }
	}
	resume := func(actor string) operatorStep {
		return func(ctx context.Context, r *Runtime) error { return r.Control.Resume(ctx, actor) }
	}
	nothing := func(context.Context, *Runtime) error { return nil }
	for _, tc := range []struct {
		name                       string
		before, elsewhere, command operatorStep
		wantPaused                 bool
	}{
		{"pause after another process resumed", pause("maintenance", "admin"), resume("admin"), pause("again", "owner"), true},
		{"resume after another process paused", nothing, pause("maintenance", "admin"), resume("owner"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runOperatorCase(t, tc.before, tc.elsewhere, tc.command, tc.wantPaused)
		})
	}
}
