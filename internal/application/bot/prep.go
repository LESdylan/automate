package bot

import (
	"context"
	"errors"
	"fmt"
	"slices"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/domain/tasks"
)

const (
	prepUsage   = "Usage: /prep &lt;job id&gt;"
	noDrafts    = "Drafts are not configured."
	unknownJob  = "Unknown job."
	prepQueued  = "Queued. The draft arrives here once your computer is on."
	prepAlready = "Already queued for this job."
)

func (s *Step) prep(ctx context.Context, r request) (string, error) {
	if len(r.args) != 1 {
		return prepUsage, nil
	}
	jobID := r.args[0]
	taskID, err := tasks.NewID("prep", r.user, jobID)
	if err != nil {
		return unknownJob, nil
	}
	if _, err := s.deps.Jobs.GetJob(ctx, jobID); err != nil {
		if errors.Is(err, app.ErrNotFound) {
			return unknownJob, nil
		}
		return "", fmt.Errorf("load job %s: %w", jobID, err)
	}
	open, err := s.deps.Tasks.ListTasks(ctx, tasks.Open, 100)
	if err != nil {
		return "", fmt.Errorf("list open tasks: %w", err)
	}
	if slices.ContainsFunc(open, func(t tasks.Task) bool { return t.TaskID == taskID }) {
		return prepAlready, nil
	}
	if len(open) >= tasks.MaxOpen {
		return fmt.Sprintf("Too many drafts are waiting (%d). Try again after one is delivered.", tasks.MaxOpen), nil
	}
	now := s.deps.Clock.Now()
	task := tasks.Task{
		TaskID:    taskID,
		Recipe:    "prep",
		UserID:    r.user,
		JobID:     jobID,
		State:     tasks.Open,
		CreatedAt: now,
		UpdatedAt: now,
		ExpiresAt: now.Add(tasks.Lifetime),
	}
	if err := s.deps.Tasks.AddTask(ctx, task); err != nil {
		if errors.Is(err, app.ErrConflict) {
			return prepAlready, nil
		}
		return "", fmt.Errorf("add task %s: %w", taskID, err)
	}
	return prepQueued, nil
}
