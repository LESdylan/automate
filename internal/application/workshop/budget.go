package workshop

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	app "github.com/LESdylan/automate/internal/application"
)

const dayBudgetConsumer = "workshop/day"

type dailyBudget struct {
	state app.StateStore
}

func (b dailyBudget) reserve(ctx context.Context, now time.Time, limit int) (bool, error) {
	if limit <= 0 {
		return false, nil
	}
	today := now.UTC().Format(time.DateOnly)
	cursor, err := b.state.GetCursor(ctx, dayBudgetConsumer)
	if err != nil && !errors.Is(err, app.ErrNotFound) {
		return false, fmt.Errorf("read workshop daily budget: %w", err)
	}
	count := 0
	day := today
	if cursor.After != nil {
		storedDay, storedCount, ok := parseDayBudget(*cursor.After)
		if !ok {
			return false, fmt.Errorf("unreadable workshop daily budget %q", *cursor.After)
		}
		if storedDay >= today {
			day = storedDay
			count = storedCount
		}
	}
	if count >= limit {
		return false, nil
	}
	count++
	next := fmt.Sprintf("%s/%09d", day, count)
	if err := b.state.AdvanceCursor(ctx, dayBudgetConsumer, next, cursor.Version); err != nil {
		return false, fmt.Errorf("advance workshop daily budget: %w", err)
	}
	return true, nil
}

func parseDayBudget(value string) (string, int, bool) {
	day, rawCount, found := strings.Cut(value, "/")
	if !found {
		return "", 0, false
	}
	if _, err := time.Parse(time.DateOnly, day); err != nil {
		return "", 0, false
	}
	n, err := strconv.Atoi(rawCount)
	return day, n, err == nil && n >= 0
}
