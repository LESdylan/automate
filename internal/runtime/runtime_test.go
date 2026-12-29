package runtime

import (
	"context"
	"errors"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	app "github.com/univers42/jobRadar42/internal/application"
	"github.com/univers42/jobRadar42/internal/application/tick"
	"github.com/univers42/jobRadar42/internal/config"
	"github.com/univers42/jobRadar42/internal/domain/events"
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
			r, err := New(c, slog.New(slog.DiscardHandler))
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
		r, err := New(config.Default(), slog.New(slog.DiscardHandler))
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
	r, err := New(config.Default(), slog.New(slog.DiscardHandler))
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
