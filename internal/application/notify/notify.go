package notify

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"sync/atomic"
	"time"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/application/tick"
	"github.com/LESdylan/automate/internal/domain/candidates"
	"github.com/LESdylan/automate/internal/domain/jobs"
	"github.com/LESdylan/automate/internal/infrastructure/telegram"
	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
)

const (
	defaultMaxMessages  = 10
	defaultSpacing      = time.Second
	defaultBaseBackoff  = time.Minute
	defaultMaxBackoff   = time.Hour
	defaultPhotoTimeout = 2 * time.Second
	pageSize            = 100
)

type Deps struct {
	Outbox      app.OutboxStore
	Jobs        app.JobStore
	Matches     app.MatchStore
	State       app.StateStore
	Notifier    app.Notifier
	PlacePhotos app.PlacePhotos
	Clock       app.Clock
	Sleep       func(context.Context, time.Duration) error
	Log         *slog.Logger
}

type Config struct {
	MaxMessages   int
	MessageBudget time.Duration
	Spacing       time.Duration
	BaseBackoff   time.Duration
	MaxBackoff    time.Duration
	PhotoTimeout  time.Duration
	DailyLimit    int
	UserIDs       []string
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
	if cfg.PhotoTimeout <= 0 {
		cfg.PhotoTimeout = defaultPhotoTimeout
	}
	cfg.UserIDs = slices.Clone(cfg.UserIDs)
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
	if s.cfg.DailyLimit > 0 && s.deps.State == nil {
		return errors.New("a daily notification limit needs a state store")
	}
	if run.Remaining() < s.cfg.MessageBudget {
		return nil
	}
	now := s.deps.Clock.Now()
	order, err := s.collect(ctx, now)
	if err != nil || len(order) == 0 {
		return err
	}
	turn, err := s.loadRotation(ctx)
	if err != nil {
		return err
	}
	last, err := s.serve(ctx, run, startAfter(order, turn.last), now)
	return errors.Join(err, s.saveRotation(ctx, turn, last))
}

func (s *Step) serve(ctx context.Context, run *tick.Run, order []*recipient, now time.Time) (string, error) {
	paced := make(map[int64]time.Time)
	attempts, last := 0, ""
	for {
		waiting, done, err := s.serveRound(ctx, run, order, now, paced, &attempts, &last)
		if err != nil || done || !waiting {
			return last, err
		}
	}
}

func (s *Step) serveRound(ctx context.Context, run *tick.Run, order []*recipient, now time.Time, paced map[int64]time.Time, attempts *int, last *string) (bool, bool, error) {
	waiting := false
	for _, r := range order {
		w, done, err := s.serveRecipient(ctx, run, r, now, paced, attempts, last)
		if w {
			waiting = true
		}
		if err != nil || done {
			return false, true, err
		}
	}
	return waiting, false, nil
}

func (s *Step) serveRecipient(ctx context.Context, run *tick.Run, r *recipient, now time.Time, paced map[int64]time.Time, attempts *int, last *string) (bool, bool, error) {
	waiting := false
	for len(r.queue) > 0 && !r.blocked {
		if err := ctx.Err(); err != nil {
			return waiting, true, err
		}
		if *attempts >= s.cfg.MaxMessages || run.Remaining() < s.cfg.MessageBudget {
			return waiting, true, nil
		}
		item := r.queue[0]
		r.queue = r.queue[1:]
		waiting = true
		sent, err := s.deliver(ctx, run, r, item, now, paced)
		if sent {
			*attempts++
			*last = r.userID
		}
		if err != nil {
			return waiting, true, err
		}
		if sent {
			break
		}
	}
	return waiting, false, nil
}

func (s *Step) deliver(ctx context.Context, run *tick.Run, r *recipient, item candidates.NotificationOutbox, now time.Time, paced map[int64]time.Time) (bool, error) {
	claimed, err := s.deps.Outbox.Claim(ctx, item.DueAt, item.ID, item.Version)
	if errors.Is(err, app.ErrNotFound) || errors.Is(err, app.ErrConflict) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("claim notification %s: %w", item.ID, err)
	}
	job, match, chatID, ok, err := s.loadDeliveryTarget(ctx, claimed, now)
	if err != nil || !ok {
		return false, err
	}
	deferred, err := s.paceChat(ctx, run, chatID, claimed, now, paced)
	if err != nil || deferred {
		return false, err
	}
	var photo *app.PlacePhoto
	if s.deps.PlacePhotos != nil {
		if place := Place(job); place != "" {
			photoCtx, cancel := context.WithTimeout(ctx, s.cfg.PhotoTimeout)
			p, ok := s.deps.PlacePhotos.Photo(photoCtx, place)
			cancel()
			if ok {
				photo = &p
			}
		}
	}
	message := RenderWithPhoto(job, match, job.CompanyName, now, photo)
	message.ChatID = chatID
	sendErr := s.deps.Notifier.Send(ctx, message)
	run.Counters.Add(tick.Counters{Messages: 1})
	paced[chatID] = s.deps.Clock.Now()
	err = s.settle(ctx, claimed, now, sendErr)
	if sendErr == nil || telegram.Uncertain(sendErr) {
		err = errors.Join(err, s.countSent(ctx, r))
	}
	return true, err
}

func (s *Step) loadDeliveryTarget(ctx context.Context, claimed candidates.NotificationOutbox, now time.Time) (jobs.Job, candidates.JobMatch, int64, bool, error) {
	job, err := s.deps.Jobs.GetJob(ctx, claimed.JobID)
	if err != nil {
		if errors.Is(err, app.ErrNotFound) {
			return jobs.Job{}, candidates.JobMatch{}, 0, false, s.fail(ctx, claimed, now, fmt.Errorf("job %s: %w", claimed.JobID, err))
		}
		return jobs.Job{}, candidates.JobMatch{}, 0, false, fmt.Errorf("load job %s: %w", claimed.JobID, err)
	}
	if job.Status != jobs.Active {
		return jobs.Job{}, candidates.JobMatch{}, 0, false, s.fail(ctx, claimed, now, fmt.Errorf("job %s is %s", claimed.JobID, job.Status))
	}
	match, err := s.deps.Matches.GetMatch(ctx, claimed.UserID, claimed.MatchKey)
	if err != nil {
		if errors.Is(err, app.ErrNotFound) {
			return jobs.Job{}, candidates.JobMatch{}, 0, false, s.fail(ctx, claimed, now, fmt.Errorf("match %s: %w", claimed.MatchKey, err))
		}
		return jobs.Job{}, candidates.JobMatch{}, 0, false, fmt.Errorf("load match %s: %w", claimed.MatchKey, err)
	}
	chatID, err := s.chatID(ctx, claimed.UserID, match)
	if err != nil {
		return jobs.Job{}, candidates.JobMatch{}, 0, false, s.fail(ctx, claimed, now, err)
	}
	return job, match, chatID, true, nil
}

func (s *Step) paceChat(ctx context.Context, run *tick.Run, chatID int64, claimed candidates.NotificationOutbox, now time.Time, paced map[int64]time.Time) (bool, error) {
	last, ok := paced[chatID]
	if !ok {
		return false, nil
	}
	wait := s.cfg.Spacing - s.deps.Clock.Now().Sub(last)
	if wait <= 0 {
		return false, nil
	}
	if err := s.deps.Sleep(ctx, wait); err != nil {
		return false, err
	}
	if run.Remaining() < s.cfg.MessageBudget {
		return true, s.done(ctx, s.deps.Outbox.Retry(ctx, claimed.DueAt, claimed.ID, claimed.Version, now), claimed, "defer")
	}
	return false, nil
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
