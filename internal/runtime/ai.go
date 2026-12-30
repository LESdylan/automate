package runtime

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/application/discovery"
	"github.com/LESdylan/automate/internal/application/enrichment"
	"github.com/LESdylan/automate/internal/application/tick"
	"github.com/LESdylan/automate/internal/config"
	"github.com/LESdylan/automate/internal/domain/candidates"
	"github.com/LESdylan/automate/internal/domain/jobs"
	"github.com/LESdylan/automate/internal/domain/matching"
	"github.com/LESdylan/automate/internal/infrastructure/ollama"
	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
)

const (
	aiMargin      = time.Second
	aiPageSize    = 100
	aiScanLimit   = 200
	aiMaxPages    = 100
	aiAnalysisLog = "ai analysis"
)

type aiStep struct {
	matches    app.MatchStore
	jobs       app.JobStore
	outbox     app.OutboxStore
	events     app.EventStore
	cache      *enrichment.Cache
	store      enrichment.Store
	budget     *enrichment.Budget
	cfg        enrichment.Config
	model      string
	users      []string
	threshold  int
	timeout    time.Duration
	clock      app.Clock
	log        *slog.Logger
	dispatched atomic.Int64
}

func aiEnrichmentConfig(c config.Config) enrichment.Config {
	cfg := enrichment.DefaultConfig()
	cfg.Enabled = c.AI.Enabled
	cfg.MinUnknown = c.AI.MinUnknown
	cfg.HighValueScore = c.AI.HighValueScore
	cfg.MinConfidence = c.AI.MinConfidence
	cfg.MaxPerTick = c.AI.MaxPerTick
	cfg.MaxPerDay = c.AI.MaxPerDay
	cfg.Matching.NotifyThreshold = c.Discovery.NotifyThreshold
	return cfg
}

func buildAI(c config.Config, s storage, log *slog.Logger) (*aiStep, error) {
	if !c.AI.Enabled {
		return nil, nil
	}
	timeout, err := c.AI.Every()
	if err != nil {
		return nil, err
	}
	client, err := ollama.New(ollama.Config{BaseURL: c.AI.BaseURL, Model: c.AI.Model, Timeout: timeout, AllowRemote: c.AI.AllowRemote})
	if err != nil {
		return nil, fmt.Errorf("ai analyzer: %w", err)
	}
	cfg := aiEnrichmentConfig(c)
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("ai config: %w", err)
	}
	store := enrichment.NewMemoryStore()
	return &aiStep{
		matches:   s.matches,
		jobs:      s.jobs,
		outbox:    s.outbox,
		events:    s.events,
		cache:     enrichment.NewCache(client, store, c.AI.Model),
		store:     store,
		budget:    enrichment.NewBudget(cfg),
		cfg:       cfg,
		model:     c.AI.Model,
		users:     slices.Clone(c.Discovery.UserIDs),
		threshold: c.Discovery.NotifyThreshold,
		timeout:   timeout,
		clock:     clock{},
		log:       log,
	}, nil
}

func (s *aiStep) Name() string { return "ai" }

func (s *aiStep) Control() bool { return false }

func (s *aiStep) Run(ctx context.Context, run *tick.Run) error {
	s.budget.BeginTick()
	if run.Mode != rg.Normal && run.Mode != rg.Optimized {
		return nil
	}
	now := s.clock.Now()
	for _, id := range s.users {
		if err := ctx.Err(); err != nil {
			return err
		}
		user, profile, prefs, ok := s.load(ctx, id)
		if !ok {
			continue
		}
		if err := s.scan(ctx, run, user, profile, prefs, now); err != nil {
			return err
		}
	}
	return nil
}

func (s *aiStep) load(ctx context.Context, id string) (candidates.User, candidates.CandidateProfile, candidates.UserPreferences, bool) {
	user, err := s.matches.GetUser(ctx, id)
	if err != nil {
		s.warn(ctx, "ai load user", err)
		return candidates.User{}, candidates.CandidateProfile{}, candidates.UserPreferences{}, false
	}
	if !user.Enabled {
		return candidates.User{}, candidates.CandidateProfile{}, candidates.UserPreferences{}, false
	}
	profile, err := s.matches.GetProfile(ctx, id)
	if err != nil {
		s.warn(ctx, "ai load profile", err)
		return candidates.User{}, candidates.CandidateProfile{}, candidates.UserPreferences{}, false
	}
	prefs, err := s.matches.GetPreferences(ctx, id)
	if err != nil {
		s.warn(ctx, "ai load preferences", err)
		return candidates.User{}, candidates.CandidateProfile{}, candidates.UserPreferences{}, false
	}
	return user, profile, prefs, true
}

func (s *aiStep) warn(ctx context.Context, message string, err error) {
	if errors.Is(err, app.ErrNotFound) {
		return
	}
	s.log.WarnContext(ctx, message, "error", err)
}

func (s *aiStep) scan(ctx context.Context, run *tick.Run, user candidates.User, profile candidates.CandidateProfile, prefs candidates.UserPreferences, now time.Time) error {
	cursor := ""
	for scanned := 0; scanned < aiScanLimit; {
		page, err := s.matches.ListMatches(ctx, user.UserID, aiPageSize, cursor)
		if err != nil {
			s.warn(ctx, "ai list matches", err)
			return nil
		}
		for _, match := range page.Items {
			if scanned >= aiScanLimit {
				return nil
			}
			scanned++
			if err := ctx.Err(); err != nil {
				return err
			}
			s.consider(ctx, run, user, profile, prefs, match, now)
		}
		if page.Cursor == "" {
			return nil
		}
		cursor = page.Cursor
	}
	return nil
}

func (s *aiStep) consider(ctx context.Context, run *tick.Run, user candidates.User, profile candidates.CandidateProfile, prefs candidates.UserPreferences, match candidates.JobMatch, now time.Time) {
	cfg := s.cfg
	cfg.Matching.NotifyThreshold = prefs.NotifyThreshold(s.threshold)
	result := matchResult(match, cfg.Matching.NotifyThreshold)
	if !enrichment.Select(cfg, result, run.Mode) {
		return
	}
	job, err := s.jobs.GetJob(ctx, match.JobID)
	if err != nil || job.Status != jobs.Active || job.ContentHash != match.JobHash {
		return
	}
	request := enrichment.NewRequest(cfg, profile, prefs, job, result)
	analyzed, ok := s.analyzeMatch(ctx, run, request, result, match.JobID, now)
	if !ok {
		return
	}
	updated := enrichment.Apply(cfg, result, analyzed)
	if updated.Score == result.Score && slices.Equal(updated.Dimensions, result.Dimensions) {
		return
	}
	s.storeUpdatedMatch(ctx, updatedMatchInput{user: user, prefs: prefs, job: job, match: match, result: result, updated: updated, threshold: cfg.Matching.NotifyThreshold}, now)
}

func (s *aiStep) analyzeMatch(ctx context.Context, run *tick.Run, request enrichment.Request, result matching.Result, jobID string, now time.Time) (enrichment.Result, bool) {
	key := enrichment.KeyFor(request, s.model)
	analyzed, hit, err := s.store.Get(ctx, key)
	if err != nil {
		s.warn(ctx, "ai cache read", err)
		return enrichment.Result{}, false
	}
	if hit {
		s.log.DebugContext(ctx, aiAnalysisLog, "outcome", "cache", "job_id", jobID)
		return analyzed, true
	}
	if run.Remaining() <= s.timeout+aiMargin {
		return enrichment.Result{}, false
	}
	if !s.budget.Admit(result, run.Mode, now) {
		return enrichment.Result{}, false
	}
	call, cancel := context.WithTimeout(ctx, s.timeout)
	analyzed, err = s.cache.Analyze(call, request)
	cancel()
	s.dispatched.Add(1)
	if err != nil {
		s.log.WarnContext(ctx, aiAnalysisLog, "outcome", "error", "kind", aiKind(err), "job_id", jobID, "error", err)
		return enrichment.Result{}, false
	}
	s.log.InfoContext(ctx, aiAnalysisLog, "outcome", "ok", "job_id", jobID)
	return analyzed, true
}

type updatedMatchInput struct {
	user      candidates.User
	prefs     candidates.UserPreferences
	job       jobs.Job
	match     candidates.JobMatch
	result    matching.Result
	updated   matching.Result
	threshold int
}

func (s *aiStep) storeUpdatedMatch(ctx context.Context, in updatedMatchInput, now time.Time) {
	stored := in.match
	stored.Verdicts = verdictMap(in.updated)
	stored.Score = float64(in.updated.Score)
	stored.Explanation = strings.Join(in.updated.Explanation, "\n")
	stored.MatchedSkills = in.updated.MatchedSkills
	stored.MissingSkills = in.updated.MissingSkills
	if err := s.matches.PutMatch(ctx, stored, in.match.Version); err != nil {
		s.warn(ctx, "ai store match", err)
		return
	}
	notified := discovery.HasIntent(in.match)
	quiet := s.silent(ctx, in.job.JobID)
	switch {
	case in.updated.Notify && !in.result.Notify && in.match.IntentID == nil && in.user.Enabled && in.prefs.AlertsEnabled && !quiet:
		notified = s.enqueue(ctx, in.user, in.job, stored, in.match.Version+1, now)
	case !in.updated.Notify && in.result.Notify && in.match.IntentID != nil:
		if s.withdraw(ctx, *in.match.IntentID, now) {
			notified = false
		}
	}
	if !quiet && discovery.ResultChanged(in.match, stored) {
		s.announce(ctx, in.job, stored, in.threshold, notified, now)
	}
}

func (s *aiStep) announce(ctx context.Context, job jobs.Job, match candidates.JobMatch, threshold int, notified bool, now time.Time) {
	event, ok, err := discovery.MatchedEvent(match, job.SourceID, threshold, notified, now)
	if err != nil {
		s.warn(ctx, "ai build match event", err)
		return
	}
	if !ok {
		return
	}
	if err := s.events.AppendEvent(ctx, event); err != nil && !errors.Is(err, app.ErrConflict) {
		s.warn(ctx, "ai append match event", err)
	}
}

func (s *aiStep) silent(ctx context.Context, jobID string) bool {
	cursor := ""
	for range aiMaxPages {
		page, err := s.jobs.ListJobMemberships(ctx, jobID, aiPageSize, cursor)
		if err != nil {
			s.warn(ctx, "ai list memberships", err)
			return true
		}
		for _, member := range page.Items {
			if !member.Silent && member.AliasOf == nil {
				return false
			}
		}
		if page.Cursor == "" {
			return true
		}
		cursor = page.Cursor
	}
	return true
}

func (s *aiStep) enqueue(ctx context.Context, user candidates.User, job jobs.Job, match candidates.JobMatch, version int64, now time.Time) bool {
	chatID := user.TelegramUserID
	if user.ChatID != nil {
		chatID = *user.ChatID
	}
	item, notice, err := discovery.Intent(user.UserID, chatID, job, match, now)
	if err != nil {
		s.warn(ctx, "ai encode notification", err)
		return false
	}
	err = s.outbox.Enqueue(ctx, item, notice, version)
	if errors.Is(err, app.ErrConflict) {
		current, err := s.matches.GetMatchByJob(ctx, user.UserID, job.JobID)
		return err == nil && discovery.HasIntent(current)
	}
	if err != nil {
		s.warn(ctx, "ai enqueue notification", err)
	}
	return err == nil
}

func (s *aiStep) withdraw(ctx context.Context, id string, now time.Time) bool {
	cursor := ""
	for range aiMaxPages {
		page, err := s.outbox.ListDue(ctx, now, aiPageSize, cursor)
		if err != nil {
			s.warn(ctx, "ai list outbox", err)
			return false
		}
		if item, found := findOutboxItem(page.Items, id); found {
			return s.failClaimedOutbox(ctx, item, now)
		}
		if page.Cursor == "" {
			return false
		}
		cursor = page.Cursor
	}
	return false
}

func findOutboxItem(items []candidates.NotificationOutbox, id string) (candidates.NotificationOutbox, bool) {
	for _, item := range items {
		if item.ID == id {
			return item, true
		}
	}
	return candidates.NotificationOutbox{}, false
}

func (s *aiStep) failClaimedOutbox(ctx context.Context, item candidates.NotificationOutbox, now time.Time) bool {
	claimed, err := s.outbox.Claim(ctx, item.DueAt, item.ID, item.Version)
	if err != nil {
		return false
	}
	if err := s.outbox.Fail(ctx, claimed.DueAt, claimed.ID, claimed.Version, now); err != nil {
		s.warn(ctx, "ai withdraw notification", err)
		return false
	}
	return true
}

func aiKind(err error) string {
	var failure ollama.Error
	if errors.As(err, &failure) {
		return string(failure.Kind)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	return "error"
}

func matchResult(match candidates.JobMatch, threshold int) matching.Result {
	dimensions := make([]matching.DimensionResult, 0, len(match.Verdicts))
	for _, name := range []matching.Dimension{matching.Category, matching.Seniority, matching.EmploymentType, matching.Geography, matching.Skills, matching.Experience, matching.Languages} {
		verdict, ok := match.Verdicts[string(name)]
		if !ok {
			continue
		}
		dimensions = append(dimensions, matching.DimensionResult{
			Dimension: name,
			Verdict:   verdict.Result,
			Score:     verdict.Score,
			Reason:    textOf(verdict.Evidence),
		})
	}
	score := int(math.Round(match.Score))
	return matching.Result{
		Score:         score,
		Notify:        !match.Rejected && score >= threshold,
		Rejected:      match.Rejected,
		Dimensions:    dimensions,
		MatchedSkills: match.MatchedSkills,
		MissingSkills: match.MissingSkills,
	}
}

func verdictMap(result matching.Result) map[string]candidates.Verdict {
	out := make(map[string]candidates.Verdict, len(result.Dimensions))
	for _, d := range result.Dimensions {
		out[string(d.Dimension)] = candidates.Verdict{Result: d.Verdict, Score: d.Score, Evidence: new(d.Reason)}
	}
	return out
}

func textOf(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
