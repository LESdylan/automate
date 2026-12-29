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
	"github.com/univers42/jobRadar42/internal/infrastructure/sqlite"
	rg "github.com/univers42/jobRadar42/pkg/resourcegovernor"
	"github.com/univers42/jobRadar42/pkg/resourcegovernor/memstore"
)

const purgeInterval = time.Hour

type clock struct{}

func (clock) Now() time.Time { return time.Now().UTC() }

type Runtime struct {
	Control    *control.Control
	Governor   *rg.Governor
	store      app.StateStore
	notifier   *memory.Notifier
	lastTick   atomic.Pointer[time.Time]
	interval   time.Duration
	purge      func(context.Context, time.Time) (int64, error)
	purgeEvery time.Duration
	close      func() error
	log        *slog.Logger
	execute    func(context.Context, string, time.Time) (tick.Report, error)
}

type storage struct {
	state  app.StateStore
	ledger rg.Store
	purge  func(context.Context, time.Time) (int64, error)
	close  func() error
}

func openStorage(ctx context.Context, c config.Config) (storage, error) {
	if c.Storage.Driver == "sqlite" {
		db, err := sqlite.Open(ctx, c.Storage.Path)
		if err != nil {
			return storage{}, fmt.Errorf("open storage: %w", err)
		}
		return storage{state: db.State(), ledger: db.Governor(), purge: db.Purge, close: db.Close}, nil
	}
	store := memory.New(clock{})
	return storage{state: store, ledger: memstore.New()}, nil
}

func New(ctx context.Context, c config.Config, logger *slog.Logger) (*Runtime, error) {
	if err := c.Validate(); err != nil {
		return nil, fmt.Errorf("runtime config: %w", err)
	}
	s, err := openStorage(ctx, c)
	if err != nil {
		return nil, err
	}
	g, err := rg.New(s.ledger, time.Now, c.Policy())
	if err != nil {
		if s.close != nil {
			_ = s.close()
		}
		return nil, fmt.Errorf("create governor: %w", err)
	}
	store := s.state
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
	r := &Runtime{Control: ctl, Governor: g, store: store, notifier: notifier, interval: c.Tick.Interval, purge: s.purge, purgeEvery: purgeInterval, close: s.close, log: logger}
	r.execute = tick.New(tick.Config{Deadline: c.Tick.Deadline, LeaseName: "tick", LeaseTTL: c.Tick.LeaseTTL, WorstCase: cost, ControlCost: free, Measure: func(time.Duration, tick.Counters) rg.ResourceCost { return cost }},
		tick.Deps{Governor: g, State: store, Reservations: s.ledger, Control: ctl}, controlStep{ctl}, heartbeat{store}).Execute
	return r, nil
}

func (r *Runtime) Close() error {
	if r.close == nil {
		return nil
	}
	return r.close()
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
	var purged time.Time
	for ctx.Err() == nil {
		if r.purge != nil && (purged.IsZero() || time.Since(purged) >= r.purgeEvery) {
			purged = time.Now()
			if removed, err := r.purge(ctx, purged); err != nil {
				r.log.ErrorContext(ctx, "purge", "error", err)
			} else {
				r.log.DebugContext(ctx, "purge", "removed", removed)
			}
		}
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
