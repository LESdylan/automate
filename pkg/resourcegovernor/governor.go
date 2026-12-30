package resourcegovernor

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"
	"time"
)

type reading struct {
	state        State
	ledger       Ledger
	usage        UsageReport
	firstVersion int64
}

func unreliable(err error) error {
	return fmt.Errorf("%w: %w", ErrUnreliable, err)
}

func (g *Governor) load(ctx context.Context) (State, error) {
	if err := ctx.Err(); err != nil {
		return State{}, err
	}
	s, err := g.store.LoadState(ctx)
	if err != nil {
		return State{}, unreliable(err)
	}
	return s, nil
}

func (g *Governor) stale(ctx context.Context, version int64, err error) bool {
	if !errors.Is(err, ErrConflict) {
		return false
	}
	current, loadErr := g.load(ctx)
	return loadErr == nil && current.Version != version
}

func (g *Governor) failClosed(ctx context.Context, now time.Time, s State, cause error) error {
	if s.Mode != Paused || !s.MarginSince.IsZero() {
		s.advance(now)
		s.updateMode(now, g.policy.RecoveryHold, Paused, ErrUnreliable.Error())
		if err := g.store.SaveState(ctx, s); err != nil {
			return unreliable(errors.Join(cause, err))
		}
	}
	return unreliable(cause)
}

func (g *Governor) checkClock(s State, now time.Time, allowRollback bool) error {
	if s.LastActedAt.IsZero() {
		return nil
	}
	if bound := g.policy.MaxClockAdvance; bound > 0 && now.After(s.LastActedAt.Add(bound)) {
		return fmt.Errorf("%w: %w: advanced beyond policy", ErrUnreliable, ErrClock)
	}
	if !allowRollback && s.LastActedAt.Sub(now) > time.Minute {
		return fmt.Errorf("%w: %w: moved backwards", ErrUnreliable, ErrClock)
	}
	return nil
}

func (s *State) advance(now time.Time) {
	if now.Before(s.LastActedAt) {
		s.skipMaintenance = true
		return
	}
	s.LastActedAt = now
}

func applySnapshot(s *State, now time.Time, snapshot *UsageSnapshot) error {
	if snapshot == nil {
		return nil
	}
	if !s.Snapshot.SampledAt.After(now) && s.Snapshot.SampledAt.After(snapshot.SampledAt) {
		return fmt.Errorf("%w: older snapshot", ErrConflict)
	}
	if snapshot.Period == s.Snapshot.Period && !snapshot.covers(s.Snapshot) {
		return fmt.Errorf("%w: partial snapshot", ErrInvalid)
	}
	s.Snapshot = *snapshot
	return nil
}

func stateChanged(s, current State, hasSnapshot bool) bool {
	modeChanged := s.Mode != current.Mode || s.Reason != current.Reason
	if current.Mode == "" && s.Mode == Normal {
		modeChanged = false
	}
	return hasSnapshot || modeChanged || s.MarginSince != current.MarginSince || s.Pause != current.Pause
}

func (g *Governor) saveReadState(ctx context.Context, s *State, current State, hasSnapshot bool) (bool, error) {
	if !stateChanged(*s, current, hasSnapshot) {
		return false, nil
	}
	if err := g.store.SaveState(ctx, *s); err != nil {
		if g.stale(ctx, s.Version, err) {
			return true, nil
		}
		return false, unreliable(err)
	}
	s.Version++
	s.skipMaintenance = true
	return false, nil
}

func (g *Governor) validateOptionalSnapshot(snapshot *UsageSnapshot, at time.Time) error {
	if snapshot == nil {
		return nil
	}
	return g.validateSnapshot(*snapshot, at)
}

func (g *Governor) readAttempt(ctx context.Context, at time.Time, snapshot *UsageSnapshot, attempt int, firstVersion *int64, setFirstVersion bool) (reading, bool, error) {
	s, err := g.load(ctx)
	if err != nil {
		return reading{}, false, err
	}
	if attempt == 0 && setFirstVersion {
		*firstVersion = s.Version
	}
	s.skipMaintenance = s.Version != *firstVersion
	if err := g.checkClock(s, at, false); err != nil {
		return reading{}, false, err
	}
	if err := g.validateOptionalSnapshot(snapshot, at); err != nil {
		return reading{}, false, err
	}
	s.advance(at)
	now := s.LastActedAt
	if err := g.settleExpired(ctx, now, *firstVersion); err != nil {
		return reading{}, false, g.failClosed(ctx, now, s, err)
	}
	sample := s.Snapshot
	if snapshot != nil {
		sample = *snapshot
	}
	ledger, err := g.store.LoadCounters(ctx, periods(now), now, g.windowStart(now, sample))
	if err != nil {
		return reading{}, false, g.failClosed(ctx, now, s, err)
	}
	current, err := g.load(ctx)
	if err != nil {
		return reading{}, false, err
	}
	if current.Version != s.Version {
		return reading{}, true, nil
	}
	current.skipMaintenance = s.skipMaintenance
	if err := applySnapshot(&s, now, snapshot); err != nil {
		return reading{}, false, err
	}
	usage, err := g.measure(now, &s, ledger)
	if err != nil {
		return reading{}, false, g.failClosed(ctx, now, current, err)
	}
	retry, err := g.saveReadState(ctx, &s, current, snapshot != nil)
	if retry || err != nil {
		return reading{}, retry, err
	}
	return reading{state: s, ledger: ledger, usage: usage, firstVersion: *firstVersion}, false, nil
}

func (g *Governor) read(ctx context.Context, at time.Time, snapshot *UsageSnapshot, carried *int64) (reading, error) {
	var firstVersion int64
	if carried != nil {
		firstVersion = *carried
	}
	for attempt := 0; ; attempt++ {
		view, retry, err := g.readAttempt(ctx, at, snapshot, attempt, &firstVersion, carried == nil)
		if retry {
			continue
		}
		if err != nil {
			return reading{}, err
		}
		return view, nil
	}
}

func (g *Governor) GetUsage(ctx context.Context) (UsageReport, error) {
	view, err := g.read(ctx, g.clock().UTC(), nil, nil)
	if err != nil {
		return UsageReport{Mode: Paused, Reason: err.Error()}, err
	}
	return view.usage, nil
}

func (g *Governor) GetOperatingMode(ctx context.Context) (OperatingMode, error) {
	u, err := g.GetUsage(ctx)
	return u.Mode, err
}

func (g *Governor) Reconcile(ctx context.Context, snapshot UsageSnapshot) error {
	_, err := g.read(ctx, g.clock().UTC(), &snapshot, nil)
	return err
}

func (g *Governor) PauseState(ctx context.Context) (PauseState, error) {
	s, err := g.load(ctx)
	if err != nil {
		return PauseState{Paused: true, Reason: err.Error()}, err
	}
	if err := g.checkClock(s, g.clock().UTC(), false); err != nil {
		return PauseState{Paused: true, Reason: err.Error()}, err
	}
	return s.Pause, nil
}

func (g *Governor) ResetClock(ctx context.Context, now time.Time, actor, reason string) error {
	if now.IsZero() || strings.TrimSpace(actor) == "" || strings.TrimSpace(reason) == "" {
		return fmt.Errorf("%w: missing reset time, actor or reason", ErrInvalid)
	}
	s, err := g.load(ctx)
	if err != nil {
		return err
	}
	s.LastActedAt = now.UTC()
	s.Mode, s.Reason, s.MarginSince = Paused, "clock reset", s.LastActedAt
	s.LastRecovery = Recovery{}
	s.resetClock = true
	s.Pause = PauseState{Paused: true, Manual: true, Actor: actor, Reason: reason, ChangedAt: s.LastActedAt}
	if err := g.store.SaveState(ctx, s); err != nil {
		return fmt.Errorf("reset clock: %w", err)
	}
	return nil
}

func (g *Governor) Pause(ctx context.Context, reason, actor string) error {
	if strings.TrimSpace(actor) == "" || strings.TrimSpace(reason) == "" {
		return fmt.Errorf("%w: missing pause actor or reason", ErrInvalid)
	}
	for {
		s, err := g.load(ctx)
		if err != nil {
			return err
		}
		now := g.clock().UTC()
		if err := g.checkClock(s, now, !s.Pause.Manual); err != nil {
			return err
		}
		if s.Pause.Manual {
			return nil
		}
		s.advance(now)
		s.Pause = PauseState{Paused: true, Manual: true, Actor: actor, Reason: reason, ChangedAt: s.LastActedAt}
		if err := g.store.SaveState(ctx, s); err != nil {
			if g.stale(ctx, s.Version, err) {
				continue
			}
			return unreliable(err)
		}
		return nil
	}
}

func (g *Governor) Resume(ctx context.Context, actor string) error {
	if strings.TrimSpace(actor) == "" {
		return fmt.Errorf("%w: missing resume actor", ErrInvalid)
	}
	for {
		now := g.clock().UTC()
		view, err := g.read(ctx, now, nil, nil)
		if err != nil {
			return err
		}
		s := view.state
		if s.Mode == Paused {
			return fmt.Errorf("%w: %s", ErrPaused, s.Reason)
		}
		if !s.Pause.Manual {
			return nil
		}
		s.Pause = PauseState{Actor: actor, ChangedAt: s.LastActedAt, Reason: "resumed"}
		if err := g.store.SaveState(ctx, s); err != nil {
			if g.stale(ctx, s.Version, err) {
				continue
			}
			return unreliable(err)
		}
		return nil
	}
}

func (g *Governor) admit(now time.Time, view reading, cost ResourceCost, emergency bool) ([]Claim, error) {
	u := view.usage
	var paused error
	if !emergency && u.Mode == Paused {
		paused = fmt.Errorf("%w: %s", ErrPaused, u.Reason)
	}
	claims := make([]Claim, 0, 2)
	for _, key := range periods(now) {
		c := view.ledger.Periods[key]
		claim := Claim{Period: key, Version: c.Version, MaxClaimed: ResourceCost{}}
		for name, amount := range cost {
			if _, err := add(c.Claimed[name], amount); err != nil {
				return nil, err
			}
			limit := g.limits[name]
			if limit.key(now) != key {
				continue
			}
			maxBefore := limit.ceiling(emergency) - amount
			if c.Claimed[name] > maxBefore || u.Effective[name] > maxBefore-(c.Claimed[name]-c.Used[name]) {
				return nil, errors.Join(paused, &QuotaError{Resource: name})
			}
			claim.MaxClaimed[name] = maxBefore
		}
		claims = append(claims, claim)
	}
	return claims, paused
}

func (g *Governor) validateRequest(cost ResourceCost) error {
	if len(cost) == 0 {
		return fmt.Errorf("%w: empty request", ErrInvalid)
	}
	return g.validate(cost)
}

func (g *Governor) Evaluate(ctx context.Context, cost ResourceCost) (Decision, error) {
	if err := g.validateRequest(cost); err != nil {
		return Decision{}, err
	}
	now := g.clock().UTC()
	view, err := g.read(ctx, now, nil, nil)
	if err != nil {
		return Decision{Mode: Paused, Reason: err.Error()}, err
	}
	_, err = g.admit(view.state.LastActedAt, view, cost, false)
	if err != nil {
		d := Decision{Mode: view.usage.Mode, Reason: err.Error()}
		if errors.Is(err, ErrInvalid) {
			return d, err
		}
		return d, nil
	}
	return Decision{Allowed: true, Mode: view.usage.Mode, Reason: view.usage.Reason}, nil
}

func (g *Governor) Reserve(ctx context.Context, id string, cost ResourceCost) (Reservation, error) {
	return g.reserve(ctx, id, cost, false)
}

func (g *Governor) ReserveEmergency(ctx context.Context, id string, cost ResourceCost) (Reservation, error) {
	return g.reserve(ctx, id, cost, true)
}

func replay(r Reservation, cost ResourceCost, emergency bool) (Reservation, error) {
	if r.Emergency != emergency || !maps.Equal(r.Reserved, cost) {
		return Reservation{}, fmt.Errorf("%w: reservation %s reused", ErrConflict, r.ID)
	}
	return r, nil
}

func applyReservedCost(ledger Ledger, keys []string, cost ResourceCost) {
	for _, key := range keys {
		c := ledger.Periods[key]
		if c.Claimed == nil {
			c.Claimed = ResourceCost{}
		}
		for name, n := range cost {
			c.Claimed[name] += n
		}
		ledger.Periods[key] = c
	}
}

func (g *Governor) reserveAttempt(ctx context.Context, id string, cost ResourceCost, emergency bool, carried *int64) (Reservation, bool, error) {
	now := g.clock().UTC()
	view, err := g.read(ctx, now, nil, carried)
	if err != nil {
		return Reservation{}, false, err
	}
	*carried = view.firstVersion
	now = view.state.LastActedAt
	stored, err := g.store.Get(ctx, id)
	if err == nil {
		if stored.RetentionExpired(now) {
			return Reservation{}, false, fmt.Errorf("%w: reservation %s retention expired", ErrConflict, id)
		}
		res, replayErr := replay(stored, cost, emergency)
		return res, false, replayErr
	}
	if !errors.Is(err, ErrNotFound) {
		return Reservation{}, false, unreliable(err)
	}
	claims, err := g.admit(now, view, cost, emergency)
	if err != nil {
		return Reservation{}, false, err
	}
	r := Reservation{ID: id, Periods: periods(now), Reserved: maps.Clone(cost), Emergency: emergency, State: Open, ValidUntil: now.Add(g.policy.ReservationTTL)}
	applyReservedCost(view.ledger, r.Periods, cost)
	if _, err = g.measure(now, &view.state, view.ledger); err != nil {
		return Reservation{}, false, err
	}
	stored, err = g.store.Create(ctx, r, claims, view.state)
	if g.stale(ctx, view.state.Version, err) {
		return Reservation{}, true, nil
	}
	if err != nil {
		return Reservation{}, false, fmt.Errorf("create %s: %w", id, err)
	}
	res, replayErr := replay(stored, cost, emergency)
	return res, false, replayErr
}

func (g *Governor) reserve(ctx context.Context, id string, cost ResourceCost, emergency bool) (Reservation, error) {
	if strings.TrimSpace(id) == "" {
		return Reservation{}, fmt.Errorf("%w: missing id", ErrInvalid)
	}
	if err := g.validateRequest(cost); err != nil {
		return Reservation{}, err
	}
	var carried *int64
	var firstVersion int64
	for {
		if carried == nil {
			res, retry, err := g.reserveAttempt(ctx, id, cost, emergency, &firstVersion)
			carried = &firstVersion
			if retry {
				continue
			}
			return res, err
		}
		res, retry, err := g.reserveAttempt(ctx, id, cost, emergency, carried)
		if retry {
			continue
		}
		return res, err
	}
}
