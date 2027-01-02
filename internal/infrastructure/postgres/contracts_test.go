package postgres

import (
	"testing"

	app "github.com/LESdylan/automate/internal/application"
	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
	"github.com/LESdylan/automate/pkg/resourcegovernor/storetest"
	"github.com/LESdylan/automate/tests/contracts"
)

func TestContracts(t *testing.T) {
	for _, tc := range []struct {
		name string
		run  func(*testing.T)
	}{
		{"source", func(t *testing.T) {
			contracts.RunSourceStore(t, func(t *testing.T) app.SourceStore { return fresh(t).Sources() })
		}},
		{"job", func(t *testing.T) {
			contracts.RunJobStore(t, func(t *testing.T) app.JobStore { return fresh(t).Jobs() })
		}},
		{"match", func(t *testing.T) {
			contracts.RunMatchStore(t, func(t *testing.T) app.MatchStore { return fresh(t).Matches() })
		}},
		{"application", func(t *testing.T) {
			contracts.RunApplicationStore(t, func(t *testing.T) app.ApplicationStore { return fresh(t).Applications() })
		}},
		{"outbox", func(t *testing.T) {
			contracts.RunOutboxStore(t, func(t *testing.T) app.OutboxStore { return fresh(t).Outbox() })
		}},
		{"event", func(t *testing.T) {
			contracts.RunEventStore(t, func(t *testing.T) app.EventStore { return fresh(t).Events() })
		}},
		{"state", func(t *testing.T) {
			contracts.RunStateStore(t, func(t *testing.T) app.StateStore { return fresh(t).State() })
		}},
		{"task", func(t *testing.T) {
			contracts.RunTaskStore(t, func(t *testing.T) app.TaskStore { return fresh(t).Tasks() })
		}},
		{"governor", func(t *testing.T) {
			storetest.Run(t, func(t *testing.T) rg.Store { return fresh(t).Governor() })
		}},
	} {
		t.Run(tc.name, tc.run)
	}
}
