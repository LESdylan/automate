package bot

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/domain/tasks"
)

const (
	prepUsage   = "Usage: /prep &lt;job id&gt;"
	noDrafts    = "Drafts are not configured."
	unknownJob  = "Unknown job."
	prepQueued  = "Queued. The draft arrives here once your computer is on."
	prepAlready = "Already queued for this job."
	draftHint   = "Draft buttons queue an application draft for that job."

	draftButtonsPerRow = 5
)

func (s *Step) prep(ctx context.Context, r request) (string, error) {
	if len(r.args) != 1 {
		return prepUsage, nil
	}
	return s.queuePrep(ctx, r.user, r.args[0])
}

func (s *Step) prepButton(ctx context.Context, userID, jobID, _ string, _ app.Update) (string, error) {
	if s.deps.Tasks == nil {
		return noDrafts, nil
	}
	return s.queuePrep(ctx, userID, jobID)
}

func (s *Step) draftButtons(r request, listed []openMatch) [][]app.Button {
	if r.keyboard == nil || s.deps.Tasks == nil || !s.isAdmin(r.update) {
		return nil
	}
	var row []app.Button
	for i, item := range listed {
		if data := "prep:" + item.job.JobID; len(data) <= maxCallbackBytes {
			row = append(row, app.Button{Text: "Draft " + strconv.Itoa(i+1), Data: data})
		}
	}
	return slices.Collect(slices.Chunk(row, draftButtonsPerRow))
}

func (s *Step) queuePrep(ctx context.Context, userID, jobID string) (string, error) {
	taskID, err := tasks.NewID("prep", userID, jobID)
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
		UserID:    userID,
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
