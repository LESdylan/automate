package dynamodb

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"time"

	app "github.com/univers42/jobRadar42/internal/application"
	"github.com/univers42/jobRadar42/internal/domain/applications"
	"github.com/univers42/jobRadar42/internal/domain/candidates"
)

func (s *Store) GetUser(ctx context.Context, id string) (candidates.User, error) {
	return lookup[candidates.User](ctx, s, userKey(id, "META"))
}

func (b *batch) unique(k key) {
	row := k.item()
	row["v"] = num(1)
	b.putItem(row, 0)
}

func (s *Store) PutUser(ctx context.Context, v candidates.User, expected int64) error {
	if err := v.Validate(); err != nil {
		return fmt.Errorf("user: %w", err)
	}
	k := userKey(v.UserID, "META")
	old, err := optional[candidates.User](ctx, s, k)
	if err != nil {
		return err
	}
	if old.Version != expected {
		return app.ErrConflict
	}
	b := s.batch()
	b.put(k, &v, expected)
	if old.TelegramUserID != v.TelegramUserID {
		b.unique(key{"TG", v.TelegramUserID})
		if old.Version != 0 {
			b.remove(key{"TG", old.TelegramUserID}, 1)
		}
	}
	return s.commit(ctx, b)
}

func (s *Store) GetProfile(ctx context.Context, id string) (candidates.CandidateProfile, error) {
	return lookup[candidates.CandidateProfile](ctx, s, userKey(id, "PROFILE"))
}

func (s *Store) PutProfile(ctx context.Context, v candidates.CandidateProfile, expected int64) error {
	if err := v.Validate(); err != nil {
		return fmt.Errorf("profile: %w", err)
	}
	return s.save(ctx, userKey(v.UserID, "PROFILE"), &v, expected)
}

func (s *Store) GetPreferences(ctx context.Context, id string) (candidates.UserPreferences, error) {
	return lookup[candidates.UserPreferences](ctx, s, userKey(id, "PREFS"))
}

func (s *Store) PutPreferences(ctx context.Context, v candidates.UserPreferences, expected int64) error {
	if err := v.Validate(); err != nil {
		return fmt.Errorf("preferences: %w", err)
	}
	return s.save(ctx, userKey(v.UserID, "PREFS"), &v, expected)
}

func visible(m candidates.JobMatch, now time.Time) candidates.JobMatch {
	if m.Notification != nil && !now.Before(m.Notification.ExpiresAt) {
		m.Notification = nil
	}
	return m
}

func (s *Store) GetMatch(ctx context.Context, id, sk string) (candidates.JobMatch, error) {
	if !strings.HasPrefix(sk, "MATCH#") {
		return candidates.JobMatch{}, app.ErrNotFound
	}
	m, err := lookup[candidates.JobMatch](ctx, s, userKey(id, sk))
	return visible(m, s.now()), err
}

func (s *Store) GetMatchByJob(ctx context.Context, id, job string) (candidates.JobMatch, error) {
	row, err := s.get(ctx, userKey(id, "JOB#"+job))
	if err != nil {
		return candidates.JobMatch{}, err
	}
	sk := stringAttr(row, "k")
	if len(row) == 0 || sk == "" {
		return candidates.JobMatch{}, app.ErrNotFound
	}
	return s.GetMatch(ctx, id, sk)
}

func (s *Store) ListMatches(ctx context.Context, id string, limit int, cursor string) (app.Page[candidates.JobMatch], error) {
	p, err := list[candidates.JobMatch](ctx, s, query{pk: "USER#" + id, prefix: "MATCH#"}, limit, cursor)
	now := s.now()
	for i, m := range p.Items {
		p.Items[i] = visible(m, now)
	}
	return p, err
}

func (s *Store) PutMatch(ctx context.Context, m candidates.JobMatch, expected int64) error {
	if err := m.Validate(); err != nil {
		return fmt.Errorf("match: %w", err)
	}
	k := userKey(m.UserID, app.MatchKey(m))
	old, err := optional[candidates.JobMatch](ctx, s, k)
	if err != nil {
		return err
	}
	old = visible(old, s.now())
	m.Version = old.Version
	if reflect.DeepEqual(old, m) {
		return nil
	}
	if old.Version != expected || !reflect.DeepEqual(old.IntentID, m.IntentID) || !reflect.DeepEqual(old.Notification, m.Notification) {
		return app.ErrConflict
	}
	if expected != 0 {
		return s.save(ctx, k, &m, expected)
	}
	b := s.batch()
	pointer := userKey(m.UserID, "JOB#"+m.JobID).item()
	pointer["v"], pointer["k"] = num(1), str(app.MatchKey(m))
	b.putItem(pointer, 0)
	b.put(k, &m, 0)
	return s.commit(ctx, b)
}

func (s *Store) GetApplication(ctx context.Context, user, job string) (applications.Application, error) {
	return lookup[applications.Application](ctx, s, userKey(user, "APP#"+job))
}

func (s *Store) ListApplications(ctx context.Context, user string, limit int, cursor string) (app.Page[applications.Application], error) {
	return list[applications.Application](ctx, s, query{pk: "USER#" + user, prefix: "APP#"}, limit, cursor)
}

func (s *Store) PutApplication(ctx context.Context, v applications.Application, expected int64) error {
	if err := v.Validate(); err != nil {
		return fmt.Errorf("application: %w", err)
	}
	k := userKey(v.UserID, "APP#"+v.JobID)
	old, err := optional[applications.Application](ctx, s, k)
	if err != nil {
		return err
	}
	v.Version = old.Version
	if reflect.DeepEqual(v, old) {
		return nil
	}
	n := len(old.History)
	if old.Version != expected || len(v.History) != n+1 || n > 0 && !reflect.DeepEqual(v.History[:n], old.History) || n == 0 && v.History[0].From != nil {
		return app.ErrConflict
	}
	return s.save(ctx, k, &v, expected)
}

func (s *Store) GetFeedback(ctx context.Context, user, job string) (candidates.UserFeedback, error) {
	return lookup[candidates.UserFeedback](ctx, s, userKey(user, "FB#"+job))
}

func (s *Store) ListFeedback(ctx context.Context, user string, limit int, cursor string) (app.Page[candidates.UserFeedback], error) {
	return list[candidates.UserFeedback](ctx, s, query{pk: "USER#" + user, prefix: "FB#"}, limit, cursor)
}

func (s *Store) PutFeedback(ctx context.Context, v candidates.UserFeedback, expected int64) error {
	if err := v.Validate(); err != nil {
		return fmt.Errorf("feedback: %w", err)
	}
	k := userKey(v.UserID, "FB#"+v.JobID)
	old, err := optional[candidates.UserFeedback](ctx, s, k)
	if err != nil {
		return err
	}
	v.Version = old.Version
	if v == old {
		return nil
	}
	if old.Version != expected || old.ActionID == v.ActionID || v.ChangedAt.Before(old.ChangedAt) {
		return app.ErrConflict
	}
	return s.save(ctx, k, &v, expected)
}
