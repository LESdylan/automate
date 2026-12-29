package discovery

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"time"

	app "github.com/univers42/jobRadar42/internal/application"
	"github.com/univers42/jobRadar42/internal/domain/candidates"
	"github.com/univers42/jobRadar42/internal/domain/events"
)

func HasIntent(match candidates.JobMatch) bool {
	return match.IntentID != nil && (match.Notification == nil || match.Notification.Status != "failed")
}

func ResultChanged(before, after candidates.JobMatch) bool {
	old, had := events.JobMatchedPayload(before, 0, false)
	current, has := events.JobMatchedPayload(after, 0, false)
	return had != has || !reflect.DeepEqual(old, current)
}

func MatchedEvent(match candidates.JobMatch, sourceID string, threshold int, notified bool, now time.Time) (events.Envelope, bool, error) {
	body, ok := events.JobMatchedPayload(match, threshold, false)
	if !ok {
		return events.Envelope{}, false, nil
	}
	result, err := json.Marshal(body)
	if err != nil {
		return events.Envelope{}, false, fmt.Errorf("encode match result: %w", err)
	}
	digest := sha256.Sum256(result)
	body["notified"] = notified
	payload, err := json.Marshal(body)
	if err != nil {
		return events.Envelope{}, false, fmt.Errorf("encode match event: %w", err)
	}
	key := string(events.JobMatched) + "/" + match.UserID + "/" + match.JobID + "/" + match.JobHash + "/" + hex.EncodeToString(digest[:8])
	envelope, err := events.NewEnvelope(events.Envelope{
		ID: events.NewID(now, key), Type: events.JobMatched, SchemaVersion: 1, OccurredAt: now,
		CorrelationID: sourceID, UserID: &match.UserID, IdempotencyKey: key, Payload: payload,
	})
	if err != nil {
		return events.Envelope{}, false, fmt.Errorf("build match event: %w", err)
	}
	return envelope, true, nil
}

func (s *Step) appendMatched(ctx context.Context, match candidates.JobMatch, sourceID string, threshold int, notified bool, now time.Time) error {
	event, ok, err := MatchedEvent(match, sourceID, threshold, notified, now)
	if err != nil || !ok {
		return err
	}
	if err := s.deps.Events.AppendEvent(ctx, event); err != nil && !errors.Is(err, app.ErrConflict) {
		return fmt.Errorf("append match event: %w", err)
	}
	return nil
}
