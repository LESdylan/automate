package sqlite_test

import (
	"errors"
	"testing"

	app "github.com/univers42/jobRadar42/internal/application"
	"github.com/univers42/jobRadar42/internal/domain"
	"github.com/univers42/jobRadar42/internal/domain/events"
	"github.com/univers42/jobRadar42/tests/contracts"
)

func TestAppendTransition(t *testing.T) {
	db := open(t, ":memory:")
	ctx := t.Context()
	now := contracts.Now()
	paused := domain.SystemState{
		Paused: true, ManualPause: true, Mode: "PAUSED",
		Reason: new("maintenance"), Actor: new("operator"), ChangedAt: new(now),
	}
	resumed := domain.SystemState{Mode: "NORMAL", Actor: new("operator")}
	notice := func(id string, kind events.Type) events.Envelope {
		return events.Envelope{
			ID: id, Type: kind, SchemaVersion: 1, OccurredAt: now,
			CorrelationID: id, IdempotencyKey: id, Payload: []byte("{}"),
		}
	}
	for _, step := range []struct {
		name     string
		state    domain.SystemState
		expected int64
		event    events.Envelope
		wantErr  error
		version  int64
		count    int64
	}{
		{"pause", paused, 0, notice("pause-1", events.SystemPaused), nil, 1, 1},
		{"stale", resumed, 0, notice("resume-1", events.SystemResumed), app.ErrConflict, 1, 1},
		{"wrong type", paused, 1, notice("resume-1", events.SystemResumed), app.ErrConflict, 1, 1},
		{"resume", resumed, 1, notice("resume-1", events.SystemResumed), nil, 2, 2},
		{"replay", resumed, 2, notice("resume-1", events.SystemResumed), app.ErrConflict, 2, 2},
	} {
		t.Run(step.name, func(t *testing.T) {
			err := db.State().AppendTransition(ctx, step.state, step.expected, step.event)
			if !errors.Is(err, step.wantErr) {
				t.Fatalf("got %v, want %v", err, step.wantErr)
			}
			state, err := db.State().GetState(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if state.Version != step.version || state.EventCount != step.count {
				t.Fatalf("%+v", state)
			}
		})
	}
}
