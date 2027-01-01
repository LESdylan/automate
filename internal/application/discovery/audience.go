package discovery

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/domain/candidates"
	"github.com/LESdylan/automate/internal/domain/jobs"
	"github.com/LESdylan/automate/internal/domain/matching"
)

type audience struct {
	users  []*matchContext
	loaded bool
}

type matchContext struct {
	userID    string
	chatID    string
	profile   candidates.CandidateProfile
	prefs     candidates.UserPreferences
	matching  matching.Config
	threshold int
	wants     func(jobs.Job) bool
	limited   bool
	remaining int
}

func (u *matchContext) spent() bool {
	return u.limited && u.remaining <= 0
}

func (u *matchContext) current(match candidates.JobMatch, job jobs.Job) bool {
	return match.JobHash == job.ContentHash && match.ProfileVersion == u.profile.Version && match.PreferencesVersion == u.prefs.Version
}

func spent(users []*matchContext) bool {
	for _, u := range users {
		if !u.spent() {
			return false
		}
	}
	return len(users) > 0
}

func (s *Step) loadAudience(ctx context.Context, people *audience) ([]*matchContext, error) {
	if people.loaded {
		return people.users, nil
	}
	var out []*matchContext
	for _, id := range s.cfg.UserIDs {
		u, err := s.loadUser(ctx, id)
		if err != nil {
			return nil, err
		}
		if u != nil {
			out = append(out, u)
		}
	}
	people.users, people.loaded = out, true
	return out, nil
}

func (s *Step) loadUser(ctx context.Context, id string) (*matchContext, error) {
	user, err := s.deps.Matches.GetUser(ctx, id)
	if errors.Is(err, app.ErrNotFound) || err == nil && !user.Enabled {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("load user: %w", err)
	}
	profile, err := s.deps.Matches.GetProfile(ctx, id)
	if errors.Is(err, app.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("load profile: %w", err)
	}
	prefs, err := s.deps.Matches.GetPreferences(ctx, id)
	if errors.Is(err, app.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("load preferences: %w", err)
	}
	chatID := user.TelegramUserID
	if user.ChatID != nil {
		chatID = *user.ChatID
	}
	wants := func(jobs.Job) bool { return true }
	if s.cfg.Prefilter {
		wants = matching.Prefilter(s.cfg.Matching, profile, prefs)
	}
	rules := s.cfg.Matching
	rules.NotifyThreshold = prefs.NotifyThreshold(s.cfg.NotifyThreshold)
	return &matchContext{
		userID: id, chatID: chatID, profile: profile, prefs: prefs,
		matching: rules, threshold: rules.NotifyThreshold,
		wants: wants, limited: s.cfg.MaxMatchesPerUser > 0, remaining: s.cfg.MaxMatchesPerUser,
	}, nil
}

func (s *Step) matchJob(ctx context.Context, users []*matchContext, job jobs.Job, now time.Time, silent, fresh bool) (bool, bool, error) {
	worthy, waiting := false, false
	for _, u := range users {
		notify, deferred, err := s.matchUser(ctx, u, job, now, silent, fresh)
		if err != nil {
			return false, false, err
		}
		worthy, waiting = worthy || notify, waiting || deferred
	}
	return worthy, waiting, nil
}

func (s *Step) matchUser(ctx context.Context, u *matchContext, job jobs.Job, now time.Time, silent, fresh bool) (bool, bool, error) {
	wanted := u.wants(job)
	if !wanted && fresh {
		return false, false, nil
	}
	match, previous, existed, deferred, err := s.loadOrEvaluateMatch(ctx, u, job, now, wanted)
	if err != nil || deferred || (!wanted && !existed) {
		return false, deferred, err
	}
	notify := !match.Rejected && match.Score >= float64(u.threshold)
	if !silent {
		if err := s.emitMatchSideEffects(ctx, u, job, matchEffect{match: match, previous: previous, existed: existed, notify: notify}, now); err != nil {
			return false, false, err
		}
	}
	return notify, false, nil
}

func (s *Step) loadOrEvaluateMatch(ctx context.Context, u *matchContext, job jobs.Job, now time.Time, wanted bool) (candidates.JobMatch, candidates.JobMatch, bool, bool, error) {
	match, err := s.deps.Matches.GetMatchByJob(ctx, u.userID, job.JobID)
	existed := err == nil
	if err != nil && !errors.Is(err, app.ErrNotFound) {
		return candidates.JobMatch{}, candidates.JobMatch{}, false, false, fmt.Errorf("load match: %w", err)
	}
	if !wanted && !existed {
		return candidates.JobMatch{}, candidates.JobMatch{}, false, false, nil
	}
	previous := match
	if !existed || !u.current(match, job) {
		if u.spent() {
			return candidates.JobMatch{}, candidates.JobMatch{}, existed, true, nil
		}
		u.remaining--
		match, err = s.evaluate(ctx, u, job, match, existed, now)
		if err != nil {
			return candidates.JobMatch{}, candidates.JobMatch{}, existed, false, err
		}
	}
	return match, previous, existed, false, nil
}

type matchEffect struct {
	match    candidates.JobMatch
	previous candidates.JobMatch
	existed  bool
	notify   bool
}

func (s *Step) emitMatchSideEffects(ctx context.Context, u *matchContext, job jobs.Job, eff matchEffect, now time.Time) error {
	intended := HasIntent(eff.match)
	if eff.notify && u.prefs.AlertsEnabled && eff.match.IntentID == nil && job.PostedWithin(now, s.cfg.MaxPostingAgeDays) {
		if err := s.enqueue(ctx, u, job, eff.match, eff.match.Version, now); err != nil {
			return err
		}
		intended = true
	}
	if !eff.existed || eff.previous.JobHash == job.ContentHash || ResultChanged(eff.previous, eff.match) {
		return s.appendMatched(ctx, eff.match, job.SourceID, u.threshold, intended, now)
	}
	return nil
}

func (s *Step) evaluate(ctx context.Context, u *matchContext, job jobs.Job, previous candidates.JobMatch, existed bool, now time.Time) (candidates.JobMatch, error) {
	result := matching.Evaluate(u.matching, u.profile, u.prefs, job)
	updated := candidates.JobMatch{
		UserID:             u.userID,
		JobID:              job.JobID,
		MatchedAt:          now,
		JobHash:            job.ContentHash,
		ProfileVersion:     u.profile.Version,
		PreferencesVersion: u.prefs.Version,
		Verdicts:           verdictsOf(result),
		Score:              float64(result.Score),
		Rejected:           result.Rejected,
		Explanation:        strings.Join(result.Explanation, "\n"),
		MatchedSkills:      result.MatchedSkills,
		MissingSkills:      result.MissingSkills,
	}
	if existed {
		updated.MatchedAt = previous.MatchedAt
		updated.IntentID = previous.IntentID
		updated.Notification = previous.Notification
	}
	if err := s.deps.Matches.PutMatch(ctx, updated, previous.Version); err != nil {
		return candidates.JobMatch{}, fmt.Errorf("store match: %w", err)
	}
	updated.Version = previous.Version + 1
	return updated, nil
}
