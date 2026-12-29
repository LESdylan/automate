package runtime

import (
	"context"
	"crypto/rand"
	"errors"
	"maps"
	"time"

	app "github.com/univers42/jobRadar42/internal/application"
	"github.com/univers42/jobRadar42/internal/application/automation"
	"github.com/univers42/jobRadar42/internal/config"
	"github.com/univers42/jobRadar42/internal/domain/matching"
	"github.com/univers42/jobRadar42/internal/domain/normalize"
	rg "github.com/univers42/jobRadar42/pkg/resourcegovernor"
)

func (r *Runtime) Automation(c config.Config) (*automation.Service, error) {
	c.Derive()
	return automation.New(automation.Deps{
		State:        r.store,
		Sources:      r.sources,
		Jobs:         r.jobs,
		Matches:      r.matches,
		Applications: r.applications,
		Events:       r.events,
		Governor:     r.Governor,
		Clock:        clock{},
		Runner:       r,
	}, automation.Config{
		UserID:     primaryUser(c),
		UserIDs:    matchedUsers(c),
		Lexicon:    normalize.DefaultLexicon(),
		Matching:   matching.DefaultConfig(),
		Limits:     c.Policy().Limits,
		MaxPending: c.SourceDiscovery.MaxPending,
	})
}

func (r *Runtime) WorstCase() rg.ResourceCost {
	return maps.Clone(r.cost)
}

func (r *Runtime) runMode(ctx context.Context) (rg.OperatingMode, error) {
	pause, err := r.Governor.PauseState(ctx)
	if err != nil {
		return rg.Paused, err
	}
	mode, err := r.Governor.GetOperatingMode(ctx)
	if err != nil {
		return rg.Paused, err
	}
	state, err := r.store.GetState(ctx)
	if err != nil && !errors.Is(err, app.ErrNotFound) {
		return rg.Paused, err
	}
	if pause.Paused || state.Paused || state.ManualPause || state.Mode == string(rg.Paused) {
		return rg.Paused, nil
	}
	return mode, nil
}

func (r *Runtime) RequestRun(ctx context.Context, _ string) (string, error) {
	mode, err := r.runMode(ctx)
	if err != nil {
		return "", err
	}
	if mode == rg.Paused {
		return "", rg.ErrPaused
	}
	lease, err := r.store.GetLease(ctx, "tick")
	if err == nil {
		if lease.Owner != nil && time.Now().UTC().Before(lease.ValidUntil) {
			return "", app.ErrConflict
		}
	} else if !errors.Is(err, app.ErrNotFound) {
		return "", err
	}
	decision, err := r.Governor.Evaluate(ctx, r.cost)
	if err != nil {
		return "", err
	}
	if !decision.Allowed {
		if decision.Mode == rg.Paused {
			return "", rg.ErrPaused
		}
		return "", rg.ErrQuotaExceeded
	}
	runID := "run-" + rand.Text()
	r.runs.Add(1)
	go func() {
		defer r.runs.Done()
		_, _ = r.Run(r.lifecycle)
	}()
	return runID, nil
}
