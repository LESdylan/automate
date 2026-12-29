package resourcegovernor

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

func (g *Governor) MarkStarted(ctx context.Context, id string) error {
	return g.change(ctx, id, Open, nil, nil)
}

func (g *Governor) Commit(ctx context.Context, id string, actual ResourceCost) error {
	if err := g.validate(actual); err != nil {
		return err
	}
	return g.change(ctx, id, Committed, actual, nil)
}

func (g *Governor) Release(ctx context.Context, id string) error {
	return g.change(ctx, id, Released, nil, nil)
}

func (g *Governor) SettleExpired(ctx context.Context, now time.Time) error {
	s, err := g.load(ctx)
	if err != nil {
		return err
	}
	if err := g.checkClock(s, now, false); err != nil {
		return err
	}
	s.advance(now.UTC())
	return g.settleExpired(ctx, s.LastActedAt, s.Version)
}

type sweep struct {
	at           time.Time
	firstVersion int64
}

func (g *Governor) settleExpired(ctx context.Context, now time.Time, firstVersion int64) error {
	expired, err := g.store.ListExpired(ctx, now.UTC())
	if err != nil {
		return unreliable(err)
	}
	var failures []error
	for _, r := range expired {
		if err := g.change(ctx, r.ID, Settled, nil, &sweep{now.UTC(), firstVersion}); err != nil {
			failures = append(failures, fmt.Errorf("expire %s: %w", r.ID, err))
		}
	}
	return errors.Join(failures...)
}

func (g *Governor) change(ctx context.Context, id, action string, actual ResourceCost, expiry *sweep) error {
	if strings.TrimSpace(id) == "" {
		return fmt.Errorf("%w: missing id", ErrInvalid)
	}
	for {
		s, err := g.load(ctx)
		if err != nil {
			return err
		}
		var requested time.Time
		if expiry != nil {
			requested = expiry.at
			s.skipMaintenance = s.Version != expiry.firstVersion
		} else {
			requested = g.clock().UTC()
		}
		if err := g.checkClock(s, requested, action == Committed || action == Released); err != nil {
			return err
		}
		s.advance(requested)
		now := s.LastActedAt
		r, err := g.store.Get(ctx, id)
		if err != nil {
			return fmt.Errorf("reservation %s: %w", id, err)
		}
		charge := actual
		if action == Committed && r.StartedAt != nil {
			charge = maps.Clone(r.Reserved)
			maps.Copy(charge, actual)
		}
		if r.State != Open {
			if r.RetentionExpired(now) {
				return fmt.Errorf("%w: reservation %s", ErrNotFound, id)
			}
			if action == Settled || r.State == action && maps.Equal(r.Actual, charge) {
				return g.checkClock(s, requested, false)
			}
			if r.State != Settled || action != Committed || !actual.exceeds(r.Actual) {
				return fmt.Errorf("%w: %s already %s", ErrConflict, id, r.State)
			}
		}
		next := r
		next.State = action
		if r.State == Settled || !now.Before(r.ValidUntil) {
			next.State = Settled
			next.Actual = maps.Clone(r.Reserved)
			if r.State == Settled {
				maps.Copy(next.Actual, r.Actual)
			}
			for name, n := range actual {
				next.Actual[name] = max(n, next.Actual[name])
			}
		} else {
			switch action {
			case Open:
				if r.StartedAt != nil || r.StartBlocked {
					return fmt.Errorf("%w: reservation cannot start", ErrConflict)
				}
				if !slices.Equal(r.Periods, periods(now)) {
					next.StartBlocked = true
					if err := g.store.Transition(ctx, r, next, s); err != nil {
						if g.stale(ctx, s.Version, err) {
							continue
						}
						return fmt.Errorf("block start %s: %w", id, err)
					}
					return fmt.Errorf("%w: reservation period changed", ErrConflict)
				}
				next.StartedAt = &now
			case Committed:
				next.Actual = charge
			case Released:
				if r.StartedAt != nil {
					return fmt.Errorf("%w: cannot release started work", ErrConflict)
				}
			case Settled:
				return nil
			}
		}
		if next.State != Open && r.State == Open {
			next.SettledAt = &now
		}
		keys := periods(now)
		for _, key := range r.Periods {
			if !slices.Contains(keys, key) {
				keys = append(keys, key)
			}
		}
		ledger, err := g.store.LoadCounters(ctx, keys, now, g.windowStart(now, s.Snapshot))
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
		if err := g.apply(now, &s, ledger, r.AccountingChange(next, now)); err != nil {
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
		if err := l.AddBucket(now, r.Actual); err != nil {
			return err
		}
		for name, n := range r.Actual {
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

func (c ResourceCost) exceeds(other ResourceCost) bool {
	for name, n := range c {
		if n > other[name] {
			return true
		}
	}
	return false
}

func (old Reservation) AccountingChange(next Reservation, at time.Time) Reservation {
	if old.State == Settled {
		delta := ResourceCost{}
		for name, n := range next.Actual {
			if n > old.Actual[name] {
				delta[name] = n - old.Actual[name]
			}
		}
		next.Reserved = nil
		next.Actual = delta
		next.SettledAt = &at
	}
	return next
}

func sameHold(a, b Reservation) bool {
	return a.ID == b.ID && a.Emergency == b.Emergency && a.ValidUntil.Equal(b.ValidUntil) &&
		slices.Equal(a.Periods, b.Periods) && maps.Equal(a.Reserved, b.Reserved)
}

func sameStart(a, b Reservation) bool {
	if a.StartBlocked != b.StartBlocked {
		return false
	}
	if a.StartedAt == nil || b.StartedAt == nil {
		return a.StartedAt == b.StartedAt
	}
	return a.StartedAt.Equal(*b.StartedAt)
}

func (old Reservation) AllowsTransition(before, next Reservation) bool {
	if before.State != old.State || !sameHold(old, before) || !sameStart(old, before) || !sameHold(old, next) {
		return false
	}
	if old.State == Settled {
		if next.State != Settled || !sameStart(old, next) || old.SettledAt == nil || next.SettledAt == nil || !old.SettledAt.Equal(*next.SettledAt) || !maps.Equal(old.Actual, before.Actual) || !next.Actual.exceeds(old.Actual) {
			return false
		}
		for name, n := range old.Actual {
			if v, ok := next.Actual[name]; !ok || v < n {
				return false
			}
		}
		return true
	}
	if old.State != Open {
		return false
	}
	if next.State == Open {
		if old.StartedAt != nil || old.StartBlocked || next.SettledAt != nil || len(next.Actual) != 0 {
			return false
		}
		if next.StartBlocked {
			return next.StartedAt == nil
		}
		return next.StartedAt != nil && next.StartedAt.Before(old.ValidUntil)
	}
	if next.SettledAt == nil || !sameStart(old, next) {
		return false
	}
	switch next.State {
	case Committed:
		if old.StartedAt != nil {
			for name := range old.Reserved {
				if _, ok := next.Actual[name]; !ok {
					return false
				}
			}
		}
		return next.SettledAt.Before(old.ValidUntil)
	case Released:
		return old.StartedAt == nil && len(next.Actual) == 0 && next.SettledAt.Before(old.ValidUntil)
	case Settled:
		for name, amount := range old.Reserved {
			if n, ok := next.Actual[name]; !ok || n < amount {
				return false
			}
		}
		return !next.SettledAt.Before(old.ValidUntil)
	}
	return false
}
