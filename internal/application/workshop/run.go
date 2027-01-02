package workshop

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/domain/candidates"
	"github.com/LESdylan/automate/internal/domain/tasks"
)

const (
	defaultMaxRunsPerDay = 5
	defaultLeaseName     = "workshop"
	defaultLeaseTTL      = 15 * time.Minute
	defaultRunTimeout    = 12 * time.Minute
	maxRunAttempts       = 3
	prepRecipe           = "prep"
)

type Tool interface {
	Name() string
	Available() bool
	Run(ctx context.Context, prompt string) (string, error)
}

type Config struct {
	PrimaryUser   string
	MaxRunsPerDay int
	LeaseName     string
	LeaseTTL      time.Duration
	RunTimeout    time.Duration
}

type Deps struct {
	State   app.StateStore
	Tasks   app.TaskStore
	Jobs    app.JobStore
	Matches app.MatchStore
	Tools   []Tool
	Clock   app.Clock
	Log     *slog.Logger
}

type RunResult struct {
	TaskID  string
	Tool    string
	Outcome string
}

type Runner struct {
	cfg  Config
	deps Deps
}

func NewRunner(cfg Config, deps Deps) *Runner {
	if cfg.MaxRunsPerDay <= 0 {
		cfg.MaxRunsPerDay = defaultMaxRunsPerDay
	}
	if cfg.LeaseName == "" {
		cfg.LeaseName = defaultLeaseName
	}
	if cfg.LeaseTTL <= 0 {
		cfg.LeaseTTL = defaultLeaseTTL
	}
	if cfg.RunTimeout <= 0 {
		cfg.RunTimeout = defaultRunTimeout
	}
	if deps.Log == nil {
		deps.Log = slog.New(slog.DiscardHandler)
	}
	return &Runner{cfg: cfg, deps: deps}
}

func (r *Runner) RunOnce(ctx context.Context) (RunResult, error) {
	state, err := r.deps.State.GetState(ctx)
	if err != nil && !errors.Is(err, app.ErrNotFound) {
		return RunResult{Outcome: "error"}, fmt.Errorf("read system state: %w", err)
	}
	if err == nil && state.Paused {
		return RunResult{Outcome: "skipped_paused"}, nil
	}
	open, err := r.deps.Tasks.ListTasks(ctx, tasks.Open, tasks.MaxOpen)
	if err != nil {
		return RunResult{Outcome: "error"}, fmt.Errorf("list open tasks: %w", err)
	}
	if len(open) == 0 {
		return RunResult{Outcome: "idle"}, nil
	}
	return r.processTask(ctx, open[0])
}

func (r *Runner) processTask(ctx context.Context, task tasks.Task) (result RunResult, err error) {
	now := r.now()
	lease, err := r.deps.State.AcquireLease(ctx, r.cfg.LeaseName, rand.Text(), r.cfg.LeaseTTL, now)
	if errors.Is(err, app.ErrConflict) {
		return RunResult{TaskID: task.TaskID, Outcome: "skipped_overlap"}, nil
	}
	if err != nil {
		return RunResult{TaskID: task.TaskID, Outcome: "error"}, fmt.Errorf("acquire workshop lease: %w", err)
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer stop()
		if releaseErr := r.deps.State.ReleaseLease(cleanup, lease); releaseErr != nil {
			err = errors.Join(err, fmt.Errorf("release workshop lease: %w", releaseErr))
		}
	}()
	fenced := app.WithLease(ctx, lease)
	if task.UserID != r.cfg.PrimaryUser || task.Recipe != prepRecipe {
		if failErr := r.failTask(fenced, task, now); failErr != nil {
			return RunResult{TaskID: task.TaskID, Outcome: "error"}, failErr
		}
		return RunResult{TaskID: task.TaskID, Outcome: "failed_invalid_task"}, nil
	}
	job, err := r.deps.Jobs.GetJob(fenced, task.JobID)
	if errors.Is(err, app.ErrNotFound) {
		if failErr := r.failTask(fenced, task, now); failErr != nil {
			return RunResult{TaskID: task.TaskID, Outcome: "error"}, failErr
		}
		return RunResult{TaskID: task.TaskID, Outcome: "failed_missing_job"}, nil
	}
	if err != nil {
		return RunResult{TaskID: task.TaskID, Outcome: "error"}, fmt.Errorf("load job %s: %w", task.JobID, err)
	}
	profile, prefs, err := r.loadCandidate(fenced, task.UserID)
	if err != nil {
		return RunResult{TaskID: task.TaskID, Outcome: "error"}, err
	}
	prompt := BuildPrompt(job, profile, prefs)
	return r.runTools(fenced, task, prompt)
}

func (r *Runner) runTools(ctx context.Context, task tasks.Task, prompt string) (RunResult, error) {
	toolCtx, cancel := context.WithTimeout(ctx, r.cfg.RunTimeout)
	defer cancel()
	budget := dailyBudget{state: r.deps.State}
	tried := false
	for _, tool := range r.deps.Tools {
		if !tool.Available() {
			continue
		}
		ok, err := budget.reserve(ctx, r.now(), r.cfg.MaxRunsPerDay)
		if err != nil {
			return RunResult{TaskID: task.TaskID, Outcome: "error"}, err
		}
		if !ok {
			if !tried {
				return RunResult{TaskID: task.TaskID, Outcome: "budget_exhausted"}, nil
			}
			break
		}
		tried = true
		answer, runErr := tool.Run(toolCtx, prompt)
		if runErr == nil && validAnswer(answer) {
			return r.finishSuccess(ctx, task, tool.Name(), answer)
		}
	}
	return r.recordFailure(ctx, task)
}

func (r *Runner) finishSuccess(ctx context.Context, task tasks.Task, toolName, answer string) (RunResult, error) {
	task.Result = cutResult(answer, tasks.MaxResultBytes)
	task.Tool = toolName
	task.Failed = false
	task.Attempts = 0
	task.UpdatedAt = r.now()
	if err := r.deps.Tasks.FinishTask(ctx, task, task.Version); err != nil {
		return RunResult{TaskID: task.TaskID, Tool: toolName, Outcome: "error"}, fmt.Errorf("finish task %s: %w", task.TaskID, err)
	}
	return RunResult{TaskID: task.TaskID, Tool: toolName, Outcome: "finished"}, nil
}

func (r *Runner) recordFailure(ctx context.Context, task tasks.Task) (RunResult, error) {
	now := r.now()
	task.Attempts++
	task.UpdatedAt = now
	if task.Attempts >= maxRunAttempts {
		if err := r.failTask(ctx, task, now); err != nil {
			return RunResult{TaskID: task.TaskID, Outcome: "error"}, err
		}
		return RunResult{TaskID: task.TaskID, Outcome: "failed_exhausted"}, nil
	}
	if err := r.deps.Tasks.SaveTask(ctx, task, task.Version); err != nil {
		return RunResult{TaskID: task.TaskID, Outcome: "error"}, fmt.Errorf("save task %s: %w", task.TaskID, err)
	}
	return RunResult{TaskID: task.TaskID, Outcome: "failed_retry"}, nil
}

func (r *Runner) failTask(ctx context.Context, task tasks.Task, now time.Time) error {
	task.Failed = true
	task.Result = ""
	task.Attempts = 0
	task.UpdatedAt = now
	if err := r.deps.Tasks.FinishTask(ctx, task, task.Version); err != nil {
		return fmt.Errorf("fail task %s: %w", task.TaskID, err)
	}
	return nil
}

func (r *Runner) loadCandidate(ctx context.Context, userID string) (candidates.CandidateProfile, candidates.UserPreferences, error) {
	profile, err := r.deps.Matches.GetProfile(ctx, userID)
	if err != nil && !errors.Is(err, app.ErrNotFound) {
		return candidates.CandidateProfile{}, candidates.UserPreferences{}, fmt.Errorf("load profile %s: %w", userID, err)
	}
	prefs, err := r.deps.Matches.GetPreferences(ctx, userID)
	if err != nil && !errors.Is(err, app.ErrNotFound) {
		return candidates.CandidateProfile{}, candidates.UserPreferences{}, fmt.Errorf("load preferences %s: %w", userID, err)
	}
	return profile, prefs, nil
}

func (r *Runner) now() time.Time {
	if r.deps.Clock != nil {
		return r.deps.Clock.Now()
	}
	return time.Now().UTC()
}

func validAnswer(s string) bool {
	if strings.TrimSpace(s) == "" {
		return false
	}
	if !utf8.ValidString(s) {
		return false
	}
	return !ContainsSecret(s)
}

func cutResult(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	limit := maxBytes - len(cutSuffix)
	if nl := strings.LastIndexByte(s[:limit+1], '\n'); nl > 0 {
		return s[:nl] + cutSuffix
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + cutSuffix
}
