package memory

import (
	"context"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"time"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/domain/applications"
	"github.com/LESdylan/automate/internal/domain/candidates"
)

func (s *Store) GetUser(ctx context.Context, id string) (candidates.User, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	v, err := lookup(ctx, s.users, id)
	v.ChatID = ptr(v.ChatID)
	return v, err
}

func (s *Store) PutUser(ctx context.Context, v candidates.User, expected int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.writable(ctx); err != nil {
		return err
	}
	if err := v.Validate(); err != nil {
		return fmt.Errorf("user: %w", err)
	}
	old := s.users[v.UserID]
	if err := checkVersion(old.Version, expected); err != nil {
		return err
	}
	if owner, ok := s.telegram[v.TelegramUserID]; ok && owner != v.UserID {
		return app.ErrConflict
	}
	delete(s.telegram, old.TelegramUserID)
	s.telegram[v.TelegramUserID] = v.UserID
	v.ChatID = ptr(v.ChatID)
	v.Version = expected + 1
	s.users[v.UserID] = v
	return nil
}

func cloneProfile(v candidates.CandidateProfile) candidates.CandidateProfile {
	v.AcceptedSeniorityLevels = slices.Clone(v.AcceptedSeniorityLevels)
	v.SkillAliases = maps.Clone(v.SkillAliases)
	for name, aliases := range v.SkillAliases {
		v.SkillAliases[name] = slices.Clone(aliases)
	}
	v.Categories, v.Titles, v.Skills = listCopy(v.Categories), listCopy(v.Titles), listCopy(v.Skills)
	v.ExperienceYears, v.Seniority = ptr(v.ExperienceYears), ptr(v.Seniority)
	v.Languages, v.Countries, v.RemoteEligibility = listCopy(v.Languages), listCopy(v.Countries), listCopy(v.RemoteEligibility)
	v.ChatKeys = slices.Clone(v.ChatKeys)
	return v
}
func (s *Store) GetProfile(ctx context.Context, id string) (candidates.CandidateProfile, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	v, err := lookup(ctx, s.profiles, id)
	return cloneProfile(v), err
}
func (s *Store) PutProfile(ctx context.Context, v candidates.CandidateProfile, expected int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.writable(ctx); err != nil {
		return err
	}
	if err := checkVersion(s.profiles[v.UserID].Version, expected); err != nil {
		return err
	}
	if err := v.Validate(); err != nil {
		return fmt.Errorf("profile: %w", err)
	}
	v.Version = expected + 1
	s.profiles[v.UserID] = cloneProfile(v)
	return nil
}

func clonePreferences(v candidates.UserPreferences) candidates.UserPreferences {
	v.ExcludedCompanyIDs = slices.Clone(v.ExcludedCompanyIDs)
	v.ExcludedTitleKeywords = slices.Clone(v.ExcludedTitleKeywords)
	v.CompanyIDs, v.HardDimensions = slices.Clone(v.CompanyIDs), slices.Clone(v.HardDimensions)
	v.EmploymentTypes, v.Locations, v.RemotePolicies = listCopy(v.EmploymentTypes), listCopy(v.Locations), listCopy(v.RemotePolicies)
	v.Weights = maps.Clone(v.Weights)
	v.ChatKeys = slices.Clone(v.ChatKeys)
	return v
}
func (s *Store) GetPreferences(ctx context.Context, id string) (candidates.UserPreferences, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	v, err := lookup(ctx, s.prefs, id)
	return clonePreferences(v), err
}
func (s *Store) PutPreferences(ctx context.Context, v candidates.UserPreferences, expected int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.writable(ctx); err != nil {
		return err
	}
	if err := checkVersion(s.prefs[v.UserID].Version, expected); err != nil {
		return err
	}
	if err := v.Validate(); err != nil {
		return fmt.Errorf("preferences: %w", err)
	}
	v.Version = expected + 1
	s.prefs[v.UserID] = clonePreferences(v)
	return nil
}

func cloneMatch(v candidates.JobMatch, now time.Time) candidates.JobMatch {
	v.Verdicts = maps.Clone(v.Verdicts)
	for key, d := range v.Verdicts {
		d.Evidence = ptr(d.Evidence)
		v.Verdicts[key] = d
	}
	v.MatchedSkills, v.MissingSkills = slices.Clone(v.MatchedSkills), slices.Clone(v.MissingSkills)
	v.IntentID = ptr(v.IntentID)
	if n := v.Notification; n != nil {
		if now.Before(n.ExpiresAt) {
			v.Notification = ptr(n)
			v.Notification.NotifiedAt = ptr(n.NotifiedAt)
		} else {
			v.Notification = nil
		}
	}
	return v
}
func (s *Store) GetMatch(ctx context.Context, user, key string) (candidates.JobMatch, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	v, err := lookup(ctx, s.matches.read(user).rows, key)
	return cloneMatch(v, s.clock.Now()), err
}
func (s *Store) GetMatchByJob(ctx context.Context, user, job string) (candidates.JobMatch, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	key, ok := s.matchKeys[pair{user, job}]
	if !ok {
		return candidates.JobMatch{}, app.ErrNotFound
	}
	v, err := lookup(ctx, s.matches.read(user).rows, key)
	return cloneMatch(v, s.clock.Now()), err
}
func (s *Store) PutMatch(ctx context.Context, v candidates.JobMatch, expected int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.writable(ctx); err != nil {
		return err
	}
	if err := v.Validate(); err != nil {
		return fmt.Errorf("match: %w", err)
	}
	id, key := pair{v.UserID, v.JobID}, app.MatchKey(v)
	if existing, ok := s.matchKeys[id]; ok && existing != key {
		return app.ErrConflict
	}
	now := s.clock.Now()
	old := cloneMatch(s.matches.read(v.UserID).rows[key], now)
	v.Version = old.Version
	if reflect.DeepEqual(old, v) {
		return nil
	}
	if !reflect.DeepEqual(old.IntentID, v.IntentID) || !reflect.DeepEqual(old.Notification, v.Notification) {
		return app.ErrConflict
	}
	if err := checkVersion(old.Version, expected); err != nil {
		return err
	}
	v.Version++
	s.matchKeys[id] = key
	s.matches.put(v.UserID, key, cloneMatch(v, now))
	return nil
}

func (s *Store) ListMatches(ctx context.Context, user string, limit int, cursor string) (app.Page[candidates.JobMatch], error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	now := s.clock.Now()
	return page(ctx, s.matches.read(user), pageQuery[candidates.JobMatch]{
		query:   scope("matches", user),
		limit:   limit,
		cursor:  cursor,
		visible: func(m candidates.JobMatch) (candidates.JobMatch, bool) { return cloneMatch(m, now), true },
	})
}

func cloneApplication(v applications.Application) applications.Application {
	v.History = slices.Clone(v.History)
	for i, h := range v.History {
		v.History[i].From = ptr(h.From)
	}
	return v
}
func (s *Store) GetApplication(ctx context.Context, user, job string) (applications.Application, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	v, err := lookup(ctx, s.applications.read(user).rows, job)
	return cloneApplication(v), err
}
func (s *Store) PutApplication(ctx context.Context, v applications.Application, expected int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.writable(ctx); err != nil {
		return err
	}
	if err := v.Validate(); err != nil {
		return fmt.Errorf("application: %w", err)
	}
	old := s.applications.read(v.UserID).rows[v.JobID]
	v.Version = old.Version
	if reflect.DeepEqual(old, v) {
		return nil
	}
	if err := checkVersion(old.Version, expected); err != nil {
		return err
	}
	n := len(old.History)
	if len(v.History) != n+1 || n > 0 && !reflect.DeepEqual(old.History, v.History[:n]) || n == 0 && v.History[0].From != nil {
		return app.ErrConflict
	}
	v.Version++
	s.applications.put(v.UserID, v.JobID, cloneApplication(v))
	return nil
}
func (s *Store) ListApplications(ctx context.Context, user string, limit int, cursor string) (app.Page[applications.Application], error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return page(ctx, s.applications.read(user), pageQuery[applications.Application]{
		query:   scope("applications", user),
		limit:   limit,
		cursor:  cursor,
		visible: func(v applications.Application) (applications.Application, bool) { return cloneApplication(v), true },
	})
}

func (s *Store) GetFeedback(ctx context.Context, user, job string) (candidates.UserFeedback, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return lookup(ctx, s.feedback.read(user).rows, job)
}
func (s *Store) PutFeedback(ctx context.Context, v candidates.UserFeedback, expected int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.writable(ctx); err != nil {
		return err
	}
	if err := v.Validate(); err != nil {
		return fmt.Errorf("feedback: %w", err)
	}
	old := s.feedback.read(v.UserID).rows[v.JobID]
	v.Version = old.Version
	if old == v {
		return nil
	}
	if err := checkVersion(old.Version, expected); err != nil {
		return err
	}
	if old.ActionID == v.ActionID || v.ChangedAt.Before(old.ChangedAt) {
		return app.ErrConflict
	}
	v.Version++
	s.feedback.put(v.UserID, v.JobID, v)
	return nil
}
func (s *Store) ListFeedback(ctx context.Context, user string, limit int, cursor string) (app.Page[candidates.UserFeedback], error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return page(ctx, s.feedback.read(user), pageQuery[candidates.UserFeedback]{
		query:  scope("feedback", user),
		limit:  limit,
		cursor: cursor,
	})
}
