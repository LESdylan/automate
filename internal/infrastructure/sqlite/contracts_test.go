package sqlite_test

import (
	"path/filepath"
	"testing"
	"time"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/infrastructure/sqlite"
	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
	"github.com/LESdylan/automate/pkg/resourcegovernor/storetest"
	"github.com/LESdylan/automate/tests/contracts"
)

type fixedClock struct{ at time.Time }

func (c fixedClock) Now() time.Time { return c.at }

func open(t *testing.T, path string) *sqlite.DB {
	t.Helper()
	db, err := sqlite.Open(t.Context(), path)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	db.SetClock(fixedClock{at: contracts.Now()})
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close: %v", err)
		}
	})
	return db
}

func openFresh(t *testing.T, mode string) *sqlite.DB {
	t.Helper()
	if mode == "memory" {
		return open(t, ":memory:")
	}
	return open(t, filepath.Join(t.TempDir(), "jobradar.db"))
}

func TestContracts(t *testing.T) {
	for _, mode := range []string{"memory", "file"} {
		t.Run(mode, func(t *testing.T) {
			t.Run("source", func(t *testing.T) {
				contracts.RunSourceStore(t, func(t *testing.T) app.SourceStore { return openFresh(t, mode).Sources() })
			})
			t.Run("job", func(t *testing.T) {
				contracts.RunJobStore(t, func(t *testing.T) app.JobStore { return openFresh(t, mode).Jobs() })
			})
			t.Run("match", func(t *testing.T) {
				contracts.RunMatchStore(t, func(t *testing.T) app.MatchStore { return openFresh(t, mode).Matches() })
			})
			t.Run("application", func(t *testing.T) {
				contracts.RunApplicationStore(t, func(t *testing.T) app.ApplicationStore {
					return openFresh(t, mode).Applications()
				})
			})
			t.Run("outbox", func(t *testing.T) {
				contracts.RunOutboxStore(t, func(t *testing.T) app.OutboxStore { return openFresh(t, mode).Outbox() })
			})
			t.Run("event", func(t *testing.T) {
				contracts.RunEventStore(t, func(t *testing.T) app.EventStore { return openFresh(t, mode).Events() })
			})
			t.Run("state", func(t *testing.T) {
				contracts.RunStateStore(t, func(t *testing.T) app.StateStore { return openFresh(t, mode).State() })
			})
			t.Run("task", func(t *testing.T) {
				contracts.RunTaskStore(t, func(t *testing.T) app.TaskStore { return openFresh(t, mode).Tasks() })
			})
			t.Run("governor", func(t *testing.T) {
				storetest.Run(t, func(t *testing.T) rg.Store { return openFresh(t, mode).Governor() })
			})
		})
	}
}
