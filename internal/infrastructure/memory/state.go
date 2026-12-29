package memory

import (
	"context"
	"fmt"
	"maps"
	"math"
	"time"

	app "github.com/univers42/jobRadar42/internal/application"
	"github.com/univers42/jobRadar42/internal/domain"
)

func cloneState(v domain.SystemState) domain.SystemState {
	v.Reason, v.Actor = ptr(v.Reason), ptr(v.Actor)
	v.ChangedAt, v.MarginSince = ptr(v.ChangedAt), ptr(v.MarginSince)
	v.NoticeVersion = ptr(v.NoticeVersion)
	v.HostCooldowns = maps.Clone(v.HostCooldowns)
	return v
}
func (s *Store) GetState(ctx context.Context) (domain.SystemState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return domain.SystemState{}, err
	}
	if s.state.Version == 0 {
		return domain.SystemState{}, app.ErrNotFound
	}
	s.reconcileEvents()
	return cloneState(s.state), nil
}

func (s *Store) PutState(ctx context.Context, v domain.SystemState, expected int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.writable(ctx); err != nil {
		return err
	}
	if err := checkVersion(s.state.Version, expected); err != nil {
		return err
	}
	if err := v.Validate(); err != nil {
		return fmt.Errorf("state: %w", err)
	}
	v.Version = expected + 1
	v.EventCount = s.state.EventCount
	s.state = cloneState(v)
	return nil
}

func owns(current, want domain.SchedulerLease) bool {
	return current.Owner != nil && want.Owner != nil && *current.Owner == *want.Owner && current.Fence == want.Fence
}

func (s *Store) GetLease(ctx context.Context, name string) (domain.SchedulerLease, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	v, err := lookup(ctx, s.leases, name)
	v.Owner = ptr(v.Owner)
	return v, err
}

func (s *Store) AcquireLease(ctx context.Context, name, owner string, ttl time.Duration, now time.Time) (domain.SchedulerLease, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.writable(ctx); err != nil {
		return domain.SchedulerLease{}, err
	}
	old := s.leases[name]
	if old.Owner != nil && now.Before(old.ValidUntil) || old.Fence == math.MaxInt64 || ttl <= 0 {
		return domain.SchedulerLease{}, app.ErrConflict
	}
	v := domain.SchedulerLease{Name: name, Owner: &owner, Fence: old.Fence + 1, AcquiredAt: now, ValidUntil: now.Add(ttl), Version: old.Version + 1}
	if err := v.Validate(); err != nil {
		return domain.SchedulerLease{}, fmt.Errorf("acquire lease: %w", err)
	}
	s.leases[name] = v
	v.Owner = ptr(v.Owner)
	return v, nil
}

func (s *Store) RenewLease(ctx context.Context, l domain.SchedulerLease, ttl time.Duration, now time.Time) (domain.SchedulerLease, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.writable(ctx); err != nil {
		return domain.SchedulerLease{}, err
	}
	v := s.leases[l.Name]
	if !owns(v, l) || v.Version != l.Version || !now.Before(v.ValidUntil) || ttl <= 0 || now.Add(ttl).Before(v.ValidUntil) {
		return domain.SchedulerLease{}, app.ErrConflict
	}
	v.ValidUntil = now.Add(ttl)
	v.Version++
	s.leases[l.Name] = v
	v.Owner = ptr(v.Owner)
	return v, nil
}

func (s *Store) ReleaseLease(ctx context.Context, l domain.SchedulerLease) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.writable(ctx); err != nil {
		return err
	}
	v := s.leases[l.Name]
	if !owns(v, l) {
		return app.ErrConflict
	}
	v.Owner = nil
	v.Version++
	s.leases[l.Name] = v
	return nil
}

func (s *Store) GetCursor(ctx context.Context, consumer string) (domain.Cursor, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	c, err := lookup(ctx, s.cursors, consumer)
	c.After = ptr(c.After)
	return c, err
}

func (s *Store) AdvanceCursor(ctx context.Context, consumer, after string, expected int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.writable(ctx); err != nil {
		return err
	}
	c := s.cursors[consumer]
	if err := checkVersion(c.Version, expected); err != nil {
		return err
	}
	if c.After != nil {
		if after < *c.After {
			return app.ErrConflict
		}
		if after == *c.After {
			return nil
		}
	}
	c = domain.Cursor{Consumer: consumer, After: &after, Version: expected + 1}
	if err := c.Validate(); err != nil {
		return fmt.Errorf("advance cursor: %w", err)
	}
	s.cursors[consumer] = c
	return nil
}

func (s *Store) GetTelegramOffset(ctx context.Context) (domain.TelegramOffset, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := ctx.Err(); err != nil {
		return domain.TelegramOffset{}, err
	}
	v := s.offset
	if v.NextUpdateID == nil {
		return domain.TelegramOffset{}, app.ErrNotFound
	}
	v.NextUpdateID = ptr(v.NextUpdateID)
	return v, nil
}

func (s *Store) AdvanceTelegramOffset(ctx context.Context, next int64, expected *int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.writable(ctx); err != nil {
		return err
	}
	old := s.offset.NextUpdateID
	if next < 0 || (old == nil) != (expected == nil) || old != nil && (*old != *expected || next < *old) {
		return app.ErrConflict
	}
	if old == nil || next != *old {
		s.offset = domain.TelegramOffset{NextUpdateID: &next, Version: s.offset.Version + 1}
	}
	return nil
}
