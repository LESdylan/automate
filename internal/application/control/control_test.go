package control_test

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LESdylan/automate/internal/application/control"
	"github.com/LESdylan/automate/internal/domain/events"
	"github.com/LESdylan/automate/internal/infrastructure/memory"
	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
	"github.com/LESdylan/automate/pkg/resourcegovernor/memstore"
)

type controlFixture struct {
	clock    memory.FixedClock
	store    *memory.Store
	g        *rg.Governor
	notifier *memory.Notifier
	deps     control.Deps
	c        *control.Control
}

func newControlFixture(t *testing.T, failNotice bool) controlFixture {
	t.Helper()
	clock := memory.FixedClock{Time: time.Unix(0, 0).UTC()}
	store := memory.New(clock)
	g, err := rg.New(memstore.New(), clock.Now, rg.Policy{Limits: []rg.Limit{{Resource: "messages", Period: "day", Limit: 100}}})
	if err != nil {
		t.Fatal(err)
	}
	notifier := &memory.Notifier{}
	if failNotice {
		notifier.Err = errors.New("offline")
	}
	deps := control.Deps{Governor: g, Store: store, Notifier: notifier, ChatID: 42, NoticeCost: rg.ResourceCost{"messages": 1}}
	return controlFixture{clock: clock, store: store, g: g, notifier: notifier, deps: deps, c: control.New(deps)}
}

func TestControl(t *testing.T) {
	for _, name := range []string{"pause", "resume", "refused", "failed notice", "repeat cycle", "concurrent pause"} {
		t.Run(name, func(t *testing.T) {
			f := newControlFixture(t, name == "failed notice")
			want := runControlScenario(t, f, name)
			assertControlOutcome(t, f, name != "resume", want)
		})
	}
}

func runControlScenario(t *testing.T, f controlFixture, name string) []events.Type {
	t.Helper()
	ctx := t.Context()
	if name == "concurrent pause" {
		runConcurrentPause(t, f)
	}
	for range 2 {
		if err := f.c.Pause(ctx, "maintenance", "operator"); err != nil {
			t.Fatal(err)
		}
	}
	status, err := f.c.Status(ctx)
	if err != nil || !status.Paused || status.Reason != "maintenance" || status.Actor != "operator" || status.Mode != rg.Paused {
		t.Fatal(status, err)
	}
	return runControlFollowup(t, f, name)
}

func runConcurrentPause(t *testing.T, f controlFixture) {
	t.Helper()
	ctx := t.Context()
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if err := control.New(f.deps).Pause(ctx, "maintenance", "operator"); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
}

func runControlFollowup(t *testing.T, f controlFixture, name string) []events.Type {
	t.Helper()
	ctx := t.Context()
	want := []events.Type{events.SystemPaused}
	switch name {
	case "resume", "repeat cycle":
		for range 2 {
			if err := f.c.Resume(ctx, "operator"); err != nil {
				t.Fatal(err)
			}
		}
		want = append(want, events.SystemResumed)
		if name == "repeat cycle" {
			if err := f.c.Pause(ctx, "maintenance", "operator"); err != nil {
				t.Fatal(err)
			}
			want = append(want, events.SystemPaused)
		}
	case "refused":
		if _, err := f.g.ReserveEmergency(ctx, "pressure", rg.ResourceCost{"messages": 89}); err != nil {
			t.Fatal(err)
		}
		if err := f.c.Resume(ctx, "operator"); !errors.Is(err, rg.ErrPaused) {
			t.Fatal(err)
		}
	}
	return want
}

func assertControlOutcome(t *testing.T, f controlFixture, wantPaused bool, want []events.Type) {
	t.Helper()
	ctx := t.Context()
	status, err := f.c.Status(ctx)
	if err != nil || status.Paused != wantPaused {
		t.Fatal(status, err)
	}
	state, err := f.store.GetState(ctx)
	if err != nil || state.Paused != status.Paused || state.NoticeVersion == nil || state.EventCount != int64(len(want)) {
		t.Fatal(state, err)
	}
	assertControlEventsAndMessages(t, f, want)
	u, err := f.g.GetUsage(ctx)
	if err != nil || u.Used["messages"] != int64(len(want)) {
		t.Fatal(u, err)
	}
}

func assertControlEventsAndMessages(t *testing.T, f controlFixture, want []events.Type) {
	t.Helper()
	page, err := f.store.ListEvents(t.Context(), "", 10, "")
	if err != nil || len(page.Items) != len(want) || len(f.notifier.Messages()) != len(want) {
		t.Fatal(page, err, f.notifier.Messages())
	}
	for i, e := range page.Items {
		if e.Type != want[i] || e.Validate() != nil || !e.OccurredAt.Equal(f.clock.Now()) {
			t.Fatal(e)
		}
	}
	for i, m := range f.notifier.Messages() {
		if m.ChatID != 42 || len(m.Buttons) != 0 || !strings.HasPrefix(m.Text, string(want[i])) {
			t.Fatal(m)
		}
	}
}
