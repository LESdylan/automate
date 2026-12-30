package dynamodb

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"time"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/domain"
	"github.com/LESdylan/automate/internal/domain/events"
)

const eventCap = 10000

func (r *stateRecord) include(e events.Envelope) {
	r.EventCount++
	r.latest = max(r.latest, e.ID)
	if r.nextExpiry.IsZero() || e.ExpiresAt.Before(r.nextExpiry) {
		r.nextExpiry = *e.ExpiresAt
	}
}

func applyEventPage(r *stateRecord, rows []item, now time.Time, expired *int64, first *string) error {
	for _, row := range rows {
		var e events.Envelope
		if err := decode(row, &e); err != nil {
			return err
		}
		if e.ExpiresAt == nil {
			return errors.New("missing event expiry")
		}
		if now.Before(*e.ExpiresAt) {
			r.include(e)
			if *first == "" {
				*first = e.ID
			}
			continue
		}
		*expired++
		r.lost = max(r.lost, e.ID)
	}
	return nil
}

func (s *Store) state(ctx context.Context) (stateRecord, error) {
	r, err := optional[stateRecord](ctx, s, stateKey())
	if err != nil || r.nextExpiry.IsZero() || s.now().Before(r.nextExpiry) {
		return r, err
	}
	old, latest := r.EventCount, r.latest
	r.latest = ""
	r.EventCount, r.nextExpiry = 0, time.Time{}
	var expired int64
	var first string
	now := s.now()
	cursor := ""
	for {
		rows, next, err := s.page(ctx, query{pk: "EVT"}, 256, cursor)
		if err != nil {
			return stateRecord{}, err
		}
		if err := applyEventPage(&r, rows, now, &expired, &first); err != nil {
			return stateRecord{}, err
		}
		if next == "" {
			break
		}
		cursor = next
	}
	if r.EventCount == 0 {
		r.lost = max(r.lost, latest)
	} else if old > r.EventCount+expired {
		r.lost = max(r.lost, first)
	}
	if err := s.save(ctx, stateKey(), &r, r.Version); err != nil {
		return stateRecord{}, err
	}
	r.Version++
	return r, nil
}

func (s *Store) AppendEvent(ctx context.Context, e events.Envelope) error {
	r, err := s.state(ctx)
	if err != nil {
		return err
	}
	if r.Version == 0 {
		r.Mode = "NORMAL"
	}
	return s.appendEvent(ctx, r, e, false)
}

func (s *Store) AppendTransition(ctx context.Context, state domain.SystemState, expected int64, e events.Envelope) error {
	r, err := s.state(ctx)
	if err != nil {
		return err
	}
	if r.Version != expected || state.Paused && e.Type != events.SystemPaused || !state.Paused && e.Type != events.SystemResumed {
		return app.ErrConflict
	}
	if err := state.Validate(); err != nil {
		return fmt.Errorf("transition: %w", err)
	}
	state.Version, state.EventCount = expected, r.EventCount
	r.SystemState = state
	return s.appendEvent(ctx, r, e, true)
}

func eventGuard(e events.Envelope) key { return key{"EVTKEY", e.IdempotencyKey} }

func (s *Store) oldest(ctx context.Context) (events.Envelope, error) {
	cursor := ""
	for {
		p, err := list[events.Envelope](ctx, s, query{pk: "EVT"}, 1, cursor)
		if err != nil {
			return events.Envelope{}, err
		}
		if len(p.Items) > 0 {
			return p.Items[0], nil
		}
		if p.Cursor == "" {
			return events.Envelope{}, app.ErrConflict
		}
		cursor = p.Cursor
	}
}

func (s *Store) evictOldestEvent(ctx context.Context, b *batch, r *stateRecord, e events.Envelope, transition bool) (keep, replay bool, err error) {
	oldest, err := s.oldest(ctx)
	if err != nil {
		return false, false, err
	}
	if oldest.ID != e.ID && oldest.IdempotencyKey == e.IdempotencyKey {
		return false, false, app.ErrConflict
	}
	if oldest.ID < e.ID {
		b.remove(key{"EVT", oldest.ID}, 1)
		b.remove(eventGuard(oldest), 1)
		r.lost = max(r.lost, oldest.ID)
		r.EventCount--
		return true, false, nil
	}
	if oldest.ID == e.ID {
		if !transition && reflect.DeepEqual(oldest, e) {
			return false, true, nil
		}
		return false, false, app.ErrConflict
	}
	return false, false, nil
}

func (s *Store) commitEventBatch(ctx context.Context, b *batch, k key, e events.Envelope, transition bool) error {
	err := s.commit(ctx, b)
	if !transition && errors.Is(err, app.ErrConflict) {
		old, readErr := optional[events.Envelope](ctx, s, k)
		if readErr != nil {
			return readErr
		}
		if reflect.DeepEqual(old, e) {
			return nil
		}
	}
	return err
}

func (s *Store) appendEvent(ctx context.Context, r stateRecord, e events.Envelope, transition bool) error {
	if err := e.Validate(); err != nil {
		return fmt.Errorf("event: %w", err)
	}
	e.OccurredAt = e.OccurredAt.UTC()
	end := e.OccurredAt.Add(7 * 24 * time.Hour)
	if e.ExpiresAt == nil || end.Before(*e.ExpiresAt) {
		e.ExpiresAt = &end
	}
	k := key{"EVT", e.ID}
	b := s.batch()
	keep := s.now().Before(*e.ExpiresAt)
	if keep && r.EventCount >= eventCap {
		var replay bool
		var err error
		keep, replay, err = s.evictOldestEvent(ctx, b, &r, e, transition)
		if err != nil {
			return err
		}
		if replay {
			return nil
		}
	}
	if keep {
		b.put(k, &e, 0)
		guard := eventGuard(e).item()
		guard["v"], guard["ttl"] = num(1), num(e.ExpiresAt.Unix())
		b.putItem(guard, 0)
		r.include(e)
	} else {
		b.check(k, 0)
		b.check(eventGuard(e), 0)
		r.lost = max(r.lost, e.ID)
	}
	b.put(stateKey(), &r, r.Version)
	return s.commitEventBatch(ctx, b, k, e, transition)
}

func (s *Store) ListEvents(ctx context.Context, after string, limit int, cursor string) (app.Page[events.Envelope], error) {
	q := query{pk: "EVT", after: after}
	sk, err := q.resume(s.table, cursor)
	if err != nil || limit <= 0 {
		return app.Page[events.Envelope]{}, app.ErrInvalidCursor
	}
	r, err := s.state(ctx)
	if err != nil {
		return app.Page[events.Envelope]{}, err
	}
	if pos := max(after, sk); pos != "" && pos < r.lost {
		return app.Page[events.Envelope]{}, app.ErrCursorGap
	}
	return list[events.Envelope](ctx, s, q, limit, cursor)
}
