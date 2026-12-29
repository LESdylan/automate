package runtime

import (
	"context"
	"errors"
	"log/slog"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	app "github.com/univers42/jobRadar42/internal/application"
	"github.com/univers42/jobRadar42/internal/application/tick"
	"github.com/univers42/jobRadar42/internal/config"
	"github.com/univers42/jobRadar42/internal/domain/events"
	"github.com/univers42/jobRadar42/internal/infrastructure/mock"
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
			if driver == "memory" {
				return
			}
			used, heartbeat := usage.Used["scheduler_invocations"], *cursor.After
			if err := r.Close(); err != nil {
				t.Fatal(err)
			}
			rebuilt := build()
			cursor, err = rebuilt.store.GetCursor(ctx, "heartbeat")
			if err != nil || cursor.After == nil || *cursor.After != heartbeat {
				t.Fatal(cursor, err)
			}
			usage, err = rebuilt.Governor.GetUsage(ctx)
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
		})
	}
}

func TestServePurge(t *testing.T) {
	for _, tc := range []struct {
		name  string
		every time.Duration
		fail  bool
		want  int32
	}{{"hourly", time.Hour, false, 1}, {"hourly failure", time.Hour, true, 1}, {"every tick", 0, false, 3}} {
		t.Run(tc.name, func(t *testing.T) {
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
		})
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
