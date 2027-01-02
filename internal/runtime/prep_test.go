package runtime

import (
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/LESdylan/automate/internal/domain/tasks"
	"github.com/LESdylan/automate/internal/infrastructure/mock"
)

func TestPrepQueuesAndDeliversThroughRuntime(t *testing.T) {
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

	open, err := r.tasks.ListTasks(t.Context(), tasks.Open, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(open) != 1 || open[0].JobID != jobID {
		t.Fatalf("open tasks = %+v, want 1 task for %s", open, jobID)
	}

	finished := open[0]
	finished.Result = "Tailored prep notes for " + jobID
	finished.Tool = "agy"
	finished.UpdatedAt = time.Now().UTC()
	if err := r.tasks.FinishTask(t.Context(), finished, open[0].Version); err != nil {
		t.Fatal(err)
	}

	runCompletedTick(t, r)

	var delivered int
	for _, m := range mockSentMessages(t, srv.URL) {
		if strings.Contains(fmt.Sprint(m["text"]), "Tailored prep notes for "+jobID) {
			delivered++
		}
	}
	if delivered != 1 {
		t.Fatalf("delivered count = %d, want 1", delivered)
	}
	done, err := r.tasks.ListTasks(t.Context(), tasks.Done, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(done) != 0 {
		t.Fatalf("done tasks = %d, want 0", len(done))
	}
}
