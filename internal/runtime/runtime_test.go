package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/application/tick"
	"github.com/LESdylan/automate/internal/config"
	"github.com/LESdylan/automate/internal/domain/events"
	"github.com/LESdylan/automate/internal/infrastructure/dynamodb"
	"github.com/LESdylan/automate/internal/infrastructure/mock"
)

func TestAdminNotice(t *testing.T) {
	for _, tc := range []struct {
		name    string
		allowed []int64
		want    int64
	}{
		{name: "configured", allowed: []int64{42, 7}, want: 42},
		{name: "no allowlist"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := config.Default()
			c.Telegram.AllowedUserIDs = tc.allowed
			r, err := New(t.Context(), c, slog.New(slog.DiscardHandler))
			if err != nil {
				t.Fatal(err)
			}
			if err := r.Control.Pause(t.Context(), "maintenance", "admin"); err != nil {
				t.Fatal(err)
			}
			messages := r.notifier.Messages()
			if len(messages) != 1 || messages[0].ChatID != tc.want || messages[0].Text != string(events.SystemPaused)+": maintenance" {
				t.Fatal(messages)
			}
		})
	}
}

func TestSteps(t *testing.T) {
	for _, paused := range []bool{false, true} {
		assertStepOutcome(t, paused)
	}
}

func assertStepOutcome(t *testing.T, paused bool) {
	t.Helper()
	r, err := New(t.Context(), config.Default(), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if paused {
		if err := r.Control.Pause(ctx, "maintenance", "admin"); err != nil {
			t.Fatal(err)
		}
	}
	report, err := r.Run(ctx)
	if err != nil || len(report.Steps) == 0 || report.Steps[0].Name != "control" || (len(report.Steps) == 1) != paused {
		t.Fatal(report, err)
	}
	age, err := r.Ready(ctx)
	if err != nil || age == nil {
		t.Fatal(age, err)
	}
	cursor, err := r.store.GetCursor(ctx, "heartbeat")
	if paused && !errors.Is(err, app.ErrNotFound) || !paused && (err != nil || cursor.After == nil) {
		t.Fatal(cursor, err)
	}
	usage, err := r.Governor.GetUsage(ctx)
	if err != nil || (usage.Used["scheduler_invocations"] == 0) != paused {
		t.Fatal(usage, err)
	}
}

func TestServe(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	var active, count atomic.Int32
	r, err := New(t.Context(), config.Default(), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	r.interval = time.Millisecond
	execute := r.execute
	r.execute = func(ctx context.Context, id string, now time.Time) (tick.Report, error) {
		if active.Add(1) != 1 {
			t.Error("overlap")
		}
		defer active.Add(-1)
		select {
		case <-time.After(4 * time.Millisecond):
		case <-ctx.Done():
		}
		report, err := execute(ctx, id, now)
		if count.Add(1) == 3 {
			cancel()
		}
		return report, err
	}
	if err := r.Serve(ctx); err != nil || count.Load() != 3 || active.Load() != 0 {
		t.Fatal(err, count.Load())
	}
}

func TestStorageDrivers(t *testing.T) {
	for _, driver := range []string{"memory", "sqlite"} {
		t.Run(driver, func(t *testing.T) {
			assertStorageDriver(t, driver)
		})
	}
}

func assertStorageDriver(t *testing.T, driver string) {
	t.Helper()
	ctx := t.Context()
	c := config.Default()
	c.Storage.Driver = driver
	if driver == "sqlite" {
		c.Storage.Path = filepath.Join(t.TempDir(), "jobradar.db")
	}
	build := func() *Runtime {
		t.Helper()
		r, err := New(ctx, c, slog.New(slog.DiscardHandler))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = r.Close() })
		return r
	}
	r := build()
	if (r.purge != nil) != (driver == "sqlite") || (r.close != nil) != (driver == "sqlite") || r.purgeEvery != time.Hour {
		t.Fatal(driver, r.purgeEvery)
	}
	used, heartbeat := runAndCheckDriverState(t, ctx, r)
	if driver == "memory" {
		return
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	assertSQLiteRestart(t, ctx, build(), used, heartbeat)
}

func runAndCheckDriverState(t *testing.T, ctx context.Context, r *Runtime) (int64, string) {
	t.Helper()
	if report, err := r.Run(ctx); err != nil || report.Outcome != "completed" {
		t.Fatal(report, err)
	}
	usage, err := r.Governor.GetUsage(ctx)
	if err != nil || usage.Used["scheduler_invocations"] != 1 {
		t.Fatal(usage, err)
	}
	cursor, err := r.store.GetCursor(ctx, "heartbeat")
	if err != nil || cursor.After == nil {
		t.Fatal(cursor, err)
	}
	return usage.Used["scheduler_invocations"], *cursor.After
}

func assertSQLiteRestart(t *testing.T, ctx context.Context, rebuilt *Runtime, used int64, heartbeat string) {
	t.Helper()
	cursor, err := rebuilt.store.GetCursor(ctx, "heartbeat")
	if err != nil || cursor.After == nil || *cursor.After != heartbeat {
		t.Fatal(cursor, err)
	}
	usage, err := rebuilt.Governor.GetUsage(ctx)
	if err != nil || usage.Used["scheduler_invocations"] != used {
		t.Fatal(usage, err)
	}
	if report, err := rebuilt.Run(ctx); err != nil || report.Outcome != "completed" {
		t.Fatal(report, err)
	}
	usage, err = rebuilt.Governor.GetUsage(ctx)
	if err != nil || usage.Used["scheduler_invocations"] <= used {
		t.Fatal(usage, err)
	}
}

type servePurgeCase struct {
	name  string
	every time.Duration
	fail  bool
	want  int32
}

func TestServePurge(t *testing.T) {
	for _, tc := range []servePurgeCase{
		{"hourly", time.Hour, false, 1},
		{"hourly failure", time.Hour, true, 1},
		{"every tick", 0, false, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runServePurgeCase(t, tc)
		})
	}
}

func runServePurgeCase(t *testing.T, tc servePurgeCase) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r, err := New(ctx, config.Default(), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	var purges, ticks atomic.Int32
	r.interval, r.purgeEvery = time.Millisecond, tc.every
	r.purge = func(ctx context.Context, now time.Time) (int64, error) {
		if ctx.Err() != nil || now.IsZero() {
			t.Error("purge context or timestamp")
		}
		purges.Add(1)
		if tc.fail {
			return 0, errors.New("purge failed")
		}
		return 2, nil
	}
	execute := r.execute
	r.execute = func(ctx context.Context, id string, now time.Time) (tick.Report, error) {
		if ticks.Add(1) == 3 {
			cancel()
		}
		return execute(ctx, id, now)
	}
	if err := r.Serve(ctx); err != nil || purges.Load() != tc.want || ticks.Load() != 3 {
		t.Fatal(err, purges.Load(), ticks.Load())
	}
}

func TestTickFetchesMockIntoSQLite(t *testing.T) {
	srv := httptest.NewServer(mock.New())
	defer srv.Close()
	c := config.Default()
	c.Storage.Driver = "sqlite"
	c.Storage.Path = filepath.Join(t.TempDir(), "jobradar.db")
	c.Providers.Greenhouse = srv.URL
	c.Providers.Lever = srv.URL
	c.Providers.Ashby = srv.URL
	c.Providers.AllowPrivateNetworks = true
	c.Discovery.Seeds = []config.SourceSeed{{Provider: "greenhouse", Token: "orbit", CompanyName: "Orbit Workshop", Priority: "high"}}
	r, err := New(t.Context(), c, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	report, err := r.Run(t.Context())
	if err != nil || report.Outcome != "completed" {
		t.Fatal(report, err)
	}
	page, err := r.jobs.ListMemberships(t.Context(), "greenhouse:orbit", 10, "")
	if err != nil || len(page.Items) != 2 {
		t.Fatalf("mock board jobs not persisted: %+v %v", page.Items, err)
	}
	for _, member := range page.Items {
		if _, err := r.jobs.GetJob(t.Context(), member.JobID); err != nil {
			t.Fatalf("job %s not stored: %v", member.JobID, err)
		}
	}
}

func TestSeedingIdempotent(t *testing.T) {
	c := config.Default()
	c.Storage.Driver = "sqlite"
	c.Storage.Path = filepath.Join(t.TempDir(), "jobradar.db")
	c.Discovery.Seeds = []config.SourceSeed{{Provider: "lever", Token: "orbit", CompanyName: "Orbit Workshop", Priority: "high"}}
	build := func() *Runtime {
		t.Helper()
		r, err := New(t.Context(), c, slog.New(slog.DiscardHandler))
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	first := build()
	source, err := first.sources.GetSource(t.Context(), "lever:orbit")
	if err != nil || source.Version != 1 {
		t.Fatalf("seed: %+v %v", source, err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	second := build()
	t.Cleanup(func() { _ = second.Close() })
	again, err := second.sources.GetSource(t.Context(), "lever:orbit")
	if err != nil || again.Version != 1 || again.CompanyID != source.CompanyID {
		t.Fatalf("reseed changed source: %+v %v", again, err)
	}
}

func TestTelegramStepsNeedAToken(t *testing.T) {
	srv := httptest.NewServer(mock.New())
	defer srv.Close()
	for _, tc := range []struct {
		name  string
		token string
		want  []string
	}{
		{name: "no token", want: []string{"control", "discovery", "heartbeat"}},
		{name: "token", token: "123456:mock-token", want: []string{"control", "telegram", "discovery", "notify", "workshop", "heartbeat"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := config.Default()
			c.Telegram.APIBaseURL = srv.URL
			c.Telegram.Token = tc.token
			c.Telegram.AllowedUserIDs = []int64{1001}
			c.Providers.AllowPrivateNetworks = true
			r, err := New(t.Context(), c, slog.New(slog.DiscardHandler))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = r.Close() })
			report, err := r.Run(t.Context())
			if err != nil || report.Outcome != "completed" {
				t.Fatal(report, err)
			}
			var got []string
			for _, step := range report.Steps {
				got = append(got, step.Name)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("steps = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestCandidateSeedingIsIdempotent(t *testing.T) {
	c := config.Default()
	c.Storage.Driver = "sqlite"
	c.Storage.Path = filepath.Join(t.TempDir(), "jobradar.db")
	c.Candidate.UserID = "u1"
	c.Candidate.TelegramUserID = "1001"
	c.Candidate.ChatID = "1001"
	c.Candidate.Enabled = true
	c.Candidate.AcceptedSeniorityLevels = []string{"junior"}
	build := func() *Runtime {
		t.Helper()
		r, err := New(t.Context(), c, slog.New(slog.DiscardHandler))
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	first := build()
	user, err := first.store.(app.MatchStore).GetUser(t.Context(), "u1")
	if err != nil || user.Version != 1 || !user.Enabled {
		t.Fatalf("user = %+v %v", user, err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	second := build()
	t.Cleanup(func() { _ = second.Close() })
	again, err := second.store.(app.MatchStore).GetUser(t.Context(), "u1")
	if err != nil || again.Version != 1 {
		t.Fatalf("reseed changed user: %+v %v", again, err)
	}
	prefs, err := second.store.(app.MatchStore).GetPreferences(t.Context(), "u1")
	if err != nil || prefs.Version != 1 || !prefs.AlertsEnabled {
		t.Fatalf("preferences = %+v %v", prefs, err)
	}
}

func telegramConfig(t *testing.T, url string) config.Config {
	t.Helper()
	c := config.Default()
	c.Storage.Driver = "sqlite"
	c.Storage.Path = filepath.Join(t.TempDir(), "jobradar.db")
	c.Providers.Greenhouse = url
	c.Providers.Lever = url
	c.Providers.Ashby = url
	c.Providers.AllowPrivateNetworks = true
	c.Telegram.APIBaseURL = url
	c.Telegram.Token = "123456:mock-token"
	c.Telegram.AllowedUserIDs = []int64{1001}
	c.Telegram.ChatID = 1001
	c.Discovery.UserIDs = []string{"u1"}
	c.Discovery.Seeds = []config.SourceSeed{{Provider: "greenhouse", Token: "orbit", CompanyName: "Orbit Workshop", Priority: "high"}}
	c.Candidate.UserID = "u1"
	c.Candidate.TelegramUserID = "1001"
	c.Candidate.ChatID = "1001"
	c.Candidate.Enabled = true
	c.Candidate.AcceptedSeniorityLevels = []string{"junior"}
	return c
}

func mockSentMessages(t *testing.T, base string) []map[string]any {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, base+"/_mock/sent", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var sent []map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&sent); err != nil {
		t.Fatal(err)
	}
	var messages []map[string]any
	for _, entry := range sent {
		if entry["method"] == "sendMessage" {
			messages = append(messages, entry)
		}
	}
	return messages
}

func publishMockJob(t *testing.T, base, provider, board, id string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPut, base+"/_mock/jobs/"+provider+"/"+board+"/"+id, strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("publish job: status %d", resp.StatusCode)
	}
}

func redueSource(t *testing.T, r *Runtime, id string) {
	t.Helper()
	source, err := r.sources.GetSource(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	past := time.Now().UTC().Add(-time.Minute)
	source.NextScheduledAt = &past
	if err := r.sources.PutSource(t.Context(), source, source.Version); err != nil {
		t.Fatal(err)
	}
}

func TestBaselineIsSilentAndOneNotificationSurvivesRestart(t *testing.T) {
	srv := httptest.NewServer(mock.New())
	defer srv.Close()
	c := telegramConfig(t, srv.URL)
	r := newWiredRuntime(t, c)
	runCompletedTick(t, r)
	assertBaselineSilent(t, r, srv.URL)
	publishMockJob(t, srv.URL, "greenhouse", "orbit", "3")
	redueSource(t, r, "greenhouse:orbit")
	runCompletedTick(t, r)
	messages := mockSentMessages(t, srv.URL)
	if len(messages) != 1 || messages[0]["chat_id"] != float64(1001) {
		t.Fatalf("messages = %+v, want one for chat 1001", messages)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	restarted := newWiredRuntime(t, c)
	redueSource(t, restarted, "greenhouse:orbit")
	for range 3 {
		runCompletedTick(t, restarted)
	}
	if got := len(mockSentMessages(t, srv.URL)); got != 1 {
		t.Errorf("messages after restart = %d, want still one", got)
	}
}

func runCompletedTick(t *testing.T, r *Runtime) {
	t.Helper()
	if report, err := r.Run(t.Context()); err != nil || report.Outcome != "completed" {
		t.Fatal(report, err)
	}
}

func assertBaselineSilent(t *testing.T, r *Runtime, srvURL string) {
	t.Helper()
	source, err := r.sources.GetSource(t.Context(), "greenhouse:orbit")
	if err != nil || !source.BaselineComplete {
		t.Fatalf("baseline: %+v %v", source, err)
	}
	if got := len(mockSentMessages(t, srvURL)); got != 0 {
		t.Fatalf("the silent baseline sent %d messages", got)
	}
}

func TestTelegramCommandReachesTheBot(t *testing.T) {
	srv := httptest.NewServer(mock.New())
	defer srv.Close()
	c := telegramConfig(t, srv.URL)
	r, err := New(t.Context(), c, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	body := `{"update_id":1,"message":{"message_id":1,"from":{"id":1001},"chat":{"id":1001},"text":"/help"}}`
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/_mock/updates", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("enqueue update: status %d", resp.StatusCode)
	}
	if report, err := r.Run(t.Context()); err != nil || report.Outcome != "completed" {
		t.Fatal(report, err)
	}
	messages := mockSentMessages(t, srv.URL)
	if len(messages) != 1 || !strings.Contains(fmt.Sprint(messages[0]["text"]), "/addcompany") {
		t.Fatalf("messages = %+v", messages)
	}
	offset, err := r.store.GetTelegramOffset(t.Context())
	if err != nil || offset.NextUpdateID == nil || *offset.NextUpdateID != 2 {
		t.Fatalf("offset = %+v %v", offset, err)
	}
	if report, err := r.Run(t.Context()); err != nil || report.Outcome != "completed" {
		t.Fatal(report, err)
	}
	if got := len(mockSentMessages(t, srv.URL)); got != 1 {
		t.Errorf("the command was answered twice: %d messages", got)
	}
}

func TestRunAllowanceIsWhatTheTableProvidesDuringTheRun(t *testing.T) {
	c := config.Default()
	c.Tick.Interval, c.Tick.Deadline = time.Minute, 12*time.Second
	c.Storage.ReadUnits, c.Storage.WriteUnits = 10, 15
	got := runAllowance(c)
	if got.Read != 120 || got.Write != 180 {
		t.Fatalf("allowance = %+v, want 120 read and 180 write", got)
	}
	for _, tc := range []struct {
		name string
		used dynamodb.Capacity
		want bool
	}{
		{"idle run", dynamodb.Capacity{Read: 40, Write: 52}, false},
		{"just below both", dynamodb.Capacity{Read: 119.5, Write: 179.5}, false},
		{"reads reach the allowance", dynamodb.Capacity{Read: 120, Write: 60}, true},
		{"writes reach the allowance", dynamodb.Capacity{Read: 50, Write: 180}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if spent := reaches(tc.used, got); spent != tc.want {
				t.Fatalf("reaches(%+v) = %v, want %v", tc.used, spent, tc.want)
			}
		})
	}
}

func TestUnmeteredStorageBaselinesALargeBoardInOneRun(t *testing.T) {
	for _, driver := range []string{"memory", "sqlite"} {
		t.Run(driver, func(t *testing.T) {
			srv := httptest.NewServer(mock.New())
			t.Cleanup(srv.Close)
			c := telegramConfig(t, srv.URL)
			c.Storage.Driver = driver
			for id := 1; id <= 80; id++ {
				publishTitledJob(t, srv.URL, fmt.Sprint(id), fmt.Sprintf("Junior Engineer %d", id))
			}
			r := newWiredRuntime(t, c)
			runCompletedTick(t, r)
			assertBaselineSilent(t, r, srv.URL)
			if got := activeMembers(t, r); got != 80 {
				t.Fatalf("stored memberships = %d, want 80", got)
			}
		})
	}
}
