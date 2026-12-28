package resourcegovernor

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

func (g *Governor) MarkStarted(ctx context.Context, id string) error {
	return g.change(ctx, id, Open, nil, time.Time{})
}

func (g *Governor) Commit(ctx context.Context, id string, actual ResourceCost) error {
	if err := g.validate(actual); err != nil {
		return err
	}
	return g.change(ctx, id, Committed, actual, time.Time{})
}

func (g *Governor) Release(ctx context.Context, id string) error {
	return g.change(ctx, id, Released, nil, time.Time{})
}

func (g *Governor) SettleExpired(ctx context.Context, now time.Time) error {
	expired, err := g.store.ListExpired(ctx, now.UTC())
	if err != nil {
		return unreliable(err)
	}
	for _, r := range expired {
		if err := g.change(ctx, r.ID, Settled, nil, now.UTC()); err != nil {
			return fmt.Errorf("expire %s: %w", r.ID, err)
		}
	}
	return nil
}

func (g *Governor) change(ctx context.Context, id, action string, actual ResourceCost, now time.Time) error {
	if strings.TrimSpace(id) == "" {
		return fmt.Errorf("%w: missing id", ErrInvalid)
	}
	for {
		if action != Settled {
			now = g.clock().UTC()
		}
		s, err := g.load(ctx)
		if err != nil {
			return err
		}
		r, err := g.store.Get(ctx, id)
		if err != nil {
			return fmt.Errorf("reservation %s: %w", id, err)
		}
		if r.State != Open {
			if r.RetentionExpired(now) {
				return fmt.Errorf("%w: reservation %s", ErrNotFound, id)
			}
			if action == Settled || r.State == action && maps.Equal(r.Actual, actual) {
				return nil
			}
			return fmt.Errorf("%w: %s already %s", ErrConflict, id, r.State)
		}
		next := r
		next.State = action
		if !now.Before(r.ValidUntil) {
			next.State = Settled
			next.Actual = r.Reserved
		} else {
			switch action {
			case Open:
				if r.StartedAt != nil {
					return fmt.Errorf("%w: already started", ErrConflict)
				}
				next.StartedAt = &now
			case Committed:
				next.Actual = actual
			case Released:
				if r.StartedAt != nil {
					return fmt.Errorf("%w: cannot release started work", ErrConflict)
				}
			case Settled:
				return nil
			}
		}
		if next.State != Open {
			next.SettledAt = &now
		}
		keys := periods(now)
		for _, key := range r.Periods {
			if !slices.Contains(keys, key) {
				keys = append(keys, key)
			}
		}
		ledger, err := g.store.LoadCounters(ctx, keys, now)
		if err != nil {
			return unreliable(err)
		}
		current, err := g.load(ctx)
		if err != nil {
			return err
		}
		if current.Version != s.Version {
			continue
		}
		if err := g.apply(now, &s, ledger, next); err != nil {
			return err
		}
		if err := g.store.Transition(ctx, r, next, s); err != nil {
			if g.stale(ctx, s.Version, err) {
				continue
			}
			return fmt.Errorf("transition %s: %w", id, err)
		}
		if next.State != action {
			return fmt.Errorf("%w: %s expired", ErrConflict, id)
		}
		return nil
	}
}

func (g *Governor) apply(now time.Time, s *State, l Ledger, r Reservation) error {
	if r.State != Open {
		for _, key := range r.Periods {
			c, ok := l.Periods[key]
			if !ok {
				return fmt.Errorf("%w: missing counters for %s", ErrUnreliable, key)
			}
			adjusted, err := c.Adjust(r.Reserved, r.Actual)
			if err != nil {
				return err
			}
			l.Periods[key] = adjusted
		}
		if l.Recent == nil {
			l.Recent = ResourceCost{}
		}
		for name, n := range r.Actual {
			total, err := add(l.Recent[name], n)
			if err != nil {
				return err
			}
			l.Recent[name] = total
			if n > r.Reserved[name] && !s.Pause.Manual {
				s.Pause = PauseState{Paused: true, Manual: true, Actor: "governor", Reason: "reservation overrun for " + name, ChangedAt: now}
			}
		}
	}
	usage, err := g.measure(now, s, l)
	if err != nil {
		if r.State == Open {
			return unreliable(err)
		}
		s.updateMode(now, g.policy.RecoveryHold, Paused, err.Error())
	} else if r.State == Open && !r.Emergency && usage.Mode == Paused {
		return fmt.Errorf("%w: %s", ErrPaused, usage.Reason)
	}
	return nil
}
