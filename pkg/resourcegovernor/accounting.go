package resourcegovernor

import (
	"fmt"
	"maps"
	"math"
	"math/bits"
	"slices"
	"time"
)

const (
	monthKeyLayout = "M#2006-01"
	dayKeyLayout   = "D#2006-01-02"
)

func periods(now time.Time) []string {
	return []string{now.Format(monthKeyLayout), now.Format(dayKeyLayout)}
}

func (l Limit) key(now time.Time) string {
	if l.Period == "day" {
		return now.Format(dayKeyLayout)
	}
	return now.Format(monthKeyLayout)
}

func (g *Governor) Limits() []Limit { return slices.Clone(g.policy.Limits) }

func (l Limit) PeriodKey(at time.Time) string { return l.key(at.UTC()) }

func (l Limit) Cutoff() int64 { return l.ceiling(false) }

func (l Limit) EmergencyCutoff() int64 { return l.ceiling(true) }

func (l Limit) ceiling(emergency bool) int64 {
	b := l.CutoffBasisPoints
	if emergency {
		b = l.EmergencyBasisPoints
	}
	return l.Limit/10000*int64(b) + l.Limit%10000*int64(b)/10000
}

func add(a, b int64) (int64, error) {
	if a < 0 || b < 0 || a > math.MaxInt64-b {
		return 0, fmt.Errorf("%w: negative amount or overflow", ErrInvalid)
	}
	return a + b, nil
}

func (c Counters) Adjust(reserved, actual ResourceCost) (Counters, error) {
	if c.Version <= 0 {
		return Counters{}, fmt.Errorf("%w: missing reservation counters", ErrUnreliable)
	}
	next := Counters{Version: c.Version, Claimed: ResourceCost{}, Used: ResourceCost{}}
	maps.Copy(next.Claimed, c.Claimed)
	maps.Copy(next.Used, c.Used)
	for name, n := range reserved {
		if n < 0 || c.Used[name] < 0 || c.Claimed[name] < c.Used[name] || c.Claimed[name]-c.Used[name] < n {
			return Counters{}, fmt.Errorf("%w: missing hold for %s", ErrUnreliable, name)
		}
		next.Claimed[name] -= n
	}
	for name, n := range actual {
		var err error
		next.Claimed[name], err = add(next.Claimed[name], n)
		if err != nil {
			return Counters{}, err
		}
		next.Used[name], err = add(next.Used[name], n)
		if err != nil {
			return Counters{}, err
		}
	}
	return next, nil
}

func forecast(recent int64, remaining, observed time.Duration) (int64, error) {
	if recent < 0 || remaining < 0 || observed <= 0 || observed > 24*time.Hour {
		return 0, fmt.Errorf("%w: invalid velocity window", ErrUnreliable)
	}
	hi, lo := bits.Mul64(uint64(recent), uint64(remaining))
	if hi >= uint64(observed) {
		return 0, fmt.Errorf("%w: projection overflow", ErrInvalid)
	}
	n, rem := bits.Div64(hi, lo, uint64(observed))
	if n > math.MaxInt64 {
		return 0, fmt.Errorf("%w: projection overflow", ErrInvalid)
	}
	if rem != 0 {
		return add(int64(n), 1)
	}
	return int64(n), nil
}

func utilization(n, limit int64) OperatingMode {
	for _, step := range []struct {
		percent int64
		mode    OperatingMode
	}{{90, Paused}, {80, Critical}, {70, Restricted}, {50, Optimized}} {
		if n >= limit/100*step.percent+(limit%100*step.percent+99)/100 {
			return step.mode
		}
	}
	return Normal
}

func (u UsageReport) ResourceMode(name string) OperatingMode {
	if u.Limits[name] <= 0 {
		return Normal
	}
	return utilization(u.Projected[name]+u.Claimed[name]-u.Used[name], u.Limits[name])
}

func rank(m OperatingMode) int {
	return slices.Index([]OperatingMode{Normal, Optimized, Restricted, Critical, Paused}, m)
}

func (s *State) updateMode(now time.Time, hold time.Duration, target OperatingMode, reason string) {
	if rank(target) >= rank(s.Mode) {
		s.Mode, s.Reason, s.MarginSince = target, reason, time.Time{}
	} else if s.MarginSince.IsZero() || now.Before(s.MarginSince) {
		s.MarginSince = now
	} else if now.Sub(s.MarginSince) >= hold {
		s.LastRecovery = Recovery{At: now, From: s.Mode}
		s.Mode = []OperatingMode{Normal, Optimized, Restricted, Critical, Paused}[rank(s.Mode)-1]
		s.Reason = "recovering"
		s.MarginSince = now
		if s.Mode == target {
			s.MarginSince = time.Time{}
			s.Reason = reason
		}
	}
	if !s.Pause.Manual && s.Pause.Paused != (s.Mode == Paused) {
		s.Pause = PauseState{Paused: s.Mode == Paused, Reason: s.Reason, Actor: "governor", ChangedAt: now}
	}
}

func (g *Governor) measureSnapshot(now time.Time, snapshot UsageSnapshot) (UsageSnapshot, OperatingMode, string, error) {
	if snapshot.Period != now.Format(monthKeyLayout) {
		if g.policy.RequireSnapshot {
			return UsageSnapshot{}, Paused, "no usage snapshot for this month", nil
		}
		return UsageSnapshot{}, Normal, "within budget", nil
	}
	if err := g.validateSnapshot(snapshot, now); err != nil {
		return UsageSnapshot{}, "", "", fmt.Errorf("%w: %w", ErrUnreliable, err)
	}
	age := now.Sub(snapshot.SampledAt)
	if age > g.policy.SnapshotHardAge {
		return snapshot, Paused, "snapshot past hard age", nil
	}
	if age > g.policy.SnapshotSoftAge {
		return snapshot, Restricted, "snapshot past soft age", nil
	}
	return snapshot, Normal, "within budget", nil
}

func validateLedgerPeriods(now time.Time, l Ledger) error {
	for _, key := range periods(now) {
		c, ok := l.Periods[key]
		if !ok || c.Version < 0 {
			return fmt.Errorf("%w: missing or invalid counters for %s", ErrUnreliable, key)
		}
		for name, n := range c.Claimed {
			if n < 0 {
				return fmt.Errorf("%w: negative claim for %s", ErrUnreliable, name)
			}
		}
		for name, n := range c.Used {
			if n < 0 || n > c.Claimed[name] {
				return fmt.Errorf("%w: inconsistent usage for %s", ErrUnreliable, name)
			}
		}
	}
	return nil
}

func (g *Governor) measureLimit(now, midnight, nextMonth time.Time, limit Limit, l Ledger, snapshot UsageSnapshot, u *UsageReport) (OperatingMode, error) {
	name := limit.Resource
	c := l.Periods[limit.key(now)]
	used, claimed := c.Used[name], c.Claimed[name]
	u.Used[name], u.Claimed[name], u.Limits[name] = used, claimed, limit.Limit
	effective := used
	if provider, ok := snapshot.Actual[name]; ok {
		overlap, err := add(provider, l.Overlap[name])
		if err != nil {
			return "", err
		}
		effective = max(used, overlap)
	}
	u.Effective[name] = effective
	end := nextMonth
	if limit.Period == "day" {
		end = midnight.Add(24 * time.Hour)
	}
	extra, err := forecast(l.Recent[name], end.Sub(now), l.Observed)
	if err != nil {
		return "", err
	}
	projected, err := add(effective, extra)
	if err != nil {
		return "", err
	}
	u.Projected[name] = max(projected, snapshot.Forecast[name])
	worst, err := add(u.Projected[name], claimed-used)
	if err != nil {
		return "", err
	}
	return utilization(worst, limit.Limit), nil
}

func (g *Governor) measure(now time.Time, s *State, l Ledger) (UsageReport, error) {
	u := UsageReport{Used: ResourceCost{}, Claimed: ResourceCost{}, Effective: ResourceCost{}, Projected: ResourceCost{}, Limits: ResourceCost{}}
	if s.Mode != "" && rank(s.Mode) < 0 {
		return u, fmt.Errorf("%w: unknown mode", ErrUnreliable)
	}
	snapshot, target, reason, err := g.measureSnapshot(now, s.Snapshot)
	if err != nil {
		return u, err
	}
	if err := validateLedgerPeriods(now, l); err != nil {
		return u, err
	}
	midnight := now.Truncate(24 * time.Hour)
	nextMonth := time.Date(now.Year(), now.Month()+1, 1, 0, 0, 0, 0, time.UTC)
	for _, limit := range g.policy.Limits {
		mode, err := g.measureLimit(now, midnight, nextMonth, limit, l, snapshot, &u)
		if err != nil {
			return u, err
		}
		if rank(mode) > rank(target) {
			target, reason = mode, "usage or projection for "+limit.Resource
		}
	}
	s.updateMode(now, g.policy.RecoveryHold, target, reason)
	u.Mode, u.Reason = s.Mode, s.Reason
	if s.Pause.Manual {
		u.Mode, u.Reason = Paused, s.Pause.Reason
	}
	return u, nil
}
