package dynamodb

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/domain/candidates"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

func (s *Store) intent(ctx context.Context, k key, digest []byte) (bool, error) {
	row, err := s.get(ctx, k)
	if err != nil || len(row) == 0 {
		return false, err
	}
	stored, ok := row["d"].(*types.AttributeValueMemberB)
	if !ok || !bytes.Equal(stored.Value, digest) {
		return false, app.ErrConflict
	}
	return true, nil
}

func prepareOutboxEnqueue(v *candidates.NotificationOutbox, n *candidates.Notification) ([]byte, error) {
	if err := v.Validate(); err != nil {
		return nil, fmt.Errorf("outbox: %w", err)
	}
	if err := n.Validate(); err != nil {
		return nil, fmt.Errorf("notice: %w", err)
	}
	if v.ID != n.ID || v.UserID != n.UserID || v.JobID != n.JobID || v.DispatchState != "pending" || n.Status != "pending" || v.Attempts != 0 {
		return nil, app.ErrConflict
	}
	end := n.CreatedAt.Add(30 * 24 * time.Hour)
	if end.After(v.ExpiresAt) {
		end = v.ExpiresAt
	}
	if end.After(n.ExpiresAt) {
		end = n.ExpiresAt
	}
	v.ExpiresAt, n.ExpiresAt, v.Version, n.Version = end, end, 1, 1
	raw, err := json.Marshal([]any{*v, *n})
	if err != nil {
		return nil, fmt.Errorf("intent: %w", err)
	}
	digest := sha256.Sum256(raw)
	return digest[:], nil
}

func (s *Store) Enqueue(ctx context.Context, v candidates.NotificationOutbox, n candidates.Notification, expected int64) error {
	digest, err := prepareOutboxEnqueue(&v, &n)
	if err != nil {
		return err
	}
	id := key{"INTENT", v.ID}
	if replay, err := s.intent(ctx, id, digest); err != nil || replay {
		return err
	}
	m, err := s.GetMatch(ctx, v.UserID, v.MatchKey)
	if err != nil {
		return err
	}
	if m.Version != expected || m.JobID != v.JobID || m.IntentID != nil {
		if replay, err := s.intent(ctx, id, digest); err != nil || replay {
			return err
		}
		return app.ErrConflict
	}
	m.IntentID, m.Notification = &v.ID, &n
	b := s.batch()
	b.put(userKey(m.UserID, v.MatchKey), &m, expected)
	b.put(outboxKey(v.DueAt, v.ID), &v, 0)
	row := id.item()
	row["v"], row["d"], row["ttl"] = num(1), &types.AttributeValueMemberB{Value: digest}, num(v.ExpiresAt.Unix())
	b.putItem(row, 0)
	err = s.commit(ctx, b)
	if errors.Is(err, app.ErrConflict) {
		if replay, readErr := s.intent(ctx, id, digest); readErr != nil || replay {
			return readErr
		}
	}
	return err
}

func (s *Store) ListDue(ctx context.Context, through time.Time, limit int, cursor string) (app.Page[candidates.NotificationOutbox], error) {
	q := query{pk: "OUTBOX", before: stamp(through) + "$"}
	p, err := list[candidates.NotificationOutbox](ctx, s, q, limit, cursor)
	p.Items = slices.DeleteFunc(p.Items, func(v candidates.NotificationOutbox) bool { return v.DispatchState != "pending" })
	return p, err
}

func (s *Store) outbox(ctx context.Context, k key, expected int64, state string) (candidates.NotificationOutbox, error) {
	v, err := lookup[candidates.NotificationOutbox](ctx, s, k)
	if err != nil {
		return candidates.NotificationOutbox{}, err
	}
	if !s.now().Before(v.ExpiresAt) {
		return candidates.NotificationOutbox{}, app.ErrNotFound
	}
	if v.Version != expected || v.DispatchState != state {
		return candidates.NotificationOutbox{}, app.ErrConflict
	}
	return v, nil
}

func (s *Store) Claim(ctx context.Context, due time.Time, id string, expected int64) (candidates.NotificationOutbox, error) {
	var zero candidates.NotificationOutbox
	k := outboxKey(due, id)
	v, err := s.outbox(ctx, k, expected, "pending")
	if err != nil {
		return zero, err
	}
	state, err := optional[stateRecord](ctx, s, stateKey())
	if err != nil {
		return zero, err
	}
	if due.After(s.now()) || state.Paused {
		return zero, app.ErrConflict
	}
	v.DispatchState, v.Attempts, v.Version = "in_flight", v.Attempts+1, expected+1
	b := s.batch()
	b.put(k, &v, expected)
	b.check(stateKey(), state.Version)
	if err := s.commit(ctx, b); err != nil {
		return zero, err
	}
	return v, nil
}

func (s *Store) Deliver(ctx context.Context, due time.Time, id string, expected int64, at time.Time) error {
	return s.finish(ctx, outboxKey(due, id), expected, "delivered", at)
}

func (s *Store) Retry(ctx context.Context, due time.Time, id string, expected int64, next time.Time) error {
	return s.finish(ctx, outboxKey(due, id), expected, "pending", next)
}

func (s *Store) MarkUncertain(ctx context.Context, due time.Time, id string, expected int64) error {
	return s.finish(ctx, outboxKey(due, id), expected, "uncertain", time.Time{})
}

func (s *Store) Fail(ctx context.Context, due time.Time, id string, expected int64, at time.Time) error {
	return s.finish(ctx, outboxKey(due, id), expected, "failed", at)
}

func (s *Store) finish(ctx context.Context, k key, expected int64, status string, at time.Time) error {
	v, err := s.outbox(ctx, k, expected, "in_flight")
	if err != nil {
		return err
	}
	m, err := s.GetMatch(ctx, v.UserID, v.MatchKey)
	if err != nil {
		return err
	}
	n := m.Notification
	if n == nil || n.ID != v.ID || status != "uncertain" && at.IsZero() {
		return app.ErrConflict
	}
	n.Status, n.Version = status, n.Version+1
	b := s.batch()
	v.DispatchState = status
	switch {
	case status == "delivered" || status == "failed":
		n.NotifiedAt = &at
		b.remove(k, expected)
	case status == "pending" && !at.Equal(v.DueAt):
		v.DueAt = at
		b.remove(k, expected)
		row, err := encode(outboxKey(at, v.ID), &v, expected+1)
		if err != nil {
			return err
		}
		b.putItem(row, 0)
	default:
		b.put(k, &v, expected)
	}
	b.put(userKey(m.UserID, v.MatchKey), &m, m.Version)
	return s.commit(ctx, b)
}
