package runtime

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	app "github.com/univers42/jobRadar42/internal/application"
	"github.com/univers42/jobRadar42/internal/application/control"
	"github.com/univers42/jobRadar42/internal/application/tick"
	"github.com/univers42/jobRadar42/internal/config"
	"github.com/univers42/jobRadar42/internal/infrastructure/memory"
	rg "github.com/univers42/jobRadar42/pkg/resourcegovernor"
	"github.com/univers42/jobRadar42/pkg/resourcegovernor/memstore"
)

type clock struct{}

func (clock) Now() time.Time { return time.Now().UTC() }

type Runtime struct {
	Control  *control.Control
	Governor *rg.Governor
	store    *memory.Store
	notifier *memory.Notifier
	lastTick atomic.Pointer[time.Time]
	interval time.Duration
	log      *slog.Logger
	execute  func(context.Context, string, time.Time) (tick.Report, error)
}

func New(c config.Config, logger *slog.Logger) (*Runtime, error) {
	if err := c.Validate(); err != nil {
		return nil, fmt.Errorf("runtime config: %w", err)
	}
	ledger := memstore.New()
	g, err := rg.New(ledger, time.Now, c.Policy())
	if err != nil {
		return nil, fmt.Errorf("create governor: %w", err)
	}
	store := memory.New(clock{})
	cost, free := rg.ResourceCost{}, rg.ResourceCost{}
	for _, l := range c.Governor.Limits {
		free[l.Resource] = 0
		cost[l.Resource] = 0
		switch l.Resource {
		case "ticks", "heartbeats", "scheduler_invocations":
			cost[l.Resource] = 1
		}
	}
	var chatID int64
	if len(c.Telegram.AllowedUserIDs) > 0 {
		chatID = c.Telegram.AllowedUserIDs[0]
	}
	notifier := &memory.Notifier{}
	ctl := control.New(control.Deps{Store: store, Governor: g, Notifier: notifier, ChatID: chatID, NoticeCost: free})
	r := &Runtime{Control: ctl, Governor: g, store: store, notifier: notifier, interval: c.Tick.Interval, log: logger}
	r.execute = tick.New(tick.Config{Deadline: c.Tick.Deadline, LeaseName: "tick", LeaseTTL: c.Tick.LeaseTTL, WorstCase: cost, ControlCost: free, Measure: func(time.Duration, tick.Counters) rg.ResourceCost { return cost }},
		tick.Deps{Governor: g, State: store, Reservations: ledger, Control: ctl}, controlStep{ctl}, heartbeat{store}).Execute
	return r, nil
}

type controlStep struct{ ctl *control.Control }

func (controlStep) Name() string { return "control" }

func (controlStep) Control() bool { return true }

func (s controlStep) Run(ctx context.Context, _ *tick.Run) error {
	if _, err := s.ctl.Status(ctx); err != nil {
		return fmt.Errorf("control status: %w", err)
	}
	return nil
}

type heartbeat struct{ store app.StateStore }

func (heartbeat) Name() string { return "heartbeat" }

func (heartbeat) Control() bool { return false }

func (s heartbeat) Run(ctx context.Context, run *tick.Run) error {
	state, err := s.store.GetState(ctx)
	if err != nil && !errors.Is(err, app.ErrNotFound) {
		return fmt.Errorf("heartbeat state: %w", err)
	}
	if state.Paused || state.ManualPause {
		return rg.ErrPaused
	}
	state.Mode = string(run.Mode)
	if err := s.store.PutState(ctx, state, state.Version); err != nil {
		return fmt.Errorf("write heartbeat state: %w", err)
	}
	cursor, err := s.store.GetCursor(ctx, "heartbeat")
	if err != nil && !errors.Is(err, app.ErrNotFound) {
		return fmt.Errorf("heartbeat cursor: %w", err)
	}
	if err := s.store.AdvanceCursor(ctx, "heartbeat", time.Now().UTC().Format("2006-01-02T15:04:05.000000000Z"), cursor.Version); err != nil {
		return fmt.Errorf("record heartbeat: %w", err)
	}
	return nil
}

func (r *Runtime) Run(ctx context.Context) (tick.Report, error) {
	id := rand.Text()
	report, err := r.execute(ctx, id, time.Now().UTC())
	r.lastTick.Store(new(time.Now()))
	level := slog.LevelInfo
	if err != nil {
		level = slog.LevelError
	}
	r.log.Log(ctx, level, "tick", "correlation_id", id, "outcome", report.Outcome, "mode", report.Mode)
	if err != nil {
		return report, fmt.Errorf("execute tick: %w", err)
	}
	return report, nil
}

func (r *Runtime) Serve(ctx context.Context) error {
	timer := time.NewTicker(r.interval)
	defer timer.Stop()
	for ctx.Err() == nil {
		_, _ = r.Run(ctx)
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C:
		}
	}
	return nil
}

func (r *Runtime) Ready(ctx context.Context) (*time.Duration, error) {
	if _, err := r.store.GetState(ctx); err != nil && !errors.Is(err, app.ErrNotFound) {
		return nil, fmt.Errorf("read system state: %w", err)
	}
	at := r.lastTick.Load()
	if at == nil {
		return nil, nil
	}
	return new(time.Since(*at)), nil
}
