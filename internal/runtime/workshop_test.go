package runtime

import (
	"context"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/LESdylan/automate/internal/domain/tasks"
	"github.com/LESdylan/automate/internal/infrastructure/mock"
)

type fixedWorkshopTool struct {
	name  string
	draft string
}

func (f fixedWorkshopTool) Name() string    { return f.name }
func (f fixedWorkshopTool) Available() bool { return true }
func (f fixedWorkshopTool) Run(_ context.Context, _ string) (string, error) {
	return f.draft, nil
}

func TestWorkshopEndToEndSQLite(t *testing.T) {
	srv := httptest.NewServer(mock.New())
	defer srv.Close()
	c := telegramConfig(t, srv.URL)
	r := newWiredRuntime(t, c)

	runCompletedTick(t, r)
	assertBaselineSilent(t, r, srv.URL)

	members, err := r.jobs.ListMemberships(t.Context(), "greenhouse:orbit", 10, "")
	if err != nil || len(members.Items) == 0 {
		t.Fatalf("memberships = %+v, err=%v", members, err)
	}
	jobID := members.Items[0].JobID

	enqueueUpdate(t, srv.URL, 1, "/prep "+jobID)
	runCompletedTick(t, r)

	draft := "Real target\nFixed draft for " + jobID
	runner, closeFn, err := NewWorkshop(t.Context(), c, slog.New(slog.DiscardHandler), fixedWorkshopTool{
		name:  "agy",
		draft: draft,
	})
	if err != nil {
		t.Fatal(err)
	}
	res, err := runner.RunOnce(t.Context())
	if closeErr := closeFn(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if err != nil || res.Outcome != "finished" || res.Tool != "agy" {
		t.Fatalf("RunOnce = %+v, err=%v", res, err)
	}

	runCompletedTick(t, r)

	var delivered int
	for _, m := range mockSentMessages(t, srv.URL) {
		if strings.Contains(fmt.Sprint(m["text"]), "Fixed draft for "+jobID) {
			delivered++
		}
	}
	if delivered != 1 {
		t.Fatalf("delivered count = %d, want 1", delivered)
	}
	for _, state := range []tasks.State{tasks.Open, tasks.Done} {
		left, err := r.tasks.ListTasks(t.Context(), state, 10)
		if err != nil {
			t.Fatal(err)
		}
		if len(left) != 0 {
			t.Fatalf("%s tasks = %d, want 0", state, len(left))
		}
	}
}
