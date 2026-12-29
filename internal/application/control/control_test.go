package control_test

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/univers42/jobRadar42/internal/application/control"
	"github.com/univers42/jobRadar42/internal/domain/events"
	"github.com/univers42/jobRadar42/internal/infrastructure/memory"
	rg "github.com/univers42/jobRadar42/pkg/resourcegovernor"
	"github.com/univers42/jobRadar42/pkg/resourcegovernor/memstore"
)

func TestControl(t *testing.T) {
	for _, name := range []string{"pause", "resume", "refused", "failed notice", "repeat cycle", "concurrent pause"} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			clock := memory.FixedClock{Time: time.Unix(0, 0).UTC()}
			store := memory.New(clock)
			g, err := rg.New(memstore.New(), clock.Now, rg.Policy{Limits: []rg.Limit{{Resource: "messages", Period: "day", Limit: 100}}})
			if err != nil {
				t.Fatal(err)
			}
			notifier := &memory.Notifier{}
			if name == "failed notice" {
				notifier.Err = errors.New("offline")
			}
			deps := control.Deps{Governor: g, Store: store, Notifier: notifier, ChatID: 42, NoticeCost: rg.ResourceCost{"messages": 1}}
			c := control.New(deps)
			if name == "concurrent pause" {
				var wg sync.WaitGroup
				for range 8 {
					wg.Go(func() {
						if err := control.New(deps).Pause(ctx, "maintenance", "operator"); err != nil {
							t.Error(err)
						}
					})
				}
				wg.Wait()
			}
			for range 2 {
				if err := c.Pause(ctx, "maintenance", "operator"); err != nil {
					t.Fatal(err)
				}
			}
			status, err := c.Status(ctx)
			if err != nil || !status.Paused || status.Reason != "maintenance" || status.Actor != "operator" || status.Mode != rg.Paused {
				t.Fatal(status, err)
			}
			want := []events.Type{events.SystemPaused}
			switch name {
			case "resume", "repeat cycle":
				for range 2 {
					if err := c.Resume(ctx, "operator"); err != nil {
						t.Fatal(err)
					}
				}
				want = append(want, events.SystemResumed)
				if name == "repeat cycle" {
					if err := c.Pause(ctx, "maintenance", "operator"); err != nil {
						t.Fatal(err)
					}
					want = append(want, events.SystemPaused)
				}
			case "refused":
				if _, err := g.ReserveEmergency(ctx, "pressure", rg.ResourceCost{"messages": 89}); err != nil {
					t.Fatal(err)
				}
				if err := c.Resume(ctx, "operator"); !errors.Is(err, rg.ErrPaused) {
					t.Fatal(err)
				}
			}
			status, err = c.Status(ctx)
			if err != nil || status.Paused != (name != "resume") {
				t.Fatal(status, err)
			}
			state, err := store.GetState(ctx)
			if err != nil || state.Paused != status.Paused || state.NoticeVersion == nil || state.EventCount != int64(len(want)) {
				t.Fatal(state, err)
			}
			page, err := store.ListEvents(ctx, "", 10, "")
			if err != nil || len(page.Items) != len(want) || len(notifier.Messages()) != len(want) {
				t.Fatal(page, err, notifier.Messages())
			}
			for i, e := range page.Items {
				if e.Type != want[i] || e.Validate() != nil || !e.OccurredAt.Equal(clock.Now()) {
					t.Fatal(e)
				}
			}
			for i, m := range notifier.Messages() {
				if m.ChatID != 42 || len(m.Buttons) != 0 || !strings.HasPrefix(m.Text, string(want[i])) {
					t.Fatal(m)
				}
			}
			u, err := g.GetUsage(ctx)
			if err != nil || u.Used["messages"] != int64(len(want)) {
				t.Fatal(u, err)
			}
		})
	}
}
