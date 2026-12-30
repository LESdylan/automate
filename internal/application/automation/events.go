package automation

import (
	"context"
	"errors"
	"fmt"
	"time"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/domain/events"
	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
)

func eventID(at time.Time, key string) string {
	return events.NewID(at, key)
}

const (
	maxLimit            = 100
	maxCursorSize       = 128
	errCursorRegression = "the cursor may not move backwards"
)

func validLimit(limit int) error {
	if limit < 1 || limit > maxLimit {
		return invalid("limit must be between 1 and 100")
	}
	return nil
}

func validCursor(after string) error {
	if len(after) > maxCursorSize {
		return invalid("after must be at most 128 characters")
	}
	return nil
}

func (s *Service) Events(ctx context.Context, after string, limit int) (EventPage, error) {
	if err := validLimit(limit); err != nil {
		return EventPage{}, err
	}
	if err := validCursor(after); err != nil {
		return EventPage{}, err
	}
	worst := rg.ResourceCost{ResourceReads: int64(limit)}
	value, err := s.counted(ctx, worst, true, func(ctx context.Context) (any, rg.ResourceCost, error) {
		page, err := s.deps.Events.ListEvents(ctx, after, limit, "")
		if err != nil {
			if errors.Is(err, app.ErrCursorGap) {
				return EventPage{}, rg.ResourceCost{}, s.cursorGap(ctx)
			}
			return EventPage{}, rg.ResourceCost{}, fmt.Errorf("list events: %w", err)
		}
		out := EventPage{Events: make([]events.Envelope, 0, len(page.Items))}
		bytes := 0
		for _, e := range page.Items {
			out.Events = append(out.Events, e)
			bytes += len(e.Payload) + len(e.ID) + len(e.IdempotencyKey) + len(e.CorrelationID) + 128
		}
		if page.Cursor != "" && len(page.Items) > 0 {
			next := page.Items[len(page.Items)-1].ID
			out.NextCursor = &next
		}
		return out, rg.ResourceCost{ResourceReads: readUnits(bytes)}, nil
	})
	if err != nil {
		return EventPage{}, err
	}
	return value.(EventPage), nil
}

func (s *Service) cursorGap(ctx context.Context) error {
	oldest := ""
	page, err := s.deps.Events.ListEvents(ctx, "", 1, "")
	if err == nil && len(page.Items) > 0 {
		oldest = page.Items[0].ID
	}
	return &Error{Code: CodeCursorGap, Message: "the cursor is older than the retained history", Details: map[string]any{"oldest_cursor": oldest}}
}

func (s *Service) Acknowledge(ctx context.Context, key string, req AckRequest) (AckResult, error) {
	if err := validateAck(req); err != nil {
		return AckResult{}, err
	}
	return idempotent(ctx, s, "ack", key, req, rg.ResourceCost{ResourceReads: 1, ResourceWrites: 1}, func(ctx context.Context) (AckResult, rg.ResourceCost, error) {
		return s.acknowledgeCursor(ctx, req)
	})
}

func (s *Service) acknowledgeCursor(ctx context.Context, req AckRequest) (AckResult, rg.ResourceCost, error) {
	actual := rg.ResourceCost{ResourceReads: 1}
	cursor, err := s.deps.State.GetCursor(ctx, req.Consumer)
	if err != nil && !errors.Is(err, app.ErrNotFound) {
		return AckResult{}, actual, fmt.Errorf("read cursor: %w", err)
	}
	if cursor.After != nil {
		if req.After < *cursor.After {
			return AckResult{}, actual, &Error{Code: CodeCursorRegression, Message: errCursorRegression}
		}
		if req.After == *cursor.After {
			return AckResult(req), actual, nil
		}
	}
	if err := s.advanceCursorWithRetry(ctx, req, cursor.Version); err != nil {
		return AckResult{}, actual, err
	}
	actual[ResourceWrites] = 1
	return AckResult(req), actual, nil
}

func (s *Service) advanceCursorWithRetry(ctx context.Context, req AckRequest, version int64) error {
	err := s.deps.State.AdvanceCursor(ctx, req.Consumer, req.After, version)
	if errors.Is(err, app.ErrConflict) {
		current, reloadErr := s.deps.State.GetCursor(ctx, req.Consumer)
		if reloadErr != nil && !errors.Is(reloadErr, app.ErrNotFound) {
			return fmt.Errorf("reload cursor: %w", reloadErr)
		}
		if current.After != nil && req.After <= *current.After {
			return &Error{Code: CodeCursorRegression, Message: errCursorRegression}
		}
		err = s.deps.State.AdvanceCursor(ctx, req.Consumer, req.After, current.Version)
	}
	if err != nil {
		if errors.Is(err, app.ErrConflict) {
			return &Error{Code: CodeCursorRegression, Message: errCursorRegression}
		}
		return fmt.Errorf("advance cursor: %w", err)
	}
	return nil
}
