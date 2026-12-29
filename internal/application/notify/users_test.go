package notify_test

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/univers42/jobRadar42/internal/application/notify"
	"github.com/univers42/jobRadar42/internal/application/tick"
	rg "github.com/univers42/jobRadar42/pkg/resourcegovernor"
)

func multiUserFixture(t *testing.T, backlog map[string]int) outboxFixture {
	t.Helper()
	f := newOutboxFixture(t)
	f.deps.State = f.store
	f.cfg.UserIDs = []string{"u1", "u2"}
	for _, id := range f.cfg.UserIDs {
		for i := range backlog[id] {
			f.enqueue(t, id, fmt.Sprintf("%s%030d", id, i))
		}
	}
	return f
}

func (f outboxFixture) chats() []int64 {
	var out []int64
	for _, m := range f.notifier.messages() {
		out = append(out, m.ChatID)
	}
	return out
}

func TestBacklogDoesNotTakeEverySlot(t *testing.T) {
	f := multiUserFixture(t, map[string]int{"u1": 250, "u2": 2})
	f.cfg.MaxMessages = 4
	f.run(t, rg.Normal)
	if got := f.chats(); !slices.Equal(got, []int64{123, 456, 123, 456}) {
		t.Errorf("served chats = %v", got)
	}
}

func TestRotationStartsAfterTheLastServedUser(t *testing.T) {
	f := multiUserFixture(t, map[string]int{"u1": 5, "u2": 5})
	f.cfg.MaxMessages = 1
	for range 4 {
		f.run(t, rg.Normal)
	}
	if got := f.chats(); !slices.Equal(got, []int64{123, 456, 123, 456}) {
		t.Errorf("served chats over four restarts = %v", got)
	}
}

func TestDailyNotificationBudget(t *testing.T) {
	f := multiUserFixture(t, map[string]int{"u1": 6, "u2": 4})
	f.cfg.DailyLimit = 3
	count := func() (int, int) {
		first, second := 0, 0
		for _, chat := range f.chats() {
			if chat == 123 {
				first++
			} else {
				second++
			}
		}
		return first, second
	}
	for _, step := range []struct {
		advance       time.Duration
		first, second int
	}{{0, 3, 3}, {time.Hour, 3, 3}, {24 * time.Hour, 6, 4}} {
		f.clock.advance(step.advance)
		f.run(t, rg.Normal)
		if first, second := count(); first != step.first || second != step.second {
			t.Fatalf("after %s: sent %d and %d, want %d and %d", step.advance, first, second, step.first, step.second)
		}
	}
}

func TestSpentUserDoesNotBlockOthers(t *testing.T) {
	f := multiUserFixture(t, map[string]int{"u1": 150})
	f.cfg.DailyLimit = 1
	f.run(t, rg.Normal)
	f.enqueue(t, "u2", fmt.Sprintf("late%028d", 1))
	f.run(t, rg.Normal)
	if got := f.chats(); !slices.Equal(got, []int64{123, 456}) {
		t.Errorf("served chats = %v", got)
	}
}

func TestFailedSendDoesNotSpendTheBudget(t *testing.T) {
	f := multiUserFixture(t, map[string]int{"u1": 1})
	f.cfg.DailyLimit = 1
	f.notifier.err = errors.New("temporary")
	f.run(t, rg.Normal)
	f.notifier.err = nil
	f.clock.advance(2 * time.Minute)
	if _, result := f.run(t, rg.Normal); result.Sent != 1 {
		t.Errorf("sent = %d after a retry, want 1", result.Sent)
	}
}

func TestDisabledAndUnlistedUsersReceiveNothing(t *testing.T) {
	f := multiUserFixture(t, map[string]int{"u1": 2, "u2": 2})
	user, err := f.store.GetUser(t.Context(), "u1")
	if err != nil {
		t.Fatal(err)
	}
	user.Enabled = false
	if err := f.store.PutUser(t.Context(), user, user.Version); err != nil {
		t.Fatal(err)
	}
	f.run(t, rg.Normal)
	if got := f.chats(); !slices.Equal(got, []int64{456, 456}) {
		t.Errorf("served chats = %v", got)
	}
	if got := len(dueItems(t, f.store, f.clock.Now())); got != 2 {
		t.Errorf("waiting notices = %d, want 2", got)
	}
	removed := multiUserFixture(t, map[string]int{"u1": 1, "u2": 1})
	removed.cfg.UserIDs = []string{"u2"}
	removed.run(t, rg.Normal)
	if got := removed.chats(); !slices.Equal(got, []int64{456}) {
		t.Errorf("served chats after removal = %v", got)
	}
}

func TestDailyBudgetNeedsState(t *testing.T) {
	f := multiUserFixture(t, map[string]int{"u1": 1})
	f.cfg.DailyLimit, f.deps.State = 1, nil
	if err := notify.New(f.deps, f.cfg).Run(t.Context(), &tick.Run{Mode: rg.Normal}); err == nil {
		t.Error("a daily limit without a state store was accepted")
	}
	if got := f.chats(); len(got) != 0 {
		t.Errorf("sent %v", got)
	}
}

func TestUnreadableDailyCountSendsNothing(t *testing.T) {
	f := multiUserFixture(t, map[string]int{"u1": 1, "u2": 1})
	f.cfg.DailyLimit = 5
	if err := f.store.AdvanceCursor(t.Context(), "notify/day/u1", "garbage", 0); err != nil {
		t.Fatal(err)
	}
	f.run(t, rg.Normal)
	if got := f.chats(); !slices.Equal(got, []int64{456}) {
		t.Errorf("served chats = %v", got)
	}
}
