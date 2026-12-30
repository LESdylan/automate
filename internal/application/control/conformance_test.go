package control_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/LESdylan/automate/internal/application/control"
	"github.com/LESdylan/automate/internal/domain/events/schematest"
	"github.com/LESdylan/automate/internal/infrastructure/memory"
	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
	"github.com/LESdylan/automate/pkg/resourcegovernor/memstore"
)

func TestTransitionEventsConform(t *testing.T) {
	ctx := t.Context()
	clock := memory.FixedClock{Time: time.Unix(0, 0).UTC()}
	store := memory.New(clock)
	g, err := rg.New(memstore.New(), clock.Now, rg.Policy{Limits: []rg.Limit{{Resource: "messages", Period: "day", Limit: 100}}})
	if err != nil {
		t.Fatal(err)
	}
	c := control.New(control.Deps{Governor: g, Store: store, Notifier: &memory.Notifier{}, ChatID: 42, NoticeCost: rg.ResourceCost{"messages": 1}})
	if err := c.Pause(ctx, strings.Repeat("r", 600), strings.Repeat("a", 200)); err != nil {
		t.Fatal(err)
	}
	if err := c.Resume(ctx, "operator"); err != nil {
		t.Fatal(err)
	}
	page, err := store.ListEvents(ctx, "", 10, "")
	if err != nil || len(page.Items) != 2 {
		t.Fatal(page, err)
	}
	schematest.Check(t, page.Items...)
	for i, e := range page.Items {
		key := fmt.Sprintf("system/%020d", i+1)
		if e.ID != "19700101000000.000000000#"+key || e.IdempotencyKey != key || e.CorrelationID != key {
			t.Errorf("identity changed: id %q key %q correlation %q", e.ID, e.IdempotencyKey, e.CorrelationID)
		}
	}
}
