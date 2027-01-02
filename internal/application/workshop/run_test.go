package workshop_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/application/workshop"
	"github.com/LESdylan/automate/internal/domain"
	"github.com/LESdylan/automate/internal/domain/jobs"
	"github.com/LESdylan/automate/internal/domain/tasks"
	"github.com/LESdylan/automate/internal/infrastructure/memory"
)

type fakeTool struct {
	name      string
	available bool
	calls     int
	fn        func(ctx context.Context, prompt string) (string, error)
}

func (f *fakeTool) Name() string    { return f.name }
func (f *fakeTool) Available() bool { return f.available }
func (f *fakeTool) Run(ctx context.Context, prompt string) (string, error) {
	f.calls++
	return f.fn(ctx, prompt)
}

func addOpenTask(t *testing.T, store *memory.Store, userID, jobID string, createdAt time.Time) tasks.Task {
	t.Helper()
	id, err := tasks.NewID("prep", userID, jobID)
	if err != nil {
		t.Fatal(err)
	}
	task := tasks.Task{
		TaskID:    id,
		Recipe:    "prep",
		UserID:    userID,
		JobID:     jobID,
		State:     tasks.Open,
		CreatedAt: createdAt,
		UpdatedAt: createdAt,
		ExpiresAt: createdAt.Add(tasks.Lifetime),
	}
	if err := store.AddTask(t.Context(), task); err != nil {
		t.Fatal(err)
	}
	return task
}

func addJob(t *testing.T, store *memory.Store, jobID string) {
	t.Helper()
	if err := store.PutJob(t.Context(), jobs.Job{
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

func newRunner(store *memory.Store, now time.Time, tools ...workshop.Tool) *workshop.Runner {
	return workshop.NewRunner(workshop.Config{
		PrimaryUser:   "u1",
		MaxRunsPerDay: 5,
	}, workshop.Deps{
		State:   store,
		Tasks:   store,
		Jobs:    store,
		Matches: store,
		Tools:   tools,
		Clock:   testClock{at: now},
	})
}

func TestRunOnceOldestFirst(t *testing.T) {
	base := epoch()
	store := memory.New(testClock{at: base})
	seedUserAndJob(t, store, "job-1")
	addJob(t, store, "job-2")
	addOpenTask(t, store, "u1", "job-2", base.Add(time.Minute))
	addOpenTask(t, store, "u1", "job-1", base)

	tool := &fakeTool{name: "agy", available: true, fn: func(_ context.Context, _ string) (string, error) {
		return "draft for oldest", nil
	}}
	res, err := newRunner(store, base, tool).RunOnce(t.Context())
	if err != nil || res.Outcome != "finished" || res.Tool != "agy" {
		t.Fatalf("res=%+v, err=%v", res, err)
	}
	open, _ := store.ListTasks(t.Context(), tasks.Open, 10)
	done, _ := store.ListTasks(t.Context(), tasks.Done, 10)
	if len(open) != 1 || open[0].JobID != "job-2" {
		t.Fatalf("open = %+v, want job-2", open)
	}
	if len(done) != 1 || done[0].JobID != "job-1" || done[0].Tool != "agy" || done[0].Attempts != 0 {
		t.Fatalf("done = %+v", done)
	}
}

func TestRunOnceOtherUserFails(t *testing.T) {
	base := epoch()
	store := memory.New(testClock{at: base})
	seedUserAndJob(t, store, "job-1")
	addOpenTask(t, store, "u2", "job-1", base)

	tool := &fakeTool{name: "agy", available: true, fn: func(_ context.Context, _ string) (string, error) {
		return "should not run", nil
	}}
	res, err := newRunner(store, base, tool).RunOnce(t.Context())
	if err != nil || res.Outcome != "failed_invalid_task" || tool.calls != 0 {
		t.Fatalf("res=%+v, err=%v, calls=%d", res, err, tool.calls)
	}
	done, _ := store.ListTasks(t.Context(), tasks.Done, 10)
	if len(done) != 1 || !done[0].Failed {
		t.Fatalf("done = %+v, want failed", done)
	}
}

func TestRunOncePaused(t *testing.T) {
	base := epoch()
	store := memory.New(testClock{at: base})
	seedUserAndJob(t, store, "job-1")
	addOpenTask(t, store, "u1", "job-1", base)
	if err := store.PutState(t.Context(), domain.SystemState{
		Paused:    true,
		Mode:      "PAUSED",
		Reason:    new("maintenance"),
		Actor:     new("admin"),
		ChangedAt: new(base),
	}, 0); err != nil {
		t.Fatal(err)
	}
	tool := &fakeTool{name: "agy", available: true, fn: func(_ context.Context, _ string) (string, error) {
		return "should not run", nil
	}}
	res, err := newRunner(store, base, tool).RunOnce(t.Context())
	if err != nil || res.Outcome != "skipped_paused" || tool.calls != 0 {
		t.Fatalf("res=%+v, err=%v, calls=%d", res, err, tool.calls)
	}
}

func TestRunOnceFallbackTool(t *testing.T) {
	base := epoch()
	store := memory.New(testClock{at: base})
	seedUserAndJob(t, store, "job-1")
	addOpenTask(t, store, "u1", "job-1", base)

	first := &fakeTool{name: "agy", available: true, fn: func(_ context.Context, _ string) (string, error) {
		return "", errors.New("tool failed")
	}}
	second := &fakeTool{name: "claude", available: true, fn: func(_ context.Context, _ string) (string, error) {
		return "second tool draft", nil
	}}
	res, err := newRunner(store, base, first, second).RunOnce(t.Context())
	if err != nil || res.Outcome != "finished" || res.Tool != "claude" {
		t.Fatalf("res=%+v, err=%v", res, err)
	}
	done, _ := store.ListTasks(t.Context(), tasks.Done, 10)
	if len(done) != 1 || done[0].Tool != "claude" {
		t.Fatalf("done = %+v", done)
	}
}

func TestRunOnceRefusesSecret(t *testing.T) {
	base := epoch()
	store := memory.New(testClock{at: base})
	seedUserAndJob(t, store, "job-1")
	addOpenTask(t, store, "u1", "job-1", base)

	tool := &fakeTool{name: "agy", available: true, fn: func(_ context.Context, _ string) (string, error) {
		return "leak AKIA1234567890ABCDEF", nil
	}}
	res, err := newRunner(store, base, tool).RunOnce(t.Context())
	if err != nil || res.Outcome != "failed_retry" {
		t.Fatalf("res=%+v, err=%v", res, err)
	}
	open, _ := store.ListTasks(t.Context(), tasks.Open, 10)
	if len(open) != 1 || open[0].Attempts != 1 {
		t.Fatalf("open = %+v, want 1 attempt", open)
	}
}

func TestRunOnceCutsLongAnswer(t *testing.T) {
	base := epoch()
	store := memory.New(testClock{at: base})
	seedUserAndJob(t, store, "job-1")
	addOpenTask(t, store, "u1", "job-1", base)

	line := strings.Repeat("a", 99) + "\n"
	long := strings.Repeat(line, 70)
	tool := &fakeTool{name: "agy", available: true, fn: func(_ context.Context, _ string) (string, error) {
		return long, nil
	}}
	res, err := newRunner(store, base, tool).RunOnce(t.Context())
	if err != nil || res.Outcome != "finished" {
		t.Fatalf("res=%+v, err=%v", res, err)
	}
	done, _ := store.ListTasks(t.Context(), tasks.Done, 10)
	if len(done) != 1 || len(done[0].Result) > tasks.MaxResultBytes || !strings.HasSuffix(done[0].Result, "\n(cut)") {
		t.Fatalf("result len=%d, suffix ok=%v", len(done[0].Result), strings.HasSuffix(done[0].Result, "\n(cut)"))
	}
}

func TestRunOnceThirdFailureFinishesFailed(t *testing.T) {
	base := epoch()
	store := memory.New(testClock{at: base})
	seedUserAndJob(t, store, "job-1")
	addOpenTask(t, store, "u1", "job-1", base)

	tool := &fakeTool{name: "agy", available: true, fn: func(_ context.Context, _ string) (string, error) {
		return "", errors.New("boom")
	}}
	runner := newRunner(store, base, tool)
	for i := range 2 {
		res, err := runner.RunOnce(t.Context())
		if err != nil || res.Outcome != "failed_retry" {
			t.Fatalf("attempt %d: res=%+v, err=%v", i+1, res, err)
		}
	}
	res, err := runner.RunOnce(t.Context())
	if err != nil || res.Outcome != "failed_exhausted" {
		t.Fatalf("attempt 3: res=%+v, err=%v", res, err)
	}
	done, _ := store.ListTasks(t.Context(), tasks.Done, 10)
	if len(done) != 1 || !done[0].Failed || done[0].Result != "" || done[0].Attempts != 0 {
		t.Fatalf("done = %+v", done)
	}
}

func TestRunOnceDailyLimitLeavesTaskOpen(t *testing.T) {
	base := epoch()
	store := memory.New(testClock{at: base})
	seedUserAndJob(t, store, "job-1")
	addOpenTask(t, store, "u1", "job-1", base)

	failTool := &fakeTool{name: "agy", available: true, fn: func(_ context.Context, _ string) (string, error) {
		return "", errors.New("fail")
	}}
	fallback := &fakeTool{name: "claude", available: true, fn: func(_ context.Context, _ string) (string, error) {
		return "", errors.New("fail")
	}}
	runner := newRunner(store, base, failTool, fallback)
	for range 3 {
		if _, err := runner.RunOnce(t.Context()); err != nil {
			t.Fatal(err)
		}
	}

	addJob(t, store, "job-2")
	addOpenTask(t, store, "u1", "job-2", base)
	okTool := &fakeTool{name: "agy", available: true, fn: func(_ context.Context, _ string) (string, error) {
		return "should not run", nil
	}}
	res, err := newRunner(store, base, okTool).RunOnce(t.Context())
	if err != nil || res.Outcome != "budget_exhausted" || okTool.calls != 0 {
		t.Fatalf("res=%+v, err=%v, calls=%d", res, err, okTool.calls)
	}
	open, _ := store.ListTasks(t.Context(), tasks.Open, 10)
	if len(open) != 1 || open[0].JobID != "job-2" {
		t.Fatalf("open = %+v, want job-2", open)
	}
	_, err = store.GetLease(t.Context(), "workshop")
	if err != nil && !errors.Is(err, app.ErrNotFound) {
		t.Fatalf("lease check: %v", err)
	}
}
