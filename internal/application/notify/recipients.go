package notify

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/domain/candidates"
)

const (
	rotationConsumer = "notify/rotation"
	dayConsumer      = "notify/day/"
)

type recipient struct {
	userID  string
	blocked bool
	day     string
	sent    int
	version int64
	queue   []candidates.NotificationOutbox
}

type rotation struct {
	last     string
	sequence uint64
	version  int64
}

func (s *Step) recipient(ctx context.Context, userID string, now time.Time) (*recipient, error) {
	r := &recipient{userID: userID}
	if len(s.cfg.UserIDs) > 0 && !slices.Contains(s.cfg.UserIDs, userID) {
		r.blocked = true
		return r, nil
	}
	user, err := s.deps.Matches.GetUser(ctx, userID)
	if err != nil && !errors.Is(err, app.ErrNotFound) {
		return nil, fmt.Errorf("load recipient %s: %w", userID, err)
	}
	if err == nil && !user.Enabled {
		r.blocked = true
		return r, nil
	}
	if s.cfg.DailyLimit <= 0 {
		return r, nil
	}
	r.day = now.UTC().Format(time.DateOnly)
	cursor, err := s.deps.State.GetCursor(ctx, dayConsumer+userID)
	if err != nil && !errors.Is(err, app.ErrNotFound) {
		return nil, fmt.Errorf("daily count of %s: %w", userID, err)
	}
	r.version = cursor.Version
	if cursor.After == nil {
		return r, nil
	}
	day, count, ok := parseDay(*cursor.After)
	if !ok {
		s.deps.Log.WarnContext(ctx, "daily notification count is unreadable", "user_id", userID)
		r.blocked = true
		return r, nil
	}
	if day >= r.day {
		r.day, r.sent = day, count
	}
	r.blocked = r.sent >= s.cfg.DailyLimit
	return r, nil
}

func parseDay(value string) (string, int, bool) {
	day, count, found := strings.Cut(value, "/")
	if _, err := time.Parse(time.DateOnly, day); err != nil || !found {
		return "", 0, false
	}
	n, err := strconv.Atoi(count)
	return day, n, err == nil && n >= 0
}

func (s *Step) countSent(ctx context.Context, r *recipient) error {
	if s.cfg.DailyLimit <= 0 {
		return nil
	}
	r.sent++
	r.blocked = r.sent >= s.cfg.DailyLimit
	if err := s.deps.State.AdvanceCursor(ctx, dayConsumer+r.userID, fmt.Sprintf("%s/%09d", r.day, r.sent), r.version); err != nil {
		return fmt.Errorf("daily count of %s: %w", r.userID, err)
	}
	r.version++
	return nil
}

func (s *Step) collect(ctx context.Context, now time.Time) ([]*recipient, error) {
	known := make(map[string]*recipient)
	settled := 0
	for cursor := ""; ; {
		page, err := s.deps.Outbox.ListDue(ctx, now, pageSize, cursor)
		if err != nil {
			return nil, fmt.Errorf("list due notifications: %w", err)
		}
		if err := s.collectPage(ctx, page.Items, known, &settled, now); err != nil {
			return nil, err
		}
		if page.Cursor == "" || len(s.cfg.UserIDs) > 0 && settled >= len(s.cfg.UserIDs) {
			break
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		cursor = page.Cursor
	}
	return sortedRecipients(known), nil
}

func (s *Step) collectPage(ctx context.Context, items []candidates.NotificationOutbox, known map[string]*recipient, settled *int, now time.Time) error {
	for _, item := range items {
		r, ok := known[item.UserID]
		if !ok {
			var err error
			if r, err = s.recipient(ctx, item.UserID, now); err != nil {
				return err
			}
			known[item.UserID] = r
			if r.blocked && slices.Contains(s.cfg.UserIDs, item.UserID) {
				*settled++
			}
		}
		if r.blocked || len(r.queue) >= s.cfg.MaxMessages {
			continue
		}
		r.queue = append(r.queue, item)
		if len(r.queue) == s.cfg.MaxMessages {
			*settled++
		}
	}
	return nil
}

func sortedRecipients(known map[string]*recipient) []*recipient {
	var out []*recipient
	for _, r := range known {
		if len(r.queue) > 0 {
			out = append(out, r)
		}
	}
	slices.SortFunc(out, func(a, b *recipient) int { return strings.Compare(a.userID, b.userID) })
	return out
}

func (s *Step) rotates() bool {
	return s.deps.State != nil && len(s.cfg.UserIDs) > 1
}

func (s *Step) loadRotation(ctx context.Context) (rotation, error) {
	if !s.rotates() {
		return rotation{}, nil
	}
	cursor, err := s.deps.State.GetCursor(ctx, rotationConsumer)
	if err != nil && !errors.Is(err, app.ErrNotFound) {
		return rotation{}, fmt.Errorf("notification rotation: %w", err)
	}
	turn := rotation{version: cursor.Version}
	if cursor.After == nil {
		return turn, nil
	}
	sequence, last, _ := strings.Cut(*cursor.After, "/")
	n, err := strconv.ParseUint(sequence, 10, 63)
	if err != nil {
		return rotation{}, fmt.Errorf("notification rotation: %w", err)
	}
	turn.sequence, turn.last = n, last
	return turn, nil
}

func (s *Step) saveRotation(ctx context.Context, turn rotation, last string) error {
	if !s.rotates() || last == "" || last == turn.last {
		return nil
	}
	if err := s.deps.State.AdvanceCursor(ctx, rotationConsumer, fmt.Sprintf("%019d/%s", turn.sequence+1, last), turn.version); err != nil {
		return fmt.Errorf("notification rotation: %w", err)
	}
	return nil
}

func startAfter(order []*recipient, last string) []*recipient {
	for i, r := range order {
		if r.userID > last {
			return append(slices.Clone(order[i:]), order[:i]...)
		}
	}
	return order
}
