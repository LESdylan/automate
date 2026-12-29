package runtime

import (
	"errors"
	"log/slog"
	"testing"
	"time"

	app "github.com/univers42/jobRadar42/internal/application"
	"github.com/univers42/jobRadar42/internal/config"
	rg "github.com/univers42/jobRadar42/pkg/resourcegovernor"
)

func newTestRuntime(t *testing.T) *Runtime {
	t.Helper()
	r, err := New(t.Context(), config.Default(), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	return r
}

func TestRequestRunExecutesTick(t *testing.T) {
	r := newTestRuntime(t)
	ctx := t.Context()
	runID, err := r.RequestRun(ctx, "smoke")
	if err != nil || runID == "" {
		t.Fatalf("request run: %q %v", runID, err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if age, err := r.Ready(ctx); err == nil && age != nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the accepted run never executed a tick")
}

func TestRequestRunRefusals(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(*testing.T, *Runtime)
		want  error
	}{
		{"paused", func(t *testing.T, r *Runtime) {
			if err := r.Control.Pause(t.Context(), "maintenance", "operator"); err != nil {
				t.Fatal(err)
			}
		}, rg.ErrPaused},
		{"lease held", func(t *testing.T, r *Runtime) {
			if _, err := r.store.AcquireLease(t.Context(), "tick", "other", time.Minute, time.Now().UTC()); err != nil {
				t.Fatal(err)
			}
		}, app.ErrConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newTestRuntime(t)
			tc.setup(t, r)
			if _, err := r.RequestRun(t.Context(), "smoke"); !errors.Is(err, tc.want) {
				t.Fatalf("%s: err %v, want %v", tc.name, err, tc.want)
			}
		})
	}
}

func TestAutomationServiceReadsHealth(t *testing.T) {
	r := newTestRuntime(t)
	c := config.Default()
	svc, err := r.Automation(c)
	if err != nil {
		t.Fatal(err)
	}
	health, err := svc.Health(t.Context())
	if err != nil || health.Status != "ok" || health.Mode == "" {
		t.Fatalf("health: %+v %v", health, err)
	}
}
