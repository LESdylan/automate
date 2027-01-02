package contracts

import (
	"strings"
	"testing"
	"time"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/domain/tasks"
)

func makeTask(t *testing.T, recipe, userID, jobID string, createdAt, expiresAt time.Time) tasks.Task {
	t.Helper()
	id, err := tasks.NewID(recipe, userID, jobID)
	check(t, err, nil)
	return tasks.Task{
		TaskID:    id,
		Recipe:    recipe,
		UserID:    userID,
		JobID:     jobID,
		State:     tasks.Open,
		CreatedAt: createdAt,
		UpdatedAt: createdAt,
		ExpiresAt: expiresAt,
	}
}

func RunTaskStore(t *testing.T, newStore func(*testing.T) app.TaskStore) {
	t.Run("add and conflict", func(t *testing.T) {
		ctx, s := t.Context(), newStore(t)
		now := Now()
		task := makeTask(t, "cover", "u1", "j1", now, now.Add(tasks.Lifetime))
		check(t, s.AddTask(ctx, task), nil)
		check(t, s.AddTask(ctx, task), app.ErrConflict)

		list, err := s.ListTasks(ctx, tasks.Open, 10)
		check(t, err, nil)
		equal(t, len(list), 1)
		task.Version = 1
		equal(t, list[0], task)

		done := task
		done.Result = "draft"
		done.Tool = "codex"
		done.Attempts = 1
		done.UpdatedAt = now.Add(time.Second)
		check(t, s.FinishTask(ctx, done, 1), nil)
		check(t, s.AddTask(ctx, makeTask(t, "cover", "u1", "j1", now, now.Add(tasks.Lifetime))), app.ErrConflict)
	})

	t.Run("order limit and states", func(t *testing.T) {
		ctx, s := t.Context(), newStore(t)
		now := Now()
		exp := now.Add(tasks.Lifetime)
		t1 := makeTask(t, "cover", "u1", "b", now.Add(time.Second), exp)
		t2 := makeTask(t, "cover", "u1", "a", now.Add(time.Second), exp)
		t3 := makeTask(t, "cover", "u1", "c", now, exp)
		t4 := makeTask(t, "cover", "u1", "d", now.Add(2*time.Second), exp)
		for _, item := range []tasks.Task{t1, t2, t3, t4} {
			check(t, s.AddTask(ctx, item), nil)
		}
		done := t4
		done.Result = "done"
		done.UpdatedAt = now.Add(3 * time.Second)
		check(t, s.FinishTask(ctx, done, 1), nil)

		openAll, err := s.ListTasks(ctx, tasks.Open, 10)
		check(t, err, nil)
		equal(t, len(openAll), 3)
		equal(t, []string{openAll[0].JobID, openAll[1].JobID, openAll[2].JobID}, []string{"c", "a", "b"})

		openLimited, err := s.ListTasks(ctx, tasks.Open, 2)
		check(t, err, nil)
		equal(t, len(openLimited), 2)
		equal(t, []string{openLimited[0].JobID, openLimited[1].JobID}, []string{"c", "a"})

		doneList, err := s.ListTasks(ctx, tasks.Done, 10)
		check(t, err, nil)
		equal(t, len(doneList), 1)
		equal(t, doneList[0].JobID, "d")
	})

	t.Run("save", func(t *testing.T) {
		ctx, s := t.Context(), newStore(t)
		now := Now()
		task := makeTask(t, "cover", "u1", "j1", now, now.Add(tasks.Lifetime))
		check(t, s.SaveTask(ctx, task, 1), app.ErrNotFound)

		check(t, s.AddTask(ctx, task), nil)
		task.Attempts = 1
		task.UpdatedAt = now.Add(time.Second)
		check(t, s.SaveTask(ctx, task, 2), app.ErrConflict)
		check(t, s.SaveTask(ctx, task, 1), nil)

		list, err := s.ListTasks(ctx, tasks.Open, 10)
		check(t, err, nil)
		equal(t, len(list), 1)
		equal(t, list[0].Version, int64(2))
		equal(t, list[0].Attempts, int64(1))
	})

	t.Run("finish", func(t *testing.T) {
		ctx, s := t.Context(), newStore(t)
		now := Now()
		task := makeTask(t, "cover", "u1", "j1", now, now.Add(tasks.Lifetime))
		check(t, s.AddTask(ctx, task), nil)

		done := task
		done.Result = "final draft"
		done.Tool = "claude"
		done.Attempts = 2
		done.UpdatedAt = now.Add(time.Second)

		check(t, s.FinishTask(ctx, done, 2), app.ErrConflict)
		openList, err := s.ListTasks(ctx, tasks.Open, 10)
		check(t, err, nil)
		equal(t, len(openList), 1)
		equal(t, openList[0].Version, int64(1))

		check(t, s.FinishTask(ctx, done, 1), nil)
		check(t, s.FinishTask(ctx, done, 1), app.ErrNotFound)

		openList, err = s.ListTasks(ctx, tasks.Open, 10)
		check(t, err, nil)
		equal(t, len(openList), 0)

		doneList, err := s.ListTasks(ctx, tasks.Done, 10)
		check(t, err, nil)
		equal(t, len(doneList), 1)
		done.State = tasks.Done
		done.Version = 2
		equal(t, doneList[0], done)
	})

	t.Run("delete", func(t *testing.T) {
		ctx, s := t.Context(), newStore(t)
		now := Now()
		task := makeTask(t, "cover", "u1", "j1", now, now.Add(tasks.Lifetime))
		check(t, s.DeleteTask(ctx, task, 1), app.ErrNotFound)

		check(t, s.AddTask(ctx, task), nil)
		check(t, s.DeleteTask(ctx, task, 2), app.ErrConflict)
		check(t, s.DeleteTask(ctx, task, 1), nil)
		check(t, s.DeleteTask(ctx, task, 1), app.ErrNotFound)

		check(t, s.AddTask(ctx, task), nil)
		list, err := s.ListTasks(ctx, tasks.Open, 10)
		check(t, err, nil)
		equal(t, len(list), 1)
		equal(t, list[0].Version, int64(1))
	})

	t.Run("expiry", func(t *testing.T) {
		ctx, s := t.Context(), newStore(t)
		now := Now()
		expiredOpen := makeTask(t, "cover", "u1", "exp-open", now.Add(-2*time.Hour), now.Add(-time.Second))
		check(t, s.AddTask(ctx, expiredOpen), nil)

		expiredDone := makeTask(t, "cover", "u1", "exp-done", now.Add(-2*time.Hour), now.Add(-time.Second))
		check(t, s.AddTask(ctx, expiredDone), nil)
		expiredDone.Result = "old"
		expiredDone.UpdatedAt = now.Add(-time.Hour)
		check(t, s.FinishTask(ctx, expiredDone, 1), nil)

		openList, err := s.ListTasks(ctx, tasks.Open, 10)
		check(t, err, nil)
		equal(t, len(openList), 0)

		doneList, err := s.ListTasks(ctx, tasks.Done, 10)
		check(t, err, nil)
		equal(t, len(doneList), 0)

		freshOpen := makeTask(t, "cover", "u1", "exp-open", now, now.Add(tasks.Lifetime))
		check(t, s.AddTask(ctx, freshOpen), nil)
		freshDone := makeTask(t, "cover", "u1", "exp-done", now, now.Add(tasks.Lifetime))
		check(t, s.AddTask(ctx, freshDone), nil)

		openList, err = s.ListTasks(ctx, tasks.Open, 10)
		check(t, err, nil)
		equal(t, len(openList), 2)
	})

	t.Run("max result bytes", func(t *testing.T) {
		ctx, s := t.Context(), newStore(t)
		now := Now()
		task := makeTask(t, "cover", "u1", "j1", now, now.Add(tasks.Lifetime))
		check(t, s.AddTask(ctx, task), nil)

		tooBig := task
		tooBig.Result = strings.Repeat("a", tasks.MaxResultBytes+1)
		tooBig.UpdatedAt = now.Add(time.Second)
		if err := s.FinishTask(ctx, tooBig, 1); err == nil {
			t.Fatal("FinishTask accepted result exceeding MaxResultBytes")
		}
	})
}
