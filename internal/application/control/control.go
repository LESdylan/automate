package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"sync"
	"time"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/domain"
	"github.com/LESdylan/automate/internal/domain/events"
	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
)

type Deps struct {
	Governor   app.Governor
	Store      app.StateStore
	Notifier   app.Notifier
	ChatID     int64
	NoticeCost rg.ResourceCost
	Usage      UsageReader
	Events     app.EventStore
	Clock      app.Clock
}

type Control struct {
	deps    Deps
	changes sync.Mutex
	mu      sync.Mutex
	active  map[context.Context]context.CancelCauseFunc
	quotas  sync.Mutex
	levels  map[string]reported
}

type Status struct {
	rg.PauseState
	Mode rg.OperatingMode
}

func New(deps Deps) *Control {
	deps.NoticeCost = maps.Clone(deps.NoticeCost)
	return &Control{deps: deps, active: make(map[context.Context]context.CancelCauseFunc), levels: make(map[string]reported)}
}

func (c *Control) WorkContext(ctx context.Context) (context.Context, context.CancelFunc) {
	work, cancel := context.WithCancelCause(ctx)
	c.mu.Lock()
	c.active[work] = cancel
	c.mu.Unlock()
	return work, func() {
		c.mu.Lock()
		delete(c.active, work)
		c.mu.Unlock()
		cancel(nil)
	}
}

func (c *Control) stop() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, cancel := range c.active {
		cancel(rg.ErrPaused)
	}
}

func (c *Control) Status(ctx context.Context) (Status, error) {
	mode, err := c.deps.Governor.GetOperatingMode(ctx)
	return c.status(ctx, mode, err)
}

func (c *Control) status(ctx context.Context, mode rg.OperatingMode, err error) (Status, error) {
	if err != nil {
		return Status{PauseState: rg.PauseState{Paused: true}, Mode: rg.Paused}, fmt.Errorf("read mode: %w", err)
	}
	p, err := c.deps.Governor.PauseState(ctx)
	if err != nil {
		return Status{PauseState: rg.PauseState{Paused: true}, Mode: rg.Paused}, fmt.Errorf("read pause: %w", err)
	}
	if p.Paused || mode == rg.Paused {
		p.Paused = true
		mode = rg.Paused
	}
	return Status{p, mode}, nil
}

func (c *Control) Pause(ctx context.Context, reason, actor string) error {
	return c.change(ctx, true, reason, actor)
}

func (c *Control) Resume(ctx context.Context, actor string) error {
	return c.change(ctx, false, "", actor)
}

func (c *Control) change(ctx context.Context, paused bool, reason, actor string) error {
	c.changes.Lock()
	event, err := c.apply(ctx, paused, reason, actor)
	c.changes.Unlock()
	if err != nil || event.ID == "" {
		return err
	}
	message := string(event.Type)
	if paused {
		message += ": " + reason
	}
	return c.notify(ctx, event, message)
}

func (c *Control) apply(ctx context.Context, paused bool, reason, actor string) (events.Envelope, error) {
	if err := c.applyGovernor(ctx, paused, reason, actor); err != nil {
		return events.Envelope{}, err
	}
	previous := int64(-1)
	for {
		if err := ctx.Err(); err != nil {
			return events.Envelope{}, err
		}
		event, nextPrevious, retry, err := c.tryRecordTransition(ctx, paused, previous)
		if err != nil {
			return events.Envelope{}, err
		}
		if retry {
			previous = nextPrevious
			continue
		}
		return event, nil
	}
}

func (c *Control) applyGovernor(ctx context.Context, paused bool, reason, actor string) error {
	if !paused {
		if err := c.deps.Governor.Resume(ctx, actor); err != nil {
			return fmt.Errorf("resume: %w", err)
		}
		return nil
	}
	if err := c.deps.Governor.Pause(ctx, reason, actor); err != nil {
		if errors.Is(err, rg.ErrUnreliable) {
			c.stop()
		}
		return fmt.Errorf("pause: %w", err)
	}
	c.stop()
	return nil
}

func (c *Control) tryRecordTransition(ctx context.Context, paused bool, previous int64) (events.Envelope, int64, bool, error) {
	var none events.Envelope
	state, err := c.deps.Store.GetState(ctx)
	if errors.Is(err, app.ErrNotFound) {
		state = domain.SystemState{}
	} else if err != nil {
		return none, 0, false, fmt.Errorf("load system state: %w", err)
	}
	if state.Version == previous {
		return none, 0, false, fmt.Errorf("record transition: %w", app.ErrConflict)
	}
	status, err := c.Status(ctx)
	if err != nil {
		return none, 0, false, err
	}
	if status.Paused != paused {
		return none, 0, false, fmt.Errorf("control state changed: %w", rg.ErrPaused)
	}
	if state.ManualPause == status.Manual && state.Paused == paused {
		return none, 0, false, nil
	}
	state.Paused, state.ManualPause, state.Mode = paused, status.Manual, string(status.Mode)
	state.Reason, state.Actor, state.ChangedAt = &status.Reason, &status.Actor, &status.ChangedAt
	state.NoticeVersion = new(state.Version + 1)
	event, err := transition(state)
	if err != nil {
		return none, 0, false, err
	}
	err = c.deps.Store.AppendTransition(ctx, state, state.Version, event)
	if errors.Is(err, app.ErrConflict) {
		return none, state.Version, true, nil
	}
	if err != nil {
		return none, 0, false, fmt.Errorf("record %s: %w", event.Type, err)
	}
	return event, 0, false, nil
}

const (
	maxActor      = 128
	maxReason     = 512
	resumeCommand = "/resume"
)

func transition(state domain.SystemState) (events.Envelope, error) {
	kind := events.SystemResumed
	if state.Paused {
		kind = events.SystemPaused
	}
	at := state.ChangedAt.UTC()
	key := fmt.Sprintf("system/%020d", *state.NoticeVersion)
	payload := map[string]string{
		"actor": events.Clip(*state.Actor, maxActor), "reason": events.Clip(*state.Reason, maxReason),
		"changed_at": at.Format(time.RFC3339Nano), "mode": state.Mode,
	}
	if state.Paused {
		payload["resume_command"] = resumeCommand
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return events.Envelope{}, fmt.Errorf("encode transition: %w", err)
	}
	e, err := events.NewEnvelope(events.Envelope{
		ID: at.Format("20060102150405.000000000") + "#" + key, Type: kind, SchemaVersion: 1, OccurredAt: at,
		CorrelationID: key, IdempotencyKey: key, Payload: data,
	})
	if err != nil {
		return events.Envelope{}, fmt.Errorf("transition event: %w", err)
	}
	return e, nil
}

func (c *Control) notify(ctx context.Context, e events.Envelope, message string) error {
	id := "notice/" + e.IdempotencyKey
	g := c.deps.Governor
	r, err := g.ReserveEmergency(ctx, id, c.deps.NoticeCost)
	if err != nil {
		if errors.Is(err, rg.ErrQuotaExceeded) {
			return nil
		}
		return fmt.Errorf("reserve notice: %w", err)
	}
	if r.State != rg.Open || r.StartedAt != nil {
		return nil
	}
	if err := g.MarkStarted(ctx, id); err != nil {
		return fmt.Errorf("start notice: %w", err)
	}
	_ = c.deps.Notifier.Send(ctx, app.Message{ChatID: c.deps.ChatID, Text: message})
	if err := g.Commit(ctx, id, c.deps.NoticeCost); err != nil {
		return fmt.Errorf("commit notice: %w", err)
	}
	return nil
}
