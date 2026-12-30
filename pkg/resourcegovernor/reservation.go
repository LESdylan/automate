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

func effectiveCharge(r Reservation, action string, actual ResourceCost) ResourceCost {
	if action == Committed && r.StartedAt != nil {
		charge := maps.Clone(r.Reserved)
		maps.Copy(charge, actual)
		return charge
	}
	return actual
}

func (g *Governor) checkClosedReservation(s State, requested, now time.Time, r Reservation, action string, actual, charge ResourceCost) (bool, error) {
	if r.State == Open {
		return false, nil
	}
	if r.RetentionExpired(now) {
		return true, fmt.Errorf("%w: reservation %s", ErrNotFound, r.ID)
	}
	if action == Settled || r.State == action && maps.Equal(r.Actual, charge) {
		return true, g.checkClock(s, requested, false)
	}
	if r.State != Settled || action != Committed || !actual.exceeds(r.Actual) {
		return true, fmt.Errorf("%w: %s already %s", ErrConflict, r.ID, r.State)
	}
	return false, nil
}

func settledReservation(r Reservation, actual ResourceCost) Reservation {
	next := r
	next.State = Settled
	next.Actual = maps.Clone(r.Reserved)
	if r.State == Settled {
		maps.Copy(next.Actual, r.Actual)
	}
	for name, n := range actual {
		next.Actual[name] = max(n, next.Actual[name])
	}
	return next
}

func openTransition(r Reservation, action string, charge ResourceCost, now time.Time) (next Reservation, blockStart, done bool, err error) {
	next = r
	next.State = action
	switch action {
	case Open:
		if r.StartedAt != nil || r.StartBlocked {
			return Reservation{}, false, false, fmt.Errorf("%w: reservation cannot start", ErrConflict)
		}
		if !slices.Equal(r.Periods, periods(now)) {
			next.StartBlocked = true
			return next, true, false, nil
		}
		next.StartedAt = &now
	case Committed:
		next.Actual = charge
	case Released:
		if r.StartedAt != nil {
			return Reservation{}, false, false, fmt.Errorf("%w: cannot release started work", ErrConflict)
		}
	case Settled:
		return Reservation{}, false, true, nil
	}
	return next, false, false, nil
}

func nextReservation(r Reservation, action string, actual, charge ResourceCost, now time.Time) (next Reservation, blockStart, done bool, err error) {
	if r.State == Settled || !now.Before(r.ValidUntil) {
		next = settledReservation(r, actual)
	} else {
		next, blockStart, done, err = openTransition(r, action, charge, now)
		if err != nil || done {
			return Reservation{}, false, done, err
		}
	}
	if next.State != Open && r.State == Open {
		next.SettledAt = &now
	}
	return next, blockStart, false, nil
}

func collectPeriodKeys(now time.Time, extra []string) []string {
	keys := periods(now)
	for _, key := range extra {
		if !slices.Contains(keys, key) {
			keys = append(keys, key)
		}
	}
	return keys
}

func (g *Governor) commitTransition(ctx context.Context, r, next Reservation, s State, now time.Time, action string) (bool, error) {
	ledger, err := g.store.LoadCounters(ctx, collectPeriodKeys(now, r.Periods), now, g.windowStart(now, s.Snapshot))
	if err != nil {
		return false, unreliable(err)
	}
	current, err := g.load(ctx)
	if err != nil {
		return false, err
	}
	if current.Version != s.Version {
		return true, nil
	}
	if err := g.apply(now, &s, ledger, r.AccountingChange(next, now)); err != nil {
		return false, err
	}
	if err := g.store.Transition(ctx, r, next, s); err != nil {
		if g.stale(ctx, s.Version, err) {
			return true, nil
		}
		return false, fmt.Errorf("transition %s: %w", r.ID, err)
	}
	if next.State != action {
		return false, fmt.Errorf("%w: %s expired", ErrConflict, r.ID)
	}
	return false, nil
}

func (g *Governor) changeAttempt(ctx context.Context, id, action string, actual ResourceCost, expiry *sweep) (bool, error) {
	s, err := g.load(ctx)
	if err != nil {
		return false, err
	}
	var requested time.Time
	if expiry != nil {
		requested = expiry.at
		s.skipMaintenance = s.Version != expiry.firstVersion
	} else {
		requested = g.clock().UTC()
	}
	if err := g.checkClock(s, requested, action == Committed || action == Released); err != nil {
		return false, err
	}
	s.advance(requested)
	now := s.LastActedAt
	r, err := g.store.Get(ctx, id)
	if err != nil {
		return false, fmt.Errorf("reservation %s: %w", id, err)
	}
	charge := effectiveCharge(r, action, actual)
	if done, err := g.checkClosedReservation(s, requested, now, r, action, actual, charge); done {
		return false, err
	}
	next, blockStart, done, err := nextReservation(r, action, actual, charge, now)
	if err != nil || done {
		return false, err
	}
	if blockStart {
		if err := g.store.Transition(ctx, r, next, s); err != nil {
			if g.stale(ctx, s.Version, err) {
				return true, nil
			}
			return false, fmt.Errorf("block start %s: %w", id, err)
		}
		return false, fmt.Errorf("%w: reservation period changed", ErrConflict)
	}
	return g.commitTransition(ctx, r, next, s, now, action)
}

func (g *Governor) change(ctx context.Context, id, action string, actual ResourceCost, expiry *sweep) error {
	if strings.TrimSpace(id) == "" {
		return fmt.Errorf("%w: missing id", ErrInvalid)
	}
	for {
		retry, err := g.changeAttempt(ctx, id, action, actual, expiry)
		if retry {
			continue
		}
		return err
	}
}

func applySettlement(now time.Time, s *State, l Ledger, r Reservation) error {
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
	return nil
}

func (g *Governor) apply(now time.Time, s *State, l Ledger, r Reservation) error {
	if r.State != Open {
		if err := applySettlement(now, s, l, r); err != nil {
			return err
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

func (old Reservation) allowsSettledTransition(before, next Reservation) bool {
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

func (old Reservation) allowsStartTransition(next Reservation) bool {
	if old.StartedAt != nil || old.StartBlocked || next.SettledAt != nil || len(next.Actual) != 0 {
		return false
	}
	if next.StartBlocked {
		return next.StartedAt == nil
	}
	return next.StartedAt != nil && next.StartedAt.Before(old.ValidUntil)
}

func (old Reservation) allowsCommittedTransition(next Reservation) bool {
	if old.StartedAt != nil {
		for name := range old.Reserved {
			if _, ok := next.Actual[name]; !ok {
				return false
			}
		}
	}
	return next.SettledAt.Before(old.ValidUntil)
}

func (old Reservation) allowsSettledExpiry(next Reservation) bool {
	for name, amount := range old.Reserved {
		if n, ok := next.Actual[name]; !ok || n < amount {
			return false
		}
	}
	return !next.SettledAt.Before(old.ValidUntil)
}

func (old Reservation) allowsCloseTransition(next Reservation) bool {
	if next.SettledAt == nil || !sameStart(old, next) {
		return false
	}
	switch next.State {
	case Committed:
		return old.allowsCommittedTransition(next)
	case Released:
		return old.StartedAt == nil && len(next.Actual) == 0 && next.SettledAt.Before(old.ValidUntil)
	case Settled:
		return old.allowsSettledExpiry(next)
	}
	return false
}

func (old Reservation) AllowsTransition(before, next Reservation) bool {
	if before.State != old.State || !sameHold(old, before) || !sameStart(old, before) || !sameHold(old, next) {
		return false
	}
	if old.State == Settled {
		return old.allowsSettledTransition(before, next)
	}
	if old.State != Open {
		return false
	}
	if next.State == Open {
		return old.allowsStartTransition(next)
	}
	return old.allowsCloseTransition(next)
}
