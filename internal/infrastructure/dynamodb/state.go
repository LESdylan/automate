package dynamodb

import (
	"context"
	"fmt"
	"math"
	"time"

	app "github.com/univers42/jobRadar42/internal/application"
	"github.com/univers42/jobRadar42/internal/domain"
)

type stateRecord struct {
	domain.SystemState
	lost, latest string
	nextExpiry   time.Time
}

func stateKey() key { return key{"SYS", "STATE"} }

func (s *Store) GetState(ctx context.Context) (domain.SystemState, error) {
	r, err := s.state(ctx)
	if err != nil {
		return domain.SystemState{}, err
	}
	if r.Version == 0 {
		return domain.SystemState{}, app.ErrNotFound
	}
	return r.SystemState, nil
}

func (s *Store) PutState(ctx context.Context, v domain.SystemState, expected int64) error {
	r, err := optional[stateRecord](ctx, s, stateKey())
	if err != nil {
		return err
	}
	if r.Version != expected {
		return app.ErrConflict
	}
	if err := v.Validate(); err != nil {
		return fmt.Errorf("state: %w", err)
	}
	v.EventCount = r.EventCount
	r.SystemState = v
	return s.save(ctx, stateKey(), &r, expected)
}

func owns(current, want domain.SchedulerLease) bool {
	return current.Owner != nil && want.Owner != nil && *current.Owner == *want.Owner && current.Fence == want.Fence
}

func (s *Store) GetLease(ctx context.Context, name string) (domain.SchedulerLease, error) {
	return lookup[domain.SchedulerLease](ctx, s, leaseKey(name))
}

func (s *Store) saveLease(ctx context.Context, v domain.SchedulerLease) (domain.SchedulerLease, error) {
	b := s.batch()
	b.put(leaseKey(v.Name), &v, v.Version)
	if err := s.transact(ctx, b); err != nil {
		return domain.SchedulerLease{}, err
	}
	v.Version++
	return v, nil
}

func (s *Store) AcquireLease(ctx context.Context, name, owner string, ttl time.Duration, now time.Time) (domain.SchedulerLease, error) {
	v, err := optional[domain.SchedulerLease](ctx, s, leaseKey(name))
	if err != nil {
		return domain.SchedulerLease{}, err
	}
	if v.Owner != nil && now.Before(v.ValidUntil) || v.Fence == math.MaxInt64 || ttl <= 0 {
		return domain.SchedulerLease{}, app.ErrConflict
	}
	v.Name, v.Owner, v.Fence, v.AcquiredAt, v.ValidUntil = name, &owner, v.Fence+1, now, now.Add(ttl)
	if err := v.Validate(); err != nil {
		return domain.SchedulerLease{}, fmt.Errorf("acquire lease: %w", err)
	}
	return s.saveLease(ctx, v)
}

func (s *Store) RenewLease(ctx context.Context, l domain.SchedulerLease, ttl time.Duration, now time.Time) (domain.SchedulerLease, error) {
	v, err := optional[domain.SchedulerLease](ctx, s, leaseKey(l.Name))
	if err != nil {
		return domain.SchedulerLease{}, err
	}
	if !owns(v, l) || v.Version != l.Version || !now.Before(v.ValidUntil) || ttl <= 0 || now.Add(ttl).Before(v.ValidUntil) {
		return domain.SchedulerLease{}, app.ErrConflict
	}
	v.ValidUntil = now.Add(ttl)
	return s.saveLease(ctx, v)
}

func (s *Store) ReleaseLease(ctx context.Context, l domain.SchedulerLease) error {
	v, err := optional[domain.SchedulerLease](ctx, s, leaseKey(l.Name))
	if err != nil {
		return err
	}
	if !owns(v, l) {
		return app.ErrConflict
	}
	v.Owner = nil
	_, err = s.saveLease(ctx, v)
	return err
}

func (s *Store) GetCursor(ctx context.Context, consumer string) (domain.Cursor, error) {
	return lookup[domain.Cursor](ctx, s, key{"SYS", "CURSOR#" + consumer})
}

func (s *Store) AdvanceCursor(ctx context.Context, consumer, after string, expected int64) error {
	k := key{"SYS", "CURSOR#" + consumer}
	v, err := optional[domain.Cursor](ctx, s, k)
	if err != nil {
		return err
	}
	if v.Version != expected || v.After != nil && after < *v.After {
		return app.ErrConflict
	}
	if v.After != nil && after == *v.After {
		return nil
	}
	v.Consumer, v.After = consumer, &after
	if err := v.Validate(); err != nil {
		return fmt.Errorf("cursor: %w", err)
	}
	return s.save(ctx, k, &v, expected)
}

func (s *Store) GetTelegramOffset(ctx context.Context) (domain.TelegramOffset, error) {
	return lookup[domain.TelegramOffset](ctx, s, key{"SYS", "TG#OFFSET"})
}

func (s *Store) AdvanceTelegramOffset(ctx context.Context, next int64, expected *int64) error {
	k := key{"SYS", "TG#OFFSET"}
	v, err := optional[domain.TelegramOffset](ctx, s, k)
	if err != nil {
		return err
	}
	old := v.NextUpdateID
	if next < 0 || (old == nil) != (expected == nil) || old != nil && (*old != *expected || next < *old) {
		return app.ErrConflict
	}
	if old != nil && next == *old {
		return nil
	}
	v.NextUpdateID = &next
	return s.save(ctx, k, &v, v.Version)
}
