package memory

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"time"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/domain/candidates"
)

type intent [sha256.Size]byte

func outboxKey(at time.Time, id string) string { return stamp(at) + "#" + id }

func (s *Store) Enqueue(ctx context.Context, row candidates.NotificationOutbox, n candidates.Notification, expected int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.writable(ctx); err != nil {
		return err
	}
	if err := row.Validate(); err != nil {
		return fmt.Errorf("outbox: %w", err)
	}
	if err := n.Validate(); err != nil {
		return fmt.Errorf("notification: %w", err)
	}
	if row.ID != n.ID || row.UserID != n.UserID || row.JobID != n.JobID || row.DispatchState != "pending" || n.Status != "pending" || row.Attempts != 0 {
		return app.ErrConflict
	}
	expiry := n.CreatedAt.Add(30 * 24 * time.Hour)
	if row.ExpiresAt.Before(expiry) {
		expiry = row.ExpiresAt
	}
	if n.ExpiresAt.Before(expiry) {
		expiry = n.ExpiresAt
	}
	row.ExpiresAt, n.ExpiresAt = expiry, expiry
	row.Version, n.Version = 1, 1
	raw, err := json.Marshal([]any{row, n})
	if err != nil {
		return fmt.Errorf("encode intent: %w", err)
	}
	digest := sha256.Sum256(raw)
	if existing, ok := s.intents[row.ID]; ok {
		if existing != digest {
			return app.ErrConflict
		}
		return nil
	}
	m, err := lookup(ctx, s.matches.read(row.UserID).rows, row.MatchKey)
	if err != nil {
		return err
	}
	if m.Version != expected || m.JobID != row.JobID || m.IntentID != nil {
		return app.ErrConflict
	}
	m.IntentID = new(row.ID)
	m.Notification = &n
	m.Version++
	s.matches.put(m.UserID, row.MatchKey, m)
	s.outbox.put(outboxKey(row.DueAt, row.ID), row)
	s.intents[row.ID] = digest
	return nil
}

func (s *Store) ListDue(ctx context.Context, through time.Time, limit int, cursor string) (app.Page[candidates.NotificationOutbox], error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	now := s.clock.Now()
	return page(ctx, &s.outbox, pageQuery[candidates.NotificationOutbox]{
		query:   scope("due", stamp(through)),
		through: stamp(through) + "$",
		limit:   limit,
		cursor:  cursor,
		visible: func(v candidates.NotificationOutbox) (candidates.NotificationOutbox, bool) {
			return v, v.DispatchState == "pending" && now.Before(v.ExpiresAt)
		},
	})
}

func (s *Store) Claim(ctx context.Context, due time.Time, id string, expected int64) (candidates.NotificationOutbox, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.writable(ctx); err != nil {
		return candidates.NotificationOutbox{}, err
	}
	key := outboxKey(due, id)
	v, ok := s.outbox.rows[key]
	now := s.clock.Now()
	if !ok || !now.Before(v.ExpiresAt) {
		return candidates.NotificationOutbox{}, app.ErrNotFound
	}
	if v.Version != expected || v.DispatchState != "pending" || due.After(now) || s.state.Paused {
		return candidates.NotificationOutbox{}, app.ErrConflict
	}
	v.DispatchState = "in_flight"
	v.Attempts++
	v.Version++
	s.outbox.put(key, v)
	return v, nil
}

func (s *Store) Deliver(ctx context.Context, due time.Time, id string, expected int64, at time.Time) error {
	return s.finish(ctx, due, id, expected, "delivered", at)
}
func (s *Store) Retry(ctx context.Context, due time.Time, id string, expected int64, next time.Time) error {
	return s.finish(ctx, due, id, expected, "pending", next)
}
func (s *Store) MarkUncertain(ctx context.Context, due time.Time, id string, expected int64) error {
	return s.finish(ctx, due, id, expected, "uncertain", time.Time{})
}
func (s *Store) Fail(ctx context.Context, due time.Time, id string, expected int64, at time.Time) error {
	return s.finish(ctx, due, id, expected, "failed", at)
}
func (s *Store) finish(ctx context.Context, due time.Time, id string, expected int64, status string, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.writable(ctx); err != nil {
		return err
	}
	key := outboxKey(due, id)
	v, ok := s.outbox.rows[key]
	if !ok || !s.clock.Now().Before(v.ExpiresAt) {
		return app.ErrNotFound
	}
	if v.Version != expected || v.DispatchState != "in_flight" {
		return app.ErrConflict
	}
	m := s.matches.read(v.UserID).rows[v.MatchKey]
	if m.Notification == nil || m.Notification.ID != id || status != "uncertain" && at.IsZero() {
		return app.ErrConflict
	}
	n := *m.Notification
	n.Status = status
	n.Version++
	if status == "delivered" || status == "failed" {
		n.NotifiedAt = &at
	}
	m.Notification = &n
	m.Version++
	s.matches.put(v.UserID, v.MatchKey, m)
	s.outbox.remove(key)
	if status != "delivered" && status != "failed" {
		if status == "pending" {
			v.DueAt = at
		}
		v.DispatchState = status
		v.Version++
		s.outbox.put(outboxKey(v.DueAt, id), v)
	}
	return nil
}
