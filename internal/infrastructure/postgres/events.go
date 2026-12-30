package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"reflect"
	"time"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/domain"
	"github.com/LESdylan/automate/internal/domain/events"
)

const eventColumns = "id, type, schema_version, occurred_at, correlation_id, user_id, idempotency_key, payload, expires_at"

const insertEventSQL = "INSERT INTO integration_events (" + eventColumns + ") VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)"

func scanEvent(row scanner) (events.Envelope, error) {
	var v events.Envelope
	var kind string
	var userID sql.NullString
	var occurred, expires sql.NullTime
	var payload []byte
	if err := row.Scan(&v.ID, &kind, &v.SchemaVersion, &occurred, &v.CorrelationID, &userID, &v.IdempotencyKey, &payload, &expires); err != nil {
		return events.Envelope{}, err
	}
	v.Type, v.UserID, v.Payload = events.Type(kind), text(userID), payload
	v.OccurredAt, v.ExpiresAt = utc(occurred), utcPtr(expires)
	return v, nil
}

func eventRow(ctx context.Context, s session, id string) (events.Envelope, bool, error) {
	v, err := scanEvent(s.QueryRowContext(ctx, "SELECT "+eventColumns+" FROM integration_events WHERE id = $1 FOR UPDATE", id))
	if errors.Is(err, sql.ErrNoRows) {
		return events.Envelope{}, false, nil
	}
	return v, err == nil, err
}

func pruneEvents(ctx context.Context, s session, now time.Time, limit int64) (int64, string, error) {
	var lost string
	if err := s.QueryRowContext(ctx,
		"SELECT COALESCE(MAX(id), '') FROM (SELECT id FROM integration_events WHERE expires_at <= $1 ORDER BY expires_at, id LIMIT $2) AS expired",
		instant(now), limit).Scan(&lost); err != nil {
		return 0, "", fmt.Errorf("scan expired events: %w", err)
	}
	deleted, err := exec(ctx, s,
		"DELETE FROM integration_events WHERE id IN (SELECT id FROM integration_events WHERE expires_at <= $1 ORDER BY expires_at, id LIMIT $2)",
		instant(now), limit)
	if err != nil {
		return 0, "", err
	}
	if deleted > 0 && lost != "" {
		if _, err := exec(ctx, s, "UPDATE system_state SET events_lost_through = greatest(events_lost_through, $1) WHERE state_key = 'STATE'", lost); err != nil {
			return 0, "", err
		}
	}
	return deleted, lost, nil
}

func (s store) reconcileEvents(ctx context.Context, tx *sql.Tx, row stateRow) (stateRow, error) {
	_, lost, err := pruneEvents(ctx, tx, s.db.now(), math.MaxInt64)
	if err != nil {
		return row, err
	}
	var count int64
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM integration_events").Scan(&count); err != nil {
		return row, fmt.Errorf("count events: %w", err)
	}
	row.lostThrough = max(row.lostThrough, lost)
	if row.state.EventCount != count {
		row.state.EventCount, row.state.Version = count, row.state.Version+1
		if err := saveState(ctx, tx, row); err != nil {
			return row, err
		}
	}
	return row, nil
}

func checkEventUnique(ctx context.Context, tx *sql.Tx, e events.Envelope, transition bool) (bool, error) {
	old, found, err := eventRow(ctx, tx, e.ID)
	if err != nil {
		return false, err
	}
	if found {
		if !transition && reflect.DeepEqual(old, e) {
			return true, nil
		}
		return false, app.ErrConflict
	}
	var key string
	err = tx.QueryRowContext(ctx, "SELECT id FROM integration_events WHERE idempotency_key = $1", e.IdempotencyKey).Scan(&key)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, fmt.Errorf("read idempotency key: %w", err)
	}
	if err == nil {
		return false, app.ErrConflict
	}
	return false, nil
}

func insertAndTrimEvent(ctx context.Context, tx *sql.Tx, e events.Envelope, count int64) (int64, string, error) {
	if _, err := exec(ctx, tx, insertEventSQL, e.ID, string(e.Type), e.SchemaVersion, instant(e.OccurredAt),
		e.CorrelationID, optionalText(e.UserID), e.IdempotencyKey, []byte(e.Payload), instantPtr(e.ExpiresAt)); err != nil {
		return 0, "", err
	}
	count++
	if count <= 10000 {
		return count, "", nil
	}
	var oldest string
	if err := tx.QueryRowContext(ctx, "SELECT id FROM integration_events WHERE id > '' ORDER BY id LIMIT 1").Scan(&oldest); err != nil {
		return 0, "", fmt.Errorf("read oldest event: %w", err)
	}
	if err := written(exec(ctx, tx, "DELETE FROM integration_events WHERE id = $1", oldest)); err != nil {
		return 0, "", err
	}
	return count - 1, oldest, nil
}

func (s store) appendEvent(ctx context.Context, tx *sql.Tx, row stateRow, e events.Envelope, transition bool) error {
	if err := e.Validate(); err != nil {
		return fmt.Errorf("event: %w", err)
	}
	e.OccurredAt = e.OccurredAt.UTC()
	expiry := e.OccurredAt.Add(7 * 24 * time.Hour)
	if e.ExpiresAt == nil || e.ExpiresAt.After(expiry) {
		e.ExpiresAt = &expiry
	}
	if replay, err := checkEventUnique(ctx, tx, e, transition); err != nil || replay {
		return err
	}
	now := s.db.now()
	deleted, lost, err := pruneEvents(ctx, tx, now, math.MaxInt64)
	if err != nil {
		return err
	}
	row.lostThrough = max(row.lostThrough, lost)
	count := row.state.EventCount - deleted
	if now.Before(*e.ExpiresAt) {
		nextCount, trimmed, err := insertAndTrimEvent(ctx, tx, e, count)
		if err != nil {
			return err
		}
		count = nextCount
		row.lostThrough = max(row.lostThrough, trimmed)
	} else {
		row.lostThrough = max(row.lostThrough, e.ID)
	}
	row.state.EventCount, row.state.Version = count, row.state.Version+1
	return saveState(ctx, tx, row)
}

func (s store) AppendEvent(ctx context.Context, e events.Envelope) error {
	return s.db.write(ctx, func(tx *sql.Tx) error {
		if err := s.db.writable(ctx, tx); err != nil {
			return err
		}
		row, err := readState(ctx, tx)
		if err != nil {
			return err
		}
		if row.state.Version == 0 {
			row.state.Mode = "NORMAL"
		}
		return s.appendEvent(ctx, tx, row, e, false)
	})
}

func (s store) AppendTransition(ctx context.Context, state domain.SystemState, expected int64, e events.Envelope) error {
	return s.db.write(ctx, func(tx *sql.Tx) error {
		if err := s.db.writable(ctx, tx); err != nil {
			return err
		}
		row, err := readState(ctx, tx)
		if err != nil {
			return err
		}
		if err := checkVersion(row.state.Version, expected); err != nil {
			return err
		}
		if err := state.Validate(); err != nil {
			return fmt.Errorf("transition state: %w", err)
		}
		if state.Paused && e.Type != events.SystemPaused || !state.Paused && e.Type != events.SystemResumed {
			return app.ErrConflict
		}
		version, count := row.state.Version, row.state.EventCount
		row.state = state
		row.state.Version, row.state.EventCount = version, count
		return s.appendEvent(ctx, tx, row, e, true)
	})
}

func (s store) ListEvents(ctx context.Context, after string, limit int, cursor string) (app.Page[events.Envelope], error) {
	var out app.Page[events.Envelope]
	if err := ctx.Err(); err != nil {
		return out, err
	}
	query := scope("events", after)
	key, err := resume(query, after, cursor)
	if err != nil {
		return out, err
	}
	err = s.db.write(ctx, func(tx *sql.Tx) error {
		row, err := readState(ctx, tx)
		if err != nil {
			return err
		}
		row, err = s.reconcileEvents(ctx, tx, row)
		if err != nil {
			return err
		}
		if key != "" && key < row.lostThrough {
			return app.ErrCursorGap
		}
		if limit <= 0 {
			return app.ErrInvalidCursor
		}
		rows, err := tx.QueryContext(ctx, "SELECT "+eventColumns+" FROM integration_events WHERE id > $1 ORDER BY id LIMIT $2", key, limit+1)
		if err != nil {
			return fmt.Errorf("list events: %w", err)
		}
		entries, err := collect(rows, scanEvent, func(e events.Envelope) string { return e.ID })
		if err != nil {
			return err
		}
		out = pageOf(query, entries, limit, nil)
		return nil
	})
	return out, err
}
