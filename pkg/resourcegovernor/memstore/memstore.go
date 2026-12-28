package memstore

import (
	"context"
	"fmt"
	"maps"
	"math"
	"slices"
	"sync"
	"time"

	rg "github.com/univers42/jobRadar42/pkg/resourcegovernor"
)

type Store struct {
	mu           sync.RWMutex
	state        rg.State
	counters     map[string]rg.Counters
	reservations map[string]rg.Reservation
	ledger       map[time.Time]dailyUsage
}

type dailyUsage struct {
	total   rg.ResourceCost
	buckets map[time.Time]rg.ResourceCost
}

func New() *Store {
	return &Store{
		counters:     make(map[string]rg.Counters),
		reservations: make(map[string]rg.Reservation),
		ledger:       make(map[time.Time]dailyUsage),
	}
}

func cloneState(s rg.State) rg.State {
	s.Snapshot.Actual = maps.Clone(s.Snapshot.Actual)
	s.Snapshot.Forecast = maps.Clone(s.Snapshot.Forecast)
	s.Snapshot.Limits = maps.Clone(s.Snapshot.Limits)
	return s
}

func clone(r rg.Reservation) rg.Reservation {
	r.Reserved = maps.Clone(r.Reserved)
	r.Actual = maps.Clone(r.Actual)
	r.Periods = slices.Clone(r.Periods)
	if r.StartedAt != nil {
		at := *r.StartedAt
		r.StartedAt = &at
	}
	if r.SettledAt != nil {
		at := *r.SettledAt
		r.SettledAt = &at
	}
	return r
}

func (s *Store) LoadState(ctx context.Context) (rg.State, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return cloneState(s.state), ctx.Err()
}

func (s *Store) checkState(state rg.State) error {
	if s.state.Version != state.Version {
		return rg.ErrConflict
	}
	if state.Version == math.MaxInt64 {
		return rg.ErrInvalid
	}
	return nil
}

func (s *Store) save(state rg.State) {
	state.Version++
	s.state = cloneState(state)
}

func (s *Store) SaveState(ctx context.Context, state rg.State) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.checkState(state); err != nil {
		return err
	}
	s.save(state)
	return nil
}

func increment(dst, amount rg.ResourceCost) error {
	for name, n := range amount {
		if n < 0 || dst[name] > math.MaxInt64-n {
			return fmt.Errorf("%w: amount for %s", rg.ErrInvalid, name)
		}
		dst[name] += n
	}
	return nil
}

func (s *Store) LoadCounters(ctx context.Context, periods []string, now time.Time) (rg.Ledger, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := ctx.Err(); err != nil {
		return rg.Ledger{}, err
	}
	l := rg.Ledger{Periods: make(map[string]rg.Counters), Recent: rg.ResourceCost{}, Observed: 24 * time.Hour}
	for _, key := range periods {
		c := s.counters[key]
		c.Claimed = maps.Clone(c.Claimed)
		c.Used = maps.Clone(c.Used)
		l.Periods[key] = c
	}
	start := now.UTC().Add(-l.Observed)
	for _, day := range []time.Time{start, now.UTC()} {
		for at, usage := range s.ledger[day.Truncate(24*time.Hour)].buckets {
			if at.After(start) && !at.After(now) {
				if err := increment(l.Recent, usage); err != nil {
					return rg.Ledger{}, err
				}
			}
		}
	}
	return l, nil
}

func (s *Store) Get(ctx context.Context, id string) (rg.Reservation, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := ctx.Err(); err != nil {
		return rg.Reservation{}, err
	}
	r, ok := s.reservations[id]
	if !ok {
		return rg.Reservation{}, rg.ErrNotFound
	}
	return clone(r), nil
}

func (s *Store) Create(ctx context.Context, r rg.Reservation, claims []rg.Claim, state rg.State) (rg.Reservation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return rg.Reservation{}, err
	}
	if got, ok := s.reservations[r.ID]; ok {
		return clone(got), nil
	}
	if err := s.checkState(state); err != nil {
		return rg.Reservation{}, err
	}
	if r.ID == "" || r.State != rg.Open || r.StartedAt != nil || r.SettledAt != nil || len(r.Actual) != 0 || len(r.Reserved) == 0 || r.ValidUntil.IsZero() || len(claims) != len(r.Periods) || len(claims) == 0 {
		return rg.Reservation{}, rg.ErrInvalid
	}
	pending := make(map[string]rg.Counters)
	for _, claim := range claims {
		key := claim.Period
		if _, duplicate := pending[key]; duplicate || !slices.Contains(r.Periods, key) {
			return rg.Reservation{}, rg.ErrInvalid
		}
		c := s.counters[key]
		if c.Version != claim.Version {
			return rg.Reservation{}, rg.ErrConflict
		}
		if c.Version == math.MaxInt64 {
			return rg.Reservation{}, rg.ErrInvalid
		}
		for name, maximum := range claim.MaxClaimed {
			if c.Claimed[name] > maximum {
				return rg.Reservation{}, &rg.QuotaError{Resource: name}
			}
		}
		next := rg.ResourceCost{}
		maps.Copy(next, c.Claimed)
		if err := increment(next, r.Reserved); err != nil {
			return rg.Reservation{}, err
		}
		c.Claimed = next
		c.Version++
		pending[key] = c
	}
	maps.Copy(s.counters, pending)
	s.reservations[r.ID] = clone(r)
	s.save(state)
	return clone(r), nil
}

func sameHold(a, b rg.Reservation) bool {
	return a.ID == b.ID && a.Emergency == b.Emergency && a.ValidUntil.Equal(b.ValidUntil) &&
		slices.Equal(a.Periods, b.Periods) && maps.Equal(a.Reserved, b.Reserved)
}

func sameStart(a, b rg.Reservation) bool {
	if a.StartedAt == nil || b.StartedAt == nil {
		return a.StartedAt == b.StartedAt
	}
	return a.StartedAt.Equal(*b.StartedAt)
}

func validTransition(old, next rg.Reservation) bool {
	if !sameHold(old, next) || old.State != rg.Open {
		return false
	}
	if next.State == rg.Open {
		return old.StartedAt == nil && next.StartedAt != nil && next.StartedAt.Before(old.ValidUntil) && next.SettledAt == nil && len(next.Actual) == 0
	}
	if next.SettledAt == nil || !sameStart(old, next) {
		return false
	}
	switch next.State {
	case rg.Committed:
		return true
	case rg.Released:
		return old.StartedAt == nil && len(next.Actual) == 0 && next.SettledAt.Before(old.ValidUntil)
	case rg.Settled:
		return !next.SettledAt.Before(old.ValidUntil) && maps.Equal(next.Actual, old.Reserved)
	}
	return false
}

func (s *Store) Transition(ctx context.Context, before, after rg.Reservation, state rg.State) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	stored, ok := s.reservations[before.ID]
	if !ok {
		return rg.ErrNotFound
	}
	if err := s.checkState(state); err != nil {
		return err
	}
	if before.State != rg.Open || !sameHold(stored, before) || !sameStart(stored, before) || !validTransition(stored, after) {
		return rg.ErrConflict
	}
	if after.State != rg.Open {
		pending := make(map[string]rg.Counters)
		for _, key := range stored.Periods {
			c, err := s.counters[key].Adjust(stored.Reserved, after.Actual)
			if err != nil {
				return err
			}
			if c.Version == math.MaxInt64 {
				return rg.ErrInvalid
			}
			c.Version++
			pending[key] = c
		}
		if len(after.Actual) > 0 {
			at := after.SettledAt.UTC()
			day := at.Truncate(24 * time.Hour)
			entry := s.ledger[day]
			total, bucket := rg.ResourceCost{}, rg.ResourceCost{}
			maps.Copy(total, entry.total)
			maps.Copy(bucket, entry.buckets[at])
			if err := increment(total, after.Actual); err != nil {
				return err
			}
			if err := increment(bucket, after.Actual); err != nil {
				return err
			}
			if entry.buckets == nil {
				entry.buckets = make(map[time.Time]rg.ResourceCost)
			}
			entry.total, entry.buckets[at] = total, bucket
			s.ledger[day] = entry
		}
		maps.Copy(s.counters, pending)
	}
	s.reservations[after.ID] = clone(after)
	s.save(state)
	return nil
}

func (s *Store) ListExpired(ctx context.Context, now time.Time) ([]rg.Reservation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var expired []rg.Reservation
	for id, r := range s.reservations {
		if r.State == rg.Open && !r.ValidUntil.After(now) {
			expired = append(expired, clone(r))
		}
		if r.RetentionExpired(now) {
			delete(s.reservations, id)
		}
	}
	for day, entry := range s.ledger {
		if !day.AddDate(0, 13, 0).After(now) {
			delete(s.ledger, day)
		} else if entry.buckets != nil && !day.Add(48*time.Hour).After(now) {
			entry.buckets = nil
			s.ledger[day] = entry
		}
	}
	return expired, nil
}
