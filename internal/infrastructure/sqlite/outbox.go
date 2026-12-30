package sqlite

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/domain/candidates"
)

const outboxColumns = "due_at, id, user_id, job_id, match_key, attempts, dispatch_state, payload, expires_at, version"

const insertOutboxSQL = "INSERT INTO notification_outbox (" + outboxColumns + ") VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)"

func scanOutbox(row scanner) (candidates.NotificationOutbox, error) {
	var v candidates.NotificationOutbox
	var due, expires sql.NullInt64
	if err := row.Scan(&due, &v.ID, &v.UserID, &v.JobID, &v.MatchKey, &v.Attempts, &v.DispatchState, &v.Payload, &expires, &v.Version); err != nil {
		return candidates.NotificationOutbox{}, err
	}
	v.DueAt, v.ExpiresAt = instant(due), instant(expires)
	return v, nil
}

func outboxRow(ctx context.Context, s session, due int64, id string) (candidates.NotificationOutbox, bool, error) {
	v, err := scanOutbox(s.QueryRowContext(ctx, "SELECT "+outboxColumns+" FROM notification_outbox WHERE due_at = ? AND id = ?", due, id))
	if errors.Is(err, sql.ErrNoRows) {
		return candidates.NotificationOutbox{}, false, nil
	}
	return v, err == nil, err
}

func insertOutbox(ctx context.Context, s session, v candidates.NotificationOutbox) error {
	return written(exec(ctx, s, insertOutboxSQL, milliseconds(v.DueAt), v.ID, v.UserID, v.JobID, v.MatchKey,
		v.Attempts, v.DispatchState, v.Payload, milliseconds(v.ExpiresAt), v.Version))
}

func prepareOutboxIntent(row *candidates.NotificationOutbox, n *candidates.Notification) ([]byte, error) {
	if err := row.Validate(); err != nil {
		return nil, fmt.Errorf("outbox: %w", err)
	}
	if err := n.Validate(); err != nil {
		return nil, fmt.Errorf("notification: %w", err)
	}
	if row.ID != n.ID || row.UserID != n.UserID || row.JobID != n.JobID || row.DispatchState != "pending" || n.Status != "pending" || row.Attempts != 0 {
		return nil, app.ErrConflict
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
	raw, err := json.Marshal([]any{*row, *n})
	if err != nil {
		return nil, fmt.Errorf("encode intent: %w", err)
	}
	digest := sha256.Sum256(raw)
	return digest[:], nil
}

func checkOutboxIntent(ctx context.Context, tx *sql.Tx, id string, digest []byte) (bool, error) {
	var stored []byte
	err := tx.QueryRowContext(ctx, "SELECT digest FROM notification_intents WHERE id = ?", id).Scan(&stored)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read intent: %w", err)
	}
	if !bytes.Equal(stored, digest) {
		return false, app.ErrConflict
	}
	return true, nil
}

func enqueueOutboxTx(ctx context.Context, tx *sql.Tx, row candidates.NotificationOutbox, n candidates.Notification, expectedMatch int64) error {
	digest, err := prepareOutboxIntent(&row, &n)
	if err != nil {
		return err
	}
	if replay, err := checkOutboxIntent(ctx, tx, row.ID, digest); err != nil || replay {
		return err
	}
	inverted, jobID, ok := splitMatchKey(row.MatchKey)
	if !ok {
		return app.ErrNotFound
	}
	m, err := matchRow(ctx, tx, row.UserID, inverted, jobID)
	if err != nil {
		return err
	}
	if m.Version == 0 {
		return app.ErrNotFound
	}
	if m.Version != expectedMatch || m.JobID != row.JobID || m.IntentID != nil {
		return app.ErrConflict
	}
	m.IntentID, m.Notification, m.Version = &row.ID, &n, m.Version+1
	if err := saveMatch(ctx, tx, m, expectedMatch); err != nil {
		return err
	}
	if err := insertOutbox(ctx, tx, row); err != nil {
		return err
	}
	return written(exec(ctx, tx, "INSERT INTO notification_intents (id, digest, expires_at) VALUES (?, ?, ?)", row.ID, digest, milliseconds(row.ExpiresAt)))
}

func (s store) Enqueue(ctx context.Context, row candidates.NotificationOutbox, n candidates.Notification, expectedMatch int64) error {
	return s.db.write(ctx, func(tx *sql.Tx) error {
		if err := s.db.writable(ctx, tx); err != nil {
			return err
		}
		return enqueueOutboxTx(ctx, tx, row, n, expectedMatch)
	})
}

func (s store) ListDue(ctx context.Context, through time.Time, limit int, cursor string) (app.Page[candidates.NotificationOutbox], error) {
	query := scope("due", stamp(through))
	after, err := bounds(query, "", stamp(through)+"$", limit, cursor)
	if err != nil {
		return app.Page[candidates.NotificationOutbox]{}, err
	}
	due, id := int64(math.MinInt64), ""
	if after != "" {
		var ok bool
		if due, id, ok = splitOutboxKey(after); !ok {
			return app.Page[candidates.NotificationOutbox]{}, app.ErrInvalidCursor
		}
	}
	rows, err := s.db.handle.QueryContext(ctx, "SELECT "+outboxColumns+" FROM notification_outbox WHERE (due_at, id) > (?, ?) AND due_at <= ? ORDER BY due_at, id LIMIT ?", due, id, milliseconds(through), limit+1)
	if err != nil {
		return app.Page[candidates.NotificationOutbox]{}, fmt.Errorf("list due notifications: %w", err)
	}
	entries, err := collect(rows, scanOutbox, func(v candidates.NotificationOutbox) string { return outboxKey(v.DueAt, v.ID) })
	if err != nil {
		return app.Page[candidates.NotificationOutbox]{}, err
	}
	now := s.db.now()
	return pageOf(query, entries, limit, func(v candidates.NotificationOutbox) (candidates.NotificationOutbox, bool) {
		return v, v.DispatchState == "pending" && now.Before(v.ExpiresAt)
	}), nil
}

func (s store) Claim(ctx context.Context, due time.Time, id string, expected int64) (candidates.NotificationOutbox, error) {
	var out candidates.NotificationOutbox
	err := s.db.write(ctx, func(tx *sql.Tx) error {
		if err := s.db.writable(ctx, tx); err != nil {
			return err
		}
		v, found, err := outboxRow(ctx, tx, due.UnixMilli(), id)
		if err != nil {
			return err
		}
		now := s.db.now()
		if !found || !now.Before(v.ExpiresAt) {
			return app.ErrNotFound
		}
		state, err := readState(ctx, tx)
		if err != nil {
			return err
		}
		if v.Version != expected || v.DispatchState != "pending" || due.After(now) || state.state.Paused {
			return app.ErrConflict
		}
		if err := written(exec(ctx, tx, "UPDATE notification_outbox SET dispatch_state = 'in_flight', attempts = attempts + 1, version = version + 1 WHERE due_at = ? AND id = ? AND version = ? AND dispatch_state = 'pending'", due.UnixMilli(), id, expected)); err != nil {
			return err
		}
		v.DispatchState, v.Attempts, v.Version = "in_flight", v.Attempts+1, v.Version+1
		out = v
		return nil
	})
	return out, err
}

func (s store) Deliver(ctx context.Context, due time.Time, id string, expected int64, at time.Time) error {
	return s.finish(ctx, due, id, expected, "delivered", at)
}

func (s store) Retry(ctx context.Context, due time.Time, id string, expected int64, next time.Time) error {
	return s.finish(ctx, due, id, expected, "pending", next)
}

func (s store) MarkUncertain(ctx context.Context, due time.Time, id string, expected int64) error {
	return s.finish(ctx, due, id, expected, "uncertain", time.Time{})
}

func (s store) Fail(ctx context.Context, due time.Time, id string, expected int64, at time.Time) error {
	return s.finish(ctx, due, id, expected, "failed", at)
}

func applyOutboxFinish(ctx context.Context, tx *sql.Tx, v candidates.NotificationOutbox, m candidates.JobMatch, status string, at time.Time) error {
	n := *m.Notification
	n.Status, n.Version = status, n.Version+1
	if status == "delivered" || status == "failed" {
		n.NotifiedAt = &at
	}
	m.Notification, m.Version = &n, m.Version+1
	if err := saveMatch(ctx, tx, m, m.Version-1); err != nil {
		return err
	}
	if err := written(exec(ctx, tx, "DELETE FROM notification_outbox WHERE due_at = ? AND id = ?", milliseconds(v.DueAt), v.ID)); err != nil {
		return err
	}
	if status == "delivered" || status == "failed" {
		return nil
	}
	if status == "pending" {
		v.DueAt = at
	}
	v.DispatchState, v.Version = status, v.Version+1
	return insertOutbox(ctx, tx, v)
}

type outboxFinish struct {
	due      time.Time
	id       string
	expected int64
	status   string
	at       time.Time
}

func finishOutboxTx(ctx context.Context, tx *sql.Tx, now func() time.Time, fin outboxFinish) error {
	v, found, err := outboxRow(ctx, tx, fin.due.UnixMilli(), fin.id)
	if err != nil {
		return err
	}
	if !found || !now().Before(v.ExpiresAt) {
		return app.ErrNotFound
	}
	if v.Version != fin.expected || v.DispatchState != "in_flight" {
		return app.ErrConflict
	}
	inverted, jobID, ok := splitMatchKey(v.MatchKey)
	if !ok {
		return app.ErrConflict
	}
	m, err := matchRow(ctx, tx, v.UserID, inverted, jobID)
	if err != nil {
		return err
	}
	if m.Notification == nil || m.Notification.ID != fin.id || fin.status != "uncertain" && fin.at.IsZero() {
		return app.ErrConflict
	}
	return applyOutboxFinish(ctx, tx, v, m, fin.status, fin.at)
}

func (s store) finish(ctx context.Context, due time.Time, id string, expected int64, status string, at time.Time) error {
	return s.db.write(ctx, func(tx *sql.Tx) error {
		if err := s.db.writable(ctx, tx); err != nil {
			return err
		}
		return finishOutboxTx(ctx, tx, s.db.now, outboxFinish{due: due, id: id, expected: expected, status: status, at: at})
	})
}
