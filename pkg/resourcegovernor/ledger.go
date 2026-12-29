package resourcegovernor

import (
	"fmt"
	"maps"
	"time"
)

func (s *State) PreserveAccounting(current State, periods ...string) {
	if current.LastActedAt.After(s.LastActedAt) {
		s.LastActedAt = current.LastActedAt
	}
	opened := make(map[string]bool, len(current.OpenedPeriods)+len(periods))
	maps.Copy(opened, s.OpenedPeriods)
	maps.Copy(opened, current.OpenedPeriods)
	for _, key := range periods {
		opened[key] = true
	}
	s.OpenedPeriods = opened
}

func (s State) CheckCounter(key string, c Counters) error {
	if s.OpenedPeriods[key] && c.Version <= 0 {
		return fmt.Errorf("%w: missing counters for %s", ErrUnreliable, key)
	}
	return nil
}

func (c ResourceCost) IsZero() bool {
	for _, v := range c {
		if v != 0 {
			return false
		}
	}
	return true
}

func (g *Governor) windowStart(now time.Time, snapshot UsageSnapshot) time.Time {
	start := now.Add(-24 * time.Hour)
	if snapshot.Period == now.Format("M#2006-01") && !snapshot.SampledAt.IsZero() {
		if from := snapshot.SampledAt.Add(-g.policy.ProviderLag); from.Before(start) {
			start = from
		}
	}
	return start.UTC().Truncate(time.Hour)
}

func NewLedger(now time.Time, start ...time.Time) (Ledger, error) {
	since := now.Add(-24 * time.Hour)
	if len(start) > 1 {
		return Ledger{}, ErrInvalid
	}
	if len(start) == 1 && start[0].Before(since) {
		since = start[0]
	}
	since = since.UTC().Truncate(time.Hour)
	if !since.Truncate(24*time.Hour).AddDate(0, 13, 0).After(now) {
		return Ledger{}, fmt.Errorf("%w: window exceeds ledger retention", ErrUnreliable)
	}
	return Ledger{Periods: make(map[string]Counters), Recent: ResourceCost{}, Overlap: ResourceCost{}, Observed: 24 * time.Hour, start: since, now: now.UTC()}, nil
}

func (l Ledger) FirstDay() time.Time { return l.start.Truncate(24 * time.Hour) }

func (l Ledger) AddBucket(at time.Time, cost ResourceCost) error {
	if at.Before(l.start) || at.After(l.now) {
		return nil
	}
	recent := at.After(l.now.Add(-l.Observed))
	for name, n := range cost {
		total, err := add(l.Overlap[name], n)
		if err != nil {
			return unreliable(err)
		}
		l.Overlap[name] = total
		if recent {
			l.Recent[name], err = add(l.Recent[name], n)
			if err != nil {
				return unreliable(err)
			}
		}
	}
	return nil
}

type Bucket struct {
	Last time.Time
	Cost ResourceCost
}

type HourlyUsage map[time.Time]Bucket

func (h HourlyUsage) Record(at time.Time, cost ResourceCost) error {
	hour := at.UTC().Truncate(time.Hour)
	b := h[hour]
	total := ResourceCost{}
	maps.Copy(total, b.Cost)
	for name, n := range cost {
		amount, err := add(total[name], n)
		if err != nil {
			return err
		}
		total[name] = amount
	}
	if at.After(b.Last) {
		b.Last = at.UTC()
	}
	b.Cost = total
	h[hour] = b
	return nil
}
