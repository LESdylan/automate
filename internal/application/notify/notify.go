package notify

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"sync/atomic"
	"time"

	app "github.com/univers42/jobRadar42/internal/application"
	"github.com/univers42/jobRadar42/internal/application/tick"
	"github.com/univers42/jobRadar42/internal/domain/candidates"
	"github.com/univers42/jobRadar42/internal/infrastructure/telegram"
	rg "github.com/univers42/jobRadar42/pkg/resourcegovernor"
)

const (
	defaultMaxMessages = 10
	defaultSpacing     = time.Second
	defaultBaseBackoff = time.Minute
	defaultMaxBackoff  = time.Hour
	pageSize           = 100
)

type Deps struct {
	Outbox   app.OutboxStore
	Jobs     app.JobStore
	Matches  app.MatchStore
	Notifier app.Notifier
	Clock    app.Clock
	Sleep    func(context.Context, time.Duration) error
	Log      *slog.Logger
}

type Config struct {
	MaxMessages   int
	MessageBudget time.Duration
	Spacing       time.Duration
	BaseBackoff   time.Duration
	MaxBackoff    time.Duration
}

type Result struct {
	Sent, Failed, Retried, Uncertain int64
}

type Step struct {
	deps      Deps
	cfg       Config
	sent      atomic.Int64
	failed    atomic.Int64
	retried   atomic.Int64
	uncertain atomic.Int64
}

func New(deps Deps, cfg Config) *Step {
	if cfg.MaxMessages <= 0 {
		cfg.MaxMessages = defaultMaxMessages
	}
	if cfg.Spacing <= 0 {
		cfg.Spacing = defaultSpacing
	}
	if cfg.BaseBackoff <= 0 {
		cfg.BaseBackoff = defaultBaseBackoff
	}
	if cfg.MaxBackoff <= 0 {
		cfg.MaxBackoff = defaultMaxBackoff
	}
	if deps.Log == nil {
		deps.Log = slog.New(slog.DiscardHandler)
	}
	if deps.Sleep == nil {
		deps.Sleep = sleep
	}
	return &Step{deps: deps, cfg: cfg}
}

func sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (s *Step) Name() string { return "notify" }

func (s *Step) Control() bool { return false }

func (s *Step) Result() Result {
	return Result{
		Sent:      s.sent.Load(),
		Failed:    s.failed.Load(),
		Retried:   s.retried.Load(),
		Uncertain: s.uncertain.Load(),
	}
}

func (s *Step) Run(ctx context.Context, run *tick.Run) error {
	s.sent.Store(0)
	s.failed.Store(0)
	s.retried.Store(0)
	s.uncertain.Store(0)
	if run.Mode == rg.Critical || run.Mode == rg.Paused {
		return nil
	}
	now := s.deps.Clock.Now()
	paced := make(map[int64]time.Time)
	attempts := 0
	cursor := ""
	for attempts < s.cfg.MaxMessages {
		page, err := s.deps.Outbox.ListDue(ctx, now, pageSize, cursor)
		if err != nil {
			return fmt.Errorf("list due notifications: %w", err)
		}
		for _, item := range page.Items {
			if err := ctx.Err(); err != nil {
				return err
			}
			if attempts >= s.cfg.MaxMessages || run.Remaining() < s.cfg.MessageBudget {
				return nil
			}
			sent, err := s.deliver(ctx, run, item, now, paced)
			if err != nil {
				return err
			}
			if sent {
				attempts++
			}
		}
		if page.Cursor == "" {
			return nil
		}
		cursor = page.Cursor
	}
	return nil
}

func (s *Step) deliver(ctx context.Context, run *tick.Run, item candidates.NotificationOutbox, now time.Time, paced map[int64]time.Time) (bool, error) {
	claimed, err := s.deps.Outbox.Claim(ctx, item.DueAt, item.ID, item.Version)
	if errors.Is(err, app.ErrNotFound) || errors.Is(err, app.ErrConflict) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("claim notification %s: %w", item.ID, err)
	}
	job, err := s.deps.Jobs.GetJob(ctx, claimed.JobID)
	if err != nil {
		if errors.Is(err, app.ErrNotFound) {
			return false, s.fail(ctx, claimed, now, fmt.Errorf("job %s: %w", claimed.JobID, err))
		}
		return false, fmt.Errorf("load job %s: %w", claimed.JobID, err)
	}
	match, err := s.deps.Matches.GetMatch(ctx, claimed.UserID, claimed.MatchKey)
	if err != nil {
		if errors.Is(err, app.ErrNotFound) {
			return false, s.fail(ctx, claimed, now, fmt.Errorf("match %s: %w", claimed.MatchKey, err))
		}
		return false, fmt.Errorf("load match %s: %w", claimed.MatchKey, err)
	}
	chatID, err := s.chatID(ctx, claimed.UserID, match)
	if err != nil {
		return false, s.fail(ctx, claimed, now, err)
	}
	if last, ok := paced[chatID]; ok {
		if wait := s.cfg.Spacing - s.deps.Clock.Now().Sub(last); wait > 0 {
			if err := s.deps.Sleep(ctx, wait); err != nil {
				return false, err
			}
			if run.Remaining() < s.cfg.MessageBudget {
				return false, s.done(ctx, s.deps.Outbox.Retry(ctx, claimed.DueAt, claimed.ID, claimed.Version, now), claimed, "defer")
			}
		}
	}
	message := Render(job, match, job.CompanyName, now)
	message.ChatID = chatID
	sendErr := s.deps.Notifier.Send(ctx, message)
	run.Counters.Add(tick.Counters{Messages: 1})
	paced[chatID] = s.deps.Clock.Now()
	return true, s.settle(ctx, claimed, now, sendErr)
}

func (s *Step) settle(ctx context.Context, item candidates.NotificationOutbox, now time.Time, sendErr error) error {
	switch {
	case sendErr == nil:
		s.sent.Add(1)
		return s.done(ctx, s.deps.Outbox.Deliver(ctx, item.DueAt, item.ID, item.Version, now), item, "deliver")
	case telegram.Uncertain(sendErr):
		s.uncertain.Add(1)
		return s.done(ctx, s.deps.Outbox.MarkUncertain(ctx, item.DueAt, item.ID, item.Version), item, "mark uncertain")
	case telegram.Permanent(sendErr):
		return s.fail(ctx, item, now, sendErr)
	default:
		s.retried.Add(1)
		delay := s.backoff(item.Attempts)
		if retryAfter, ok := telegram.RetryAfter(sendErr); ok && retryAfter > delay {
			delay = retryAfter
		}
		if delay > s.cfg.MaxBackoff {
			delay = s.cfg.MaxBackoff
		}
		return s.done(ctx, s.deps.Outbox.Retry(ctx, item.DueAt, item.ID, item.Version, now.Add(delay)), item, "retry")
	}
}

func (s *Step) fail(ctx context.Context, item candidates.NotificationOutbox, now time.Time, cause error) error {
	s.failed.Add(1)
	s.deps.Log.WarnContext(ctx, "notification failed permanently", "notification_id", item.ID, "user_id", item.UserID, "job_id", item.JobID, "error", cause)
	return s.done(ctx, s.deps.Outbox.Fail(ctx, item.DueAt, item.ID, item.Version, now), item, "fail")
}

func (s *Step) done(ctx context.Context, err error, item candidates.NotificationOutbox, action string) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, app.ErrNotFound) || errors.Is(err, app.ErrConflict) {
		s.deps.Log.WarnContext(ctx, "notification outcome lost", "notification_id", item.ID, "action", action, "error", err)
		return nil
	}
	return fmt.Errorf("%s notification %s: %w", action, item.ID, err)
}

func (s *Step) backoff(attempts int64) time.Duration {
	delay := s.cfg.BaseBackoff
	for i := int64(1); i < attempts; i++ {
		if delay >= s.cfg.MaxBackoff {
			return s.cfg.MaxBackoff
		}
		delay *= 2
	}
	return min(delay, s.cfg.MaxBackoff)
}

func (s *Step) chatID(ctx context.Context, userID string, match candidates.JobMatch) (int64, error) {
	raw := ""
	if match.Notification != nil {
		raw = match.Notification.ChatID
	}
	if raw == "" {
		user, err := s.deps.Matches.GetUser(ctx, userID)
		if err != nil {
			return 0, fmt.Errorf("load user %s: %w", userID, err)
		}
		raw = user.TelegramUserID
		if user.ChatID != nil {
			raw = *user.ChatID
		}
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("chat id for user %s: %w", userID, err)
	}
	return id, nil
}
