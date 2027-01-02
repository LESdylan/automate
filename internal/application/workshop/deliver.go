package workshop

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"unicode/utf8"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/application/notify"
	"github.com/LESdylan/automate/internal/application/tick"
	"github.com/LESdylan/automate/internal/domain/jobs"
	"github.com/LESdylan/automate/internal/domain/tasks"
	"github.com/LESdylan/automate/internal/infrastructure/telegram"
	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
)

const (
	deliverStepName     = "workshop"
	maxDeliverBatch     = 5
	maxDeliveryAttempts = 5
	maxMessageParts     = 3
	maxPartChars        = 3900
	cutSuffix           = "\n(cut)"
)

type DeliverDeps struct {
	Tasks    app.TaskStore
	Jobs     app.JobStore
	Matches  app.MatchStore
	Notifier app.Notifier
	Clock    app.Clock
	Log      *slog.Logger
}

type DeliverStep struct {
	deps DeliverDeps
}

func NewDeliver(deps DeliverDeps) *DeliverStep {
	if deps.Log == nil {
		deps.Log = slog.New(slog.DiscardHandler)
	}
	return &DeliverStep{deps: deps}
}

func (s *DeliverStep) Name() string { return deliverStepName }

func (s *DeliverStep) Control() bool { return false }

func (s *DeliverStep) Run(ctx context.Context, run *tick.Run) error {
	if run != nil && (run.Mode == rg.Critical || run.Mode == rg.Paused) {
		return nil
	}
	list, err := s.deps.Tasks.ListTasks(ctx, tasks.Done, maxDeliverBatch)
	if err != nil {
		s.deps.Log.WarnContext(ctx, "list finished tasks", "error", err)
		return nil
	}
	if len(list) == 0 {
		return nil
	}
	for _, task := range list {
		s.deliverTask(ctx, run, task)
	}
	return nil
}

func (s *DeliverStep) deliverTask(ctx context.Context, run *tick.Run, task tasks.Task) {
	if task.Attempts >= maxDeliveryAttempts {
		if err := s.deps.Tasks.DeleteTask(ctx, task, task.Version); err != nil {
			s.deps.Log.WarnContext(ctx, "delete exhausted task", "task_id", task.TaskID, "error", err)
		}
		return
	}
	chatID, err := s.resolveChatID(ctx, task.UserID)
	if err != nil {
		s.deps.Log.WarnContext(ctx, "resolve task recipient", "task_id", task.TaskID, "error", err)
		return
	}
	task.Attempts++
	task, ok := s.saveTask(ctx, task, "record task attempt")
	if !ok {
		return
	}
	parts, err := s.formatParts(ctx, task)
	if err != nil {
		s.deps.Log.WarnContext(ctx, "format task message", "task_id", task.TaskID, "error", err)
		return
	}
	task, sentAll := s.sendParts(ctx, run, chatID, task, parts)
	if !sentAll {
		return
	}
	if err := s.deps.Tasks.DeleteTask(ctx, task, task.Version); err != nil {
		s.deps.Log.WarnContext(ctx, "delete delivered task", "task_id", task.TaskID, "error", err)
	}
}

func (s *DeliverStep) saveTask(ctx context.Context, task tasks.Task, action string) (tasks.Task, bool) {
	expected := task.Version
	if s.deps.Clock != nil {
		task.UpdatedAt = s.deps.Clock.Now()
	}
	if err := s.deps.Tasks.SaveTask(ctx, task, expected); err != nil {
		s.deps.Log.WarnContext(ctx, action, "task_id", task.TaskID, "error", err)
		return task, false
	}
	task.Version = expected + 1
	return task, true
}

func (s *DeliverStep) sendParts(ctx context.Context, run *tick.Run, chatID int64, task tasks.Task, parts []string) (tasks.Task, bool) {
	for i := int(task.PartsSent); i < len(parts); i++ {
		if err := s.deps.Notifier.Send(ctx, app.Message{ChatID: chatID, Text: parts[i]}); err != nil {
			s.deps.Log.WarnContext(ctx, "send task part", "task_id", task.TaskID, "part", i+1, "error", err)
			return task, false
		}
		if run != nil {
			run.Counters.Add(tick.Counters{Messages: 1})
		}
		task.PartsSent++
		var ok bool
		task, ok = s.saveTask(ctx, task, "record task part")
		if !ok {
			return task, false
		}
	}
	return task, true
}

func (s *DeliverStep) resolveChatID(ctx context.Context, userID string) (int64, error) {
	user, err := s.deps.Matches.GetUser(ctx, userID)
	if err != nil {
		return 0, fmt.Errorf("load user %s: %w", userID, err)
	}
	raw := user.TelegramUserID
	if user.ChatID != nil {
		raw = *user.ChatID
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("chat id for user %s: %w", userID, err)
	}
	return id, nil
}

func (s *DeliverStep) formatParts(ctx context.Context, task tasks.Task) ([]string, error) {
	job, hasJob, err := s.loadJob(ctx, task.JobID)
	if err != nil {
		return nil, err
	}
	if task.Failed {
		title := telegram.Escape(task.JobID)
		if hasJob && job.Title != nil && *job.Title != "" {
			title = telegram.Escape(*job.Title)
		}
		return []string{
			fmt.Sprintf("The draft for %s could not be written. Send /prep %s to try again.", title, telegram.Escape(task.JobID)),
		}, nil
	}
	header := formatHeader(task.JobID, job, hasJob)
	body := telegram.Escape(task.Result)
	if body == "" {
		return []string{header}, nil
	}
	return splitDraft(header, body), nil
}

func (s *DeliverStep) loadJob(ctx context.Context, jobID string) (jobs.Job, bool, error) {
	job, err := s.deps.Jobs.GetJob(ctx, jobID)
	if errors.Is(err, app.ErrNotFound) {
		return jobs.Job{}, false, nil
	}
	if err != nil {
		return jobs.Job{}, false, fmt.Errorf("load job %s: %w", jobID, err)
	}
	return job, true, nil
}

func formatHeader(jobID string, job jobs.Job, hasJob bool) string {
	if !hasJob {
		return "Draft for " + telegram.Escape(jobID)
	}
	title := "untitled"
	if job.Title != nil && *job.Title != "" {
		title = *job.Title
	}
	shown := telegram.Escape(title)
	if target := notify.ApplyURL(job); target != "" {
		shown = telegram.Link(target, title)
	}
	return "Draft for " + shown + " - " + telegram.Escape(job.CompanyName)
}

func splitDraft(header, body string) []string {
	rest := header + "\n\n" + body
	minFirstCut := len(header) + 2
	var parts []string
	for len(parts) < maxMessageParts {
		if len(rest) <= maxPartChars {
			parts = append(parts, rest)
			return parts
		}
		if len(parts) == maxMessageParts-1 {
			limit := maxPartChars - len(cutSuffix)
			cut := chooseCut(rest, limit, 0)
			parts = append(parts, strings.TrimRight(rest[:cut], "\n")+cutSuffix)
			return parts
		}
		minCut := 0
		if len(parts) == 0 && minFirstCut < maxPartChars {
			minCut = minFirstCut
		}
		cut := chooseCut(rest, maxPartChars, minCut)
		parts = append(parts, rest[:cut])
		if cut < len(rest) && rest[cut] == '\n' {
			rest = rest[cut+1:]
		} else {
			rest = rest[cut:]
		}
	}
	return parts
}

func chooseCut(s string, limit, minCut int) int {
	if limit >= len(s) {
		return len(s)
	}
	if nl := strings.LastIndexByte(s[:limit+1], '\n'); nl > minCut {
		return nl
	}
	cut := limit
	for cut > minCut && !utf8.RuneStart(s[cut]) {
		cut--
	}
	if amp := safeEntityBoundary(s[:cut]); amp > minCut {
		cut = amp
	}
	if cut <= minCut && minCut > 0 {
		return minCut
	}
	return cut
}

func safeEntityBoundary(prefix string) int {
	for i := len(prefix) - 1; i >= 0 && len(prefix)-i <= 10; i-- {
		switch prefix[i] {
		case ';':
			return len(prefix)
		case '&':
			return i
		}
	}
	return len(prefix)
}
