package applications

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

type State string

const (
	Discovered State = "discovered"
	Saved      State = "saved"
	Ignored    State = "ignored"
	Applied    State = "applied"
	Interview  State = "interview"
	Offer      State = "offer"
	Rejected   State = "rejected"
	Withdrawn  State = "withdrawn"
)

type Application struct {
	UserID, JobID string
	State         State
	ChangedAt     time.Time
	History       []RecordedTransition
	Version       int64
}

type RecordedTransition struct {
	From            *State
	To              State
	At              time.Time
	Actor, ActionID string
}

func (s State) valid() bool {
	switch s {
	case Discovered, Saved, Ignored, Applied, Interview, Offer, Rejected, Withdrawn:
		return true
	}
	return false
}

func allowed(from, to State) bool {
	switch from {
	case Discovered:
		return to == Saved || to == Ignored || to == Applied
	case Saved:
		return to == Ignored || to == Applied || to == Discovered
	case Ignored:
		return to == Saved || to == Discovered
	case Applied:
		return to == Interview || to == Offer || to == Rejected || to == Withdrawn
	case Interview:
		return to == Offer || to == Rejected || to == Withdrawn
	case Offer:
		return to == Rejected || to == Withdrawn
	}
	return false
}

func (a Application) Validate() error {
	if strings.TrimSpace(a.UserID) == "" || strings.TrimSpace(a.JobID) == "" {
		return errors.New("missing application identity")
	}
	if !a.State.valid() || a.ChangedAt.IsZero() {
		return errors.New("invalid application state or change time")
	}
	return validateHistory(a.History, a.State, a.ChangedAt)
}

func validateHistory(history []RecordedTransition, state State, changedAt time.Time) error {
	seen := make(map[string]bool, len(history))
	for i, h := range history {
		if err := validateHistoryEntry(i, h, history, seen); err != nil {
			return err
		}
		seen[h.ActionID] = true
	}
	if n := len(history); n > 0 {
		last := history[n-1]
		if last.To != state || !last.At.Equal(changedAt) {
			return errors.New("stale application state")
		}
	}
	return nil
}

func validateHistoryEntry(i int, h RecordedTransition, history []RecordedTransition, seen map[string]bool) error {
	if strings.TrimSpace(h.Actor) == "" || strings.TrimSpace(h.ActionID) == "" || seen[h.ActionID] || h.At.IsZero() {
		return fmt.Errorf("invalid or repeated action at index %d", i)
	}
	if h.From == nil {
		if i != 0 || h.To != Discovered {
			return errors.New("invalid initial discovery")
		}
	} else if !allowed(*h.From, h.To) {
		return fmt.Errorf("invalid recorded change %s to %s", *h.From, h.To)
	}
	if i > 0 {
		prev := history[i-1]
		if h.From == nil || *h.From != prev.To || h.At.Before(prev.At) {
			return errors.New("inconsistent application history")
		}
	}
	return nil
}

func Transition(app Application, to State, at time.Time) (Application, error) {
	actionID := fmt.Sprintf("%q/%q/%s/%s/%d", app.UserID, app.JobID, to, at.UTC().Format(time.RFC3339Nano), len(app.History))
	return TransitionBy(app, to, at, app.UserID, actionID)
}

func TransitionBy(app Application, to State, at time.Time, actor, actionID string) (Application, error) {
	if err := app.Validate(); err != nil {
		return app, fmt.Errorf("transition: %w", err)
	}
	if app.State == to {
		return app, nil
	}
	if !allowed(app.State, to) {
		return app, fmt.Errorf("forbidden transition %s to %s", app.State, to)
	}
	if at.Before(app.ChangedAt) || strings.TrimSpace(actor) == "" || strings.TrimSpace(actionID) == "" {
		return app, errors.New("stale or incomplete action")
	}
	for _, h := range app.History {
		if h.ActionID == actionID {
			return app, errors.New("replayed action")
		}
	}
	change := RecordedTransition{From: new(app.State), To: to, At: at.UTC(), Actor: actor, ActionID: actionID}
	app.History = append(slices.Clip(app.History), change)
	app.State, app.ChangedAt = to, change.At
	return app, nil
}

func NewApplication(userID, jobID string, at time.Time, actor, actionID string) (Application, error) {
	initial := RecordedTransition{To: Discovered, At: at.UTC(), Actor: actor, ActionID: actionID}
	app := Application{UserID: userID, JobID: jobID, State: Discovered, ChangedAt: initial.At, History: []RecordedTransition{initial}}
	if err := app.Validate(); err != nil {
		return Application{}, fmt.Errorf("new application: %w", err)
	}
	return app, nil
}
