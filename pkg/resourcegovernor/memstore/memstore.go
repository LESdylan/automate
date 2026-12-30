package memstore

import (
	"context"
	"fmt"
	"maps"
	"math"
	"slices"
	"sync"
	"time"

	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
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
	buckets rg.HourlyUsage
}

func New() *Store {
	return &Store{
		counters:     make(map[string]rg.Counters),
		reservations: make(map[string]rg.Reservation),
		ledger:       make(map[time.Time]dailyUsage),
	}
}

func cloneState(s rg.State) rg.State {
	s.OpenedPeriods = maps.Clone(s.OpenedPeriods)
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

func (s *Store) pruneExpired(cutoff time.Time) {
	if cutoff.IsZero() {
		return
	}
	for id, r := range s.reservations {
		if r.RetentionExpired(cutoff) {
			delete(s.reservations, id)
		}
	}
	for day := range s.ledger {
		if !day.AddDate(0, 13, 0).After(cutoff) {
			delete(s.ledger, day)
		}
	}
}

func (s *Store) save(state rg.State, periods ...string) {
	cutoff := state.PreserveAccounting(s.state, periods...)
	s.pruneExpired(cutoff)
	if state.PrunePeriods(cutoff) {
		for _, r := range s.reservations {
			if r.State == rg.Open {
				for _, key := range r.Periods {
					state.OpenedPeriods[key] = true
				}
			}
		}
	}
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

func (s *Store) LoadCounters(ctx context.Context, periods []string, now, start time.Time) (rg.Ledger, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := ctx.Err(); err != nil {
		return rg.Ledger{}, err
	}
	l, err := rg.NewLedger(now, start)
	if err != nil {
		return rg.Ledger{}, err
	}
	state := s.state
	for _, key := range periods {
		c := s.counters[key]
		c.Claimed = maps.Clone(c.Claimed)
		c.Used = maps.Clone(c.Used)
		if err := state.CheckCounter(key, c); err != nil {
			return rg.Ledger{}, err
		}
		l.Periods[key] = c
	}
	for day, entry := range s.ledger {
		if day.Before(l.FirstDay()) {
			continue
		}
		for _, bucket := range entry.buckets {
			if err := l.AddBucket(bucket.Last, bucket.Cost); err != nil {
				return rg.Ledger{}, err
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

func validCreateRequest(r rg.Reservation, claims []rg.Claim) bool {
	return r.ID != "" && r.State == rg.Open && !r.StartBlocked && r.StartedAt == nil &&
		r.SettledAt == nil && len(r.Actual) == 0 && len(r.Reserved) != 0 &&
		!r.ValidUntil.IsZero() && len(claims) == len(r.Periods) && len(claims) != 0
}

func (s *Store) prepareClaim(r rg.Reservation, claim rg.Claim, pending map[string]rg.Counters) error {
	key := claim.Period
	if _, duplicate := pending[key]; duplicate || !slices.Contains(r.Periods, key) {
		return rg.ErrInvalid
	}
	c := s.counters[key]
	if err := s.state.CheckCounter(key, c); err != nil {
		return err
	}
	if c.Version != claim.Version {
		return rg.ErrConflict
	}
	if c.Version == math.MaxInt64 {
		return rg.ErrInvalid
	}
	for name, maximum := range claim.MaxClaimed {
		if c.Claimed[name] > maximum {
			return &rg.QuotaError{Resource: name}
		}
	}
	next := rg.ResourceCost{}
	maps.Copy(next, c.Claimed)
	if err := increment(next, r.Reserved); err != nil {
		return err
	}
	c.Claimed = next
	c.Version++
	pending[key] = c
	return nil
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
	if !validCreateRequest(r, claims) {
		return rg.Reservation{}, rg.ErrInvalid
	}
	pending := make(map[string]rg.Counters)
	for _, claim := range claims {
		if err := s.prepareClaim(r, claim, pending); err != nil {
			return rg.Reservation{}, err
		}
	}
	maps.Copy(s.counters, pending)
	s.reservations[r.ID] = clone(r)
	s.save(state, r.Periods...)
	return clone(r), nil
}

func (s *Store) recordDailyUsage(at time.Time, actual rg.ResourceCost, state *rg.State) error {
	day := at.Truncate(24 * time.Hour)
	entry := s.ledger[day]
	total := rg.ResourceCost{}
	maps.Copy(total, entry.total)
	if err := increment(total, actual); err != nil {
		return err
	}
	if entry.buckets == nil {
		entry.buckets = rg.HourlyUsage{}
	}
	if err := entry.buckets.Record(at, actual); err != nil {
		return err
	}
	entry.total = total
	s.ledger[day] = entry
	state.RecordLedgerDay(day)
	return nil
}

func (s *Store) applyTransitionAccounting(stored, after rg.Reservation, state *rg.State) error {
	change := stored.AccountingChange(after, state.LastActedAt)
	pending := make(map[string]rg.Counters)
	for _, key := range stored.Periods {
		c, err := s.counters[key].Adjust(change.Reserved, change.Actual)
		if err != nil {
			return err
		}
		if c.Version == math.MaxInt64 {
			return rg.ErrInvalid
		}
		c.Version++
		pending[key] = c
	}
	if !change.Actual.IsZero() {
		if err := s.recordDailyUsage(change.SettledAt.UTC(), change.Actual, state); err != nil {
			return err
		}
	}
	maps.Copy(s.counters, pending)
	return nil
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
	if !stored.AllowsTransition(before, after) {
		return rg.ErrConflict
	}
	if after.State != rg.Open {
		if err := s.applyTransitionAccounting(stored, after, &state); err != nil {
			return err
		}
	}
	s.reservations[after.ID] = clone(after)
	s.save(state)
	return nil
}

func (s *Store) ListExpired(ctx context.Context, now time.Time) ([]rg.Reservation, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var expired []rg.Reservation
	for _, r := range s.reservations {
		if r.State == rg.Open && !r.ValidUntil.After(now) {
			expired = append(expired, clone(r))
		}
	}
	return expired, nil
}
