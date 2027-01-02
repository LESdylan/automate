package memory

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/domain/tasks"
)

var _ app.TaskStore = (*Store)(nil)

func (s *Store) AddTask(ctx context.Context, task tasks.Task) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.writable(ctx); err != nil {
		return err
	}
	if err := task.Validate(); err != nil {
		return fmt.Errorf("task: %w", err)
	}
	if task.State != tasks.Open {
		return app.ErrConflict
	}
	if old, ok := s.tasks[task.TaskID]; ok && s.clock.Now().Before(old.ExpiresAt) {
		return app.ErrConflict
	}
	task.Version = 1
	s.tasks[task.TaskID] = task
	return nil
}

func (s *Store) ListTasks(ctx context.Context, state tasks.State, limit int) ([]tasks.Task, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if state != tasks.Open && state != tasks.Done {
		return nil, fmt.Errorf("invalid task state %q", state)
	}
	if limit < 1 || limit > 100 {
		return nil, app.ErrInvalidCursor
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	now := s.clock.Now()
	var out []tasks.Task
	for _, t := range s.tasks {
		if t.State == state && now.Before(t.ExpiresAt) {
			out = append(out, t)
		}
	}
	slices.SortFunc(out, func(a, b tasks.Task) int {
		if c := a.CreatedAt.Compare(b.CreatedAt); c != 0 {
			return c
		}
		return cmp.Compare(a.TaskID, b.TaskID)
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (s *Store) SaveTask(ctx context.Context, task tasks.Task, expected int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.writable(ctx); err != nil {
		return err
	}
	if err := task.Validate(); err != nil {
		return fmt.Errorf("task: %w", err)
	}
	old, ok := s.tasks[task.TaskID]
	if !ok {
		return app.ErrNotFound
	}
	if old.State != task.State {
		return app.ErrConflict
	}
	if err := checkVersion(old.Version, expected); err != nil {
		return err
	}
	task.Version = expected + 1
	s.tasks[task.TaskID] = task
	return nil
}

func (s *Store) FinishTask(ctx context.Context, task tasks.Task, expected int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.writable(ctx); err != nil {
		return err
	}
	old, ok := s.tasks[task.TaskID]
	if !ok || old.State != tasks.Open {
		return app.ErrNotFound
	}
	if err := checkVersion(old.Version, expected); err != nil {
		return err
	}
	old.State = tasks.Done
	old.Result = task.Result
	old.Tool = task.Tool
	old.Failed = task.Failed
	old.Attempts = task.Attempts
	old.UpdatedAt = task.UpdatedAt
	old.Version = expected + 1
	if err := old.Validate(); err != nil {
		return fmt.Errorf("task: %w", err)
	}
	s.tasks[task.TaskID] = old
	return nil
}

func (s *Store) DeleteTask(ctx context.Context, task tasks.Task, expected int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.writable(ctx); err != nil {
		return err
	}
	old, ok := s.tasks[task.TaskID]
	if !ok || old.State != task.State {
		return app.ErrNotFound
	}
	if err := checkVersion(old.Version, expected); err != nil {
		return err
	}
	delete(s.tasks, task.TaskID)
	return nil
}
