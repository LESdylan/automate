package workshop

import (
	"testing"
	"time"

	"github.com/LESdylan/automate/internal/infrastructure/memory"
)

type fixedClock struct{ at time.Time }

func (c fixedClock) Now() time.Time { return c.at }

func TestDailyBudget(t *testing.T) {
	day1 := time.Date(2027, 1, 2, 10, 0, 0, 0, time.UTC)
	day2 := time.Date(2027, 1, 3, 0, 1, 0, 0, time.UTC)

	store := memory.New(fixedClock{at: day1})
	budget := dailyBudget{state: store}
	ctx := t.Context()

	for i := range 5 {
		ok, err := budget.reserve(ctx, day1, 5)
		if err != nil {
			t.Fatalf("reserve %d: %v", i+1, err)
		}
		if !ok {
			t.Fatalf("reserve %d = false, want true", i+1)
		}
	}

	ok, err := budget.reserve(ctx, day1, 5)
	if err != nil {
		t.Fatalf("reserve 6: %v", err)
	}
	if ok {
		t.Fatal("reserve 6 = true, want false at daily limit")
	}

	ok, err = budget.reserve(ctx, day2, 5)
	if err != nil {
		t.Fatalf("reserve next UTC day: %v", err)
	}
	if !ok {
		t.Fatal("reserve next UTC day = false, want true after UTC day reset")
	}
}
