package memory

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"time"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/domain"
	"github.com/LESdylan/automate/internal/domain/events"
)

func cloneEvent(e events.Envelope) events.Envelope {
	e.UserID = ptr(e.UserID)
	e.ExpiresAt = ptr(e.ExpiresAt)
	e.Payload = slices.Clone(e.Payload)
	return e
}

func (s *Store) removeEvent(id string) {
	e := s.events.rows[id]
	s.expiry.remove(stamp(*e.ExpiresAt) + id)
	s.events.remove(id)
	delete(s.eventIDs, e.IdempotencyKey)
	s.lostThrough = max(id, s.lostThrough)
}

func (s *Store) prune(now time.Time) {
	for len(s.expiry.keys) > 0 {
		id := s.expiry.rows[s.expiry.keys[0]]
		if now.Before(*s.events.rows[id].ExpiresAt) {
			break
		}
		s.removeEvent(id)
	}
}

func (s *Store) reconcileEvents() {
	s.prune(s.clock.Now())
	count := int64(len(s.events.keys))
	if s.state.EventCount != count {
		s.state.EventCount = count
		s.state.Version++
	}
}

func (s *Store) AppendEvent(ctx context.Context, e events.Envelope) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.writable(ctx); err != nil {
		return err
	}
	state := s.state
	if state.Version == 0 {
		state.Mode = "NORMAL"
	}
	return s.appendEvent(state, e, false)
}

func (s *Store) AppendTransition(ctx context.Context, state domain.SystemState, expected int64, e events.Envelope) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.writable(ctx); err != nil {
		return err
	}
	if err := checkVersion(s.state.Version, expected); err != nil {
		return err
	}
	if err := state.Validate(); err != nil {
		return fmt.Errorf("transition state: %w", err)
	}
	if state.Paused && e.Type != events.SystemPaused || !state.Paused && e.Type != events.SystemResumed {
		return app.ErrConflict
	}
	return s.appendEvent(state, e, true)
}

func (s *Store) appendEvent(state domain.SystemState, e events.Envelope, transition bool) error {
	if err := e.Validate(); err != nil {
		return fmt.Errorf("event: %w", err)
	}
	e.OccurredAt = e.OccurredAt.UTC()
	expiry := e.OccurredAt.Add(7 * 24 * time.Hour)
	if e.ExpiresAt == nil || e.ExpiresAt.After(expiry) {
		e.ExpiresAt = &expiry
	}
	if old, ok := s.events.rows[e.ID]; ok {
		if !transition && reflect.DeepEqual(old, e) {
			return nil
		}
		return app.ErrConflict
	}
	if _, ok := s.eventIDs[e.IdempotencyKey]; ok {
		return app.ErrConflict
	}
	now := s.clock.Now()
	s.prune(now)
	if now.Before(*e.ExpiresAt) {
		s.events.put(e.ID, cloneEvent(e))
		s.expiry.put(stamp(*e.ExpiresAt)+e.ID, e.ID)
		s.eventIDs[e.IdempotencyKey] = e.ID
		if len(s.events.keys) > 10000 {
			s.removeEvent(s.events.keys[0])
		}
	} else {
		s.lostThrough = max(e.ID, s.lostThrough)
	}
	state.EventCount = int64(len(s.events.keys))
	state.Version = s.state.Version + 1
	s.state = cloneState(state)
	return nil
}

func (s *Store) ListEvents(ctx context.Context, after string, limit int, cursor string) (app.Page[events.Envelope], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return app.Page[events.Envelope]{}, err
	}
	query := scope("events", after)
	key, err := resumeKey(query, after, cursor)
	if err != nil {
		return app.Page[events.Envelope]{}, err
	}
	s.reconcileEvents()
	if key != "" && key < s.lostThrough {
		return app.Page[events.Envelope]{}, app.ErrCursorGap
	}
	return page(ctx, &s.events, pageQuery[events.Envelope]{
		query: query,
		after: key,
		limit: limit,
		visible: func(e events.Envelope) (events.Envelope, bool) {
			return cloneEvent(e), true
		},
	})
}
