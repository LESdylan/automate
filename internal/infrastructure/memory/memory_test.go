package memory_test

import (
	"errors"
	"testing"
	"time"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/domain/events"
	"github.com/LESdylan/automate/internal/infrastructure/memory"
	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
	"github.com/LESdylan/automate/tests/contracts"
)

func TestContracts(t *testing.T) {
	newStore := func() *memory.Store { return memory.New(memory.FixedClock{Time: contracts.Now()}) }
	t.Run("source", func(t *testing.T) {
		contracts.RunSourceStore(t, func(*testing.T) app.SourceStore { return newStore() })
	})
	t.Run("job", func(t *testing.T) { contracts.RunJobStore(t, func(*testing.T) app.JobStore { return newStore() }) })
	t.Run("match", func(t *testing.T) { contracts.RunMatchStore(t, func(*testing.T) app.MatchStore { return newStore() }) })
	t.Run("application", func(t *testing.T) {
		contracts.RunApplicationStore(t, func(*testing.T) app.ApplicationStore { return newStore() })
	})
	t.Run("outbox", func(t *testing.T) {
		contracts.RunOutboxStore(t, func(*testing.T) app.OutboxStore { return newStore() })
	})
	t.Run("event", func(t *testing.T) { contracts.RunEventStore(t, func(*testing.T) app.EventStore { return newStore() }) })
	t.Run("state", func(t *testing.T) { contracts.RunStateStore(t, func(*testing.T) app.StateStore { return newStore() }) })
	t.Run("task", func(t *testing.T) { contracts.RunTaskStore(t, func(*testing.T) app.TaskStore { return newStore() }) })
}

func TestEventExpiry(t *testing.T) {
	ctx := t.Context()
	for _, elapsed := range []time.Duration{7*24*time.Hour - time.Nanosecond, 7 * 24 * time.Hour} {
		t.Run(elapsed.String(), func(t *testing.T) {
			clock := &memory.FixedClock{Time: contracts.Now()}
			store := memory.New(clock)
			e := events.Envelope{ID: "b", Type: events.JobMatched, SchemaVersion: 1, OccurredAt: clock.Time, CorrelationID: "b", IdempotencyKey: "b", Payload: []byte("{}")}
			if err := store.AppendEvent(ctx, e); err != nil {
				t.Fatal(err)
			}
			clock.Time = clock.Time.Add(elapsed)
			wantCount := int64(1)
			var wantErr error
			if elapsed == 7*24*time.Hour {
				wantErr = app.ErrCursorGap
				wantCount = 0
			}
			page, err := store.ListEvents(ctx, "a", 1, "")
			if !errors.Is(err, wantErr) || int64(len(page.Items)) != wantCount {
				t.Fatal(page, err)
			}
			state, err := store.GetState(ctx)
			if err != nil || state.EventCount != wantCount {
				t.Fatal(state, err)
			}
		})
	}
}

func TestStaticUsage(t *testing.T) {
	for _, failure := range []error{nil, errors.New("unavailable")} {
		var p app.UsageProvider = memory.StaticUsageProvider{Snapshot: rg.UsageSnapshot{Actual: rg.ResourceCost{"requests": 1}}, Err: failure}
		for range 2 {
			u, err := p.Usage(t.Context())
			if !errors.Is(err, failure) {
				t.Fatal(err)
			}
			if err == nil {
				if u.Actual["requests"] != 1 {
					t.Fatal(u)
				}
				delete(u.Actual, "requests")
			}
		}
	}
}
