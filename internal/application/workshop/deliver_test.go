package workshop_test

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/application/tick"
	"github.com/LESdylan/automate/internal/application/workshop"
	"github.com/LESdylan/automate/internal/domain/candidates"
	"github.com/LESdylan/automate/internal/domain/jobs"
	"github.com/LESdylan/automate/internal/domain/tasks"
	"github.com/LESdylan/automate/internal/infrastructure/memory"
	"github.com/LESdylan/automate/internal/infrastructure/telegram"
	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
)

type testClock struct{ at time.Time }

func (c testClock) Now() time.Time { return c.at }

type countingTaskStore struct {
	app.TaskStore
	calls int
}

func (c *countingTaskStore) ListTasks(ctx context.Context, state tasks.State, limit int) ([]tasks.Task, error) {
	c.calls++
	return c.TaskStore.ListTasks(ctx, state, limit)
}

type fakeNotifier struct {
	mu      sync.Mutex
	sent    []app.Message
	failAt  map[int]error
	sendErr error
}

func (n *fakeNotifier) Send(ctx context.Context, m app.Message) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := telegram.CheckHTML(m.Text); err != nil {
		return err
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	idx := len(n.sent)
	if err := n.failAt[idx]; err != nil {
		delete(n.failAt, idx)
		return err
	}
	if n.sendErr != nil {
		return n.sendErr
	}
	n.sent = append(n.sent, m)
	return nil
}

func (n *fakeNotifier) messages() []app.Message {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]app.Message(nil), n.sent...)
}

func epoch() time.Time { return time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC) }

func seedUserAndJob(t *testing.T, store *memory.Store, jobID string) {
	t.Helper()
	ctx := t.Context()
	if err := store.PutUser(ctx, candidates.User{
		UserID:         "u1",
		TelegramUserID: "1001",
		ChatID:         new("1001"),
		Enabled:        true,
	}, 0); err != nil {
		t.Fatal(err)
	}
	if jobID == "" {
		return
	}
	if err := store.PutJob(ctx, jobs.Job{
		JobID:                  jobID,
		SourceID:               "greenhouse:orbit",
		ExternalID:             "ext-" + jobID,
		CompanyID:              "co-orbit",
		CompanyName:            "Orbit",
		Title:                  new("Staff Go Engineer"),
		OriginalApplicationURL: new("https://example.com/jobs/" + jobID),
		ContentHash:            "hash-" + jobID,
		Status:                 jobs.Active,
		FirstObservedAt:        epoch(),
		LastObservedAt:         epoch(),
		LastUpdatedAt:          epoch(),
	}, 0); err != nil {
		t.Fatal(err)
	}
}

func addDoneTask(t *testing.T, store *memory.Store, jobID, result string, failed bool, attempts int64) tasks.Task {
	t.Helper()
	ctx := t.Context()
	now := epoch()
	id, err := tasks.NewID("prep", "u1", jobID)
	if err != nil {
		t.Fatal(err)
	}
	task := tasks.Task{
		TaskID:    id,
		Recipe:    "prep",
		UserID:    "u1",
		JobID:     jobID,
		State:     tasks.Open,
		CreatedAt: now,
		UpdatedAt: now,
		ExpiresAt: now.Add(tasks.Lifetime),
	}
	if err := store.AddTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	task.State = tasks.Done
	task.Result = result
	task.Tool = "agy"
	task.Failed = failed
	task.Attempts = attempts
	if err := store.FinishTask(ctx, task, 1); err != nil {
		t.Fatal(err)
	}
	list, err := store.ListTasks(ctx, tasks.Done, 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range list {
		if item.TaskID == id {
			return item
		}
	}
	t.Fatalf("finished task %s not found", id)
	return tasks.Task{}
}

func newDeliverStep(store app.TaskStore, jobsStore app.JobStore, matches app.MatchStore, notifier app.Notifier) *workshop.DeliverStep {
	return workshop.NewDeliver(workshop.DeliverDeps{
		Tasks:    store,
		Jobs:     jobsStore,
		Matches:  matches,
		Notifier: notifier,
		Clock:    testClock{at: epoch()},
		Log:      slog.New(slog.DiscardHandler),
	})
}

func assertDoneCount(t *testing.T, store app.TaskStore, want int) {
	t.Helper()
	left, err := store.ListTasks(t.Context(), tasks.Done, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(left) != want {
		t.Errorf("remaining tasks = %d, want %d", len(left), want)
	}
}

func TestDeliverEmptyList(t *testing.T) {
	store := memory.New(testClock{at: epoch()})
	counter := &countingTaskStore{TaskStore: store}
	notifier := &fakeNotifier{}
	step := newDeliverStep(counter, store, store, notifier)
	if step.Name() != "workshop" || step.Control() {
		t.Fatalf("name=%q control=%v", step.Name(), step.Control())
	}
	if err := step.Run(t.Context(), &tick.Run{Mode: rg.Normal}); err != nil {
		t.Fatal(err)
	}
	if counter.calls != 1 {
		t.Errorf("ListTasks calls = %d, want 1", counter.calls)
	}
	if got := len(notifier.messages()); got != 0 {
		t.Errorf("sent = %d, want 0", got)
	}
}

func TestDeliverShortDraft(t *testing.T) {
	store := memory.New(testClock{at: epoch()})
	seedUserAndJob(t, store, "job-1")
	addDoneTask(t, store, "job-1", "Focus on reliability & distributed systems <script>alert(1)</script>.", false, 0)
	notifier := &fakeNotifier{}
	step := newDeliverStep(store, store, store, notifier)
	if err := step.Run(t.Context(), &tick.Run{Mode: rg.Normal}); err != nil {
		t.Fatal(err)
	}
	msgs := notifier.messages()
	if len(msgs) != 1 {
		t.Fatalf("sent = %d, want 1", len(msgs))
	}
	got := msgs[0].Text
	if !strings.Contains(got, `<a href="https://example.com/jobs/job-1">Staff Go Engineer</a> - Orbit`) {
		t.Errorf("missing linked header in %q", got)
	}
	if !strings.Contains(got, "&amp; distributed systems &lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Errorf("draft HTML not escaped in %q", got)
	}
	assertDoneCount(t, store, 0)
}

func TestDeliverLongDraftSplitWithCut(t *testing.T) {
	store := memory.New(testClock{at: epoch()})
	seedUserAndJob(t, store, "job-long")
	line := strings.Repeat("<", 40) + strings.Repeat("a", 59) + "\n"
	draft := strings.Repeat(line, 60)[:tasks.MaxResultBytes]
	addDoneTask(t, store, "job-long", draft, false, 0)
	notifier := &fakeNotifier{}
	step := newDeliverStep(store, store, store, notifier)
	if err := step.Run(t.Context(), &tick.Run{Mode: rg.Normal}); err != nil {
		t.Fatal(err)
	}
	msgs := notifier.messages()
	if len(msgs) != 3 {
		t.Fatalf("parts = %d, want 3 (result bytes=%d)", len(msgs), len(draft))
	}
	for i, m := range msgs {
		if utf8.RuneCountInString(m.Text) > 3900 {
			t.Errorf("part %d length = %d > 3900", i, utf8.RuneCountInString(m.Text))
		}
	}
	if !strings.HasSuffix(msgs[2].Text, "(cut)") {
		t.Errorf("third part does not end with (cut): %q", msgs[2].Text[max(0, len(msgs[2].Text)-40):])
	}
}

func TestDeliverNeverCutsInsideEntity(t *testing.T) {
	store := memory.New(testClock{at: epoch()})
	seedUserAndJob(t, store, "job-ent")
	draft := strings.Repeat("&", 1200)
	addDoneTask(t, store, "job-ent", draft, false, 0)
	notifier := &fakeNotifier{}
	step := newDeliverStep(store, store, store, notifier)
	if err := step.Run(t.Context(), &tick.Run{Mode: rg.Normal}); err != nil {
		t.Fatal(err)
	}
	msgs := notifier.messages()
	if len(msgs) != 2 {
		t.Fatalf("parts = %d, want 2", len(msgs))
	}
	for i, m := range msgs {
		if err := telegram.CheckHTML(m.Text); err != nil {
			t.Errorf("part %d invalid HTML: %v", i, err)
		}
		if i > 0 && strings.HasPrefix(m.Text, "amp;") {
			t.Errorf("part %d starts with broken entity", i)
		}
	}
}

func TestDeliverResumeAfterFailure(t *testing.T) {
	store := memory.New(testClock{at: epoch()})
	seedUserAndJob(t, store, "job-resume")
	line := strings.Repeat(">", 40) + strings.Repeat("b", 59) + "\n"
	draft := strings.Repeat(line, 60)[:tasks.MaxResultBytes]
	addDoneTask(t, store, "job-resume", draft, false, 0)
	notifier := &fakeNotifier{failAt: map[int]error{2: errors.New("telegram timeout")}}
	step := newDeliverStep(store, store, store, notifier)
	if err := step.Run(t.Context(), &tick.Run{Mode: rg.Normal}); err != nil {
		t.Fatal(err)
	}
	if got := len(notifier.messages()); got != 2 {
		t.Fatalf("first run sent = %d, want 2", got)
	}
	if err := step.Run(t.Context(), &tick.Run{Mode: rg.Normal}); err != nil {
		t.Fatal(err)
	}
	msgs := notifier.messages()
	if len(msgs) != 3 {
		t.Fatalf("total sent = %d, want 3 (parts 1 and 2 must not resend)", len(msgs))
	}
	if !strings.HasSuffix(msgs[2].Text, "(cut)") {
		t.Errorf("resumed part 3 = %q, want (cut) suffix", msgs[2].Text[max(0, len(msgs[2].Text)-40):])
	}
	assertDoneCount(t, store, 0)
}

func TestDeliverSkippedModes(t *testing.T) {
	for _, mode := range []rg.OperatingMode{rg.Critical, rg.Paused} {
		t.Run(string(mode), func(t *testing.T) {
			store := memory.New(testClock{at: epoch()})
			seedUserAndJob(t, store, "job-mode")
			addDoneTask(t, store, "job-mode", "Draft", false, 0)
			notifier := &fakeNotifier{}
			step := newDeliverStep(store, store, store, notifier)
			if err := step.Run(t.Context(), &tick.Run{Mode: mode}); err != nil {
				t.Fatal(err)
			}
			if got := len(notifier.messages()); got != 0 {
				t.Errorf("mode %s sent %d messages, want 0", mode, got)
			}
		})
	}
}

func TestDeliverFifthAttemptDeletesTask(t *testing.T) {
	store := memory.New(testClock{at: epoch()})
	seedUserAndJob(t, store, "job-max")
	addDoneTask(t, store, "job-max", "Draft", false, 5)
	notifier := &fakeNotifier{}
	step := newDeliverStep(store, store, store, notifier)
	if err := step.Run(t.Context(), &tick.Run{Mode: rg.Normal}); err != nil {
		t.Fatal(err)
	}
	if got := len(notifier.messages()); got != 0 {
		t.Errorf("sent = %d, want 0", got)
	}
	assertDoneCount(t, store, 0)
}

func TestDeliverFailedTaskNotice(t *testing.T) {
	store := memory.New(testClock{at: epoch()})
	seedUserAndJob(t, store, "job-fail")
	addDoneTask(t, store, "job-fail", "", true, 0)
	notifier := &fakeNotifier{}
	step := newDeliverStep(store, store, store, notifier)
	if err := step.Run(t.Context(), &tick.Run{Mode: rg.Normal}); err != nil {
		t.Fatal(err)
	}
	msgs := notifier.messages()
	if len(msgs) != 1 {
		t.Fatalf("sent = %d, want 1", len(msgs))
	}
	want := "The draft for Staff Go Engineer could not be written. Send /prep job-fail to try again."
	if msgs[0].Text != want {
		t.Errorf("notice = %q, want %q", msgs[0].Text, want)
	}
}

func TestDeliverErrorIsolation(t *testing.T) {
	store := memory.New(testClock{at: epoch()})
	seedUserAndJob(t, store, "job-first")
	if err := store.PutJob(t.Context(), jobs.Job{
		JobID:           "job-second",
		SourceID:        "greenhouse:orbit",
		ExternalID:      "ext-job-second",
		CompanyID:       "co-orbit",
		CompanyName:     "Orbit",
		Title:           new("Senior Go Engineer"),
		ContentHash:     "hash-job-second",
		Status:          jobs.Active,
		FirstObservedAt: epoch(),
		LastObservedAt:  epoch(),
		LastUpdatedAt:   epoch(),
	}, 0); err != nil {
		t.Fatal(err)
	}
	addDoneTask(t, store, "job-first", "First draft", false, 0)
	addDoneTask(t, store, "job-second", "Second draft", false, 0)
	notifier := &fakeNotifier{failAt: map[int]error{0: errors.New("network error")}}
	step := newDeliverStep(store, store, store, notifier)
	if err := step.Run(t.Context(), &tick.Run{Mode: rg.Normal}); err != nil {
		t.Fatalf("step.Run returned error %v, want nil", err)
	}
	msgs := notifier.messages()
	if len(msgs) != 1 || !strings.Contains(msgs[0].Text, "Second draft") {
		t.Fatalf("sent = %+v, want only Second draft", msgs)
	}
}
