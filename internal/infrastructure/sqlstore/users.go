package sqlstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"time"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/domain/applications"
	"github.com/LESdylan/automate/internal/domain/candidates"
)

const userColumns = "user_id, telegram_user_id, chat_id, enabled, version"

func (s store) GetUser(ctx context.Context, id string) (candidates.User, error) {
	var v candidates.User
	var chat sql.NullString
	err := s.db.handle.QueryRowContext(ctx, s.db.stmts.getUser, id).
		Scan(&v.UserID, &v.TelegramUserID, &chat, &v.Enabled, &v.Version)
	if errors.Is(err, sql.ErrNoRows) {
		return candidates.User{}, app.ErrNotFound
	}
	v.ChatID = text(chat)
	return v, err
}

func (s store) PutUser(ctx context.Context, v candidates.User, expected int64) error {
	return s.db.write(ctx, func(tx *sql.Tx) error {
		if err := s.db.writable(ctx, tx); err != nil {
			return err
		}
		if err := v.Validate(); err != nil {
			return fmt.Errorf("user: %w", err)
		}
		current, err := versionOf(ctx, tx, s.db.stmts.userVersion, v.UserID)
		if err != nil {
			return err
		}
		if err := checkVersion(current, expected); err != nil {
			return err
		}
		return s.db.put(ctx, tx, expected, s.db.stmts.user, []any{v.TelegramUserID, optionalText(v.ChatID), v.Enabled}, v.UserID)
	})
}

const profileColumns = "user_id, categories, titles, skills, experience_years, seniority, languages, countries, remote_eligibility, accepted_seniority_levels, skill_aliases, chat_keys, version"

func scanProfile(row scanner) (candidates.CandidateProfile, error) {
	var v candidates.CandidateProfile
	var categories, titles, skills, languages, countries, remote, levels, aliases, chatKeys sql.NullString
	var years sql.NullFloat64
	var seniority sql.NullString
	if err := row.Scan(&v.UserID, &categories, &titles, &skills, &years, &seniority, &languages, &countries, &remote, &levels, &aliases, &chatKeys, &v.Version); err != nil {
		return candidates.CandidateProfile{}, err
	}
	var dec decoder
	dec.json(levels, &v.AcceptedSeniorityLevels)
	dec.json(aliases, &v.SkillAliases)
	dec.json(categories, &v.Categories)
	dec.json(titles, &v.Titles)
	dec.json(skills, &v.Skills)
	dec.json(languages, &v.Languages)
	dec.json(countries, &v.Countries)
	dec.json(remote, &v.RemoteEligibility)
	dec.json(chatKeys, &v.ChatKeys)
	v.ExperienceYears, v.Seniority = number(years), text(seniority)
	return v, dec.err
}

func (s store) GetProfile(ctx context.Context, id string) (candidates.CandidateProfile, error) {
	v, err := scanProfile(s.db.handle.QueryRowContext(ctx, s.db.stmts.getProfile, id))
	if errors.Is(err, sql.ErrNoRows) {
		return candidates.CandidateProfile{}, app.ErrNotFound
	}
	return v, err
}

func (s store) PutProfile(ctx context.Context, v candidates.CandidateProfile, expected int64) error {
	return s.db.write(ctx, func(tx *sql.Tx) error {
		if err := s.db.writable(ctx, tx); err != nil {
			return err
		}
		current, err := versionOf(ctx, tx, s.db.stmts.profileVersion, v.UserID)
		if err != nil {
			return err
		}
		if err := checkVersion(current, expected); err != nil {
			return err
		}
		if err := v.Validate(); err != nil {
			return fmt.Errorf("profile: %w", err)
		}
		var e encoder
		vals := []any{e.json(v.Categories), e.json(v.Titles), e.json(v.Skills), optionalNumber(v.ExperienceYears),
			optionalText(v.Seniority), e.json(v.Languages), e.json(v.Countries), e.json(v.RemoteEligibility), e.json(v.AcceptedSeniorityLevels), e.json(v.SkillAliases), e.json(v.ChatKeys)}
		if e.err != nil {
			return e.err
		}
		return s.db.put(ctx, tx, expected, s.db.stmts.profile, vals, v.UserID)
	})
}

const preferencesColumns = "user_id, company_ids, employment_types, locations, remote_policies, hard_dimensions, weights, threshold, alerts_enabled, excluded_company_ids, excluded_title_keywords, accepts_relocation, chat_keys, version"

func scanPreferences(row scanner) (candidates.UserPreferences, error) {
	var v candidates.UserPreferences
	var companies, employment, locations, remote, hard, weights, excluded, keywords, chatKeys sql.NullString
	if err := row.Scan(&v.UserID, &companies, &employment, &locations, &remote, &hard, &weights, &v.Threshold, &v.AlertsEnabled, &excluded, &keywords, &v.AcceptsRelocation, &chatKeys, &v.Version); err != nil {
		return candidates.UserPreferences{}, err
	}
	var dec decoder
	dec.json(excluded, &v.ExcludedCompanyIDs)
	dec.json(keywords, &v.ExcludedTitleKeywords)
	dec.json(companies, &v.CompanyIDs)
	dec.json(employment, &v.EmploymentTypes)
	dec.json(locations, &v.Locations)
	dec.json(remote, &v.RemotePolicies)
	dec.json(hard, &v.HardDimensions)
	dec.json(weights, &v.Weights)
	dec.json(chatKeys, &v.ChatKeys)
	return v, dec.err
}

func (s store) GetPreferences(ctx context.Context, id string) (candidates.UserPreferences, error) {
	v, err := scanPreferences(s.db.handle.QueryRowContext(ctx, s.db.stmts.getPreferences, id))
	if errors.Is(err, sql.ErrNoRows) {
		return candidates.UserPreferences{}, app.ErrNotFound
	}
	return v, err
}

func (s store) PutPreferences(ctx context.Context, v candidates.UserPreferences, expected int64) error {
	return s.db.write(ctx, func(tx *sql.Tx) error {
		if err := s.db.writable(ctx, tx); err != nil {
			return err
		}
		current, err := versionOf(ctx, tx, s.db.stmts.preferencesVersion, v.UserID)
		if err != nil {
			return err
		}
		if err := checkVersion(current, expected); err != nil {
			return err
		}
		if err := v.Validate(); err != nil {
			return fmt.Errorf("preferences: %w", err)
		}
		var e encoder
		vals := []any{e.json(v.CompanyIDs), e.json(v.EmploymentTypes), e.json(v.Locations), e.json(v.RemotePolicies),
			e.json(v.HardDimensions), e.json(v.Weights), v.Threshold, v.AlertsEnabled, e.json(v.ExcludedCompanyIDs), e.json(v.ExcludedTitleKeywords), v.AcceptsRelocation, e.json(v.ChatKeys)}
		if e.err != nil {
			return e.err
		}
		return s.db.put(ctx, tx, expected, s.db.stmts.preferences, vals, v.UserID)
	})
}

type noticeRecord struct {
	ID, UserID, JobID, ChatID string
	CreatedAt                 int64
	NotifiedAt                *int64
	Status                    string
	ExpiresAt                 int64
	Version                   int64
}

func (d Dialect) recordOf(n candidates.Notification) noticeRecord {
	r := noticeRecord{ID: n.ID, UserID: n.UserID, JobID: n.JobID, ChatID: n.ChatID,
		CreatedAt: d.EncodeTimestamp(n.CreatedAt), Status: n.Status, ExpiresAt: d.EncodeTimestamp(n.ExpiresAt), Version: n.Version}
	if n.NotifiedAt != nil {
		at := d.EncodeTimestamp(*n.NotifiedAt)
		r.NotifiedAt = &at
	}
	return r
}

func (d Dialect) notificationOf(r noticeRecord) candidates.Notification {
	n := candidates.Notification{ID: r.ID, UserID: r.UserID, JobID: r.JobID, ChatID: r.ChatID,
		CreatedAt: d.DecodeTimestamp(r.CreatedAt).UTC(), Status: r.Status, ExpiresAt: d.DecodeTimestamp(r.ExpiresAt).UTC(), Version: r.Version}
	if r.NotifiedAt != nil {
		at := d.DecodeTimestamp(*r.NotifiedAt).UTC()
		n.NotifiedAt = &at
	}
	return n
}

const matchColumns = "user_id, inverted_time, job_id, job_hash, profile_version, preferences_version, verdicts, score, rejected, explanation, matched_skills, missing_skills, intent_id, notification, version"

func (d Dialect) scanMatch(row scanner) (candidates.JobMatch, error) {
	var v candidates.JobMatch
	var inverted string
	var verdicts, matched, missing, notice, intent sql.NullString
	if err := row.Scan(&v.UserID, &inverted, &v.JobID, &v.JobHash, &v.ProfileVersion, &v.PreferencesVersion,
		&verdicts, &v.Score, &v.Rejected, &v.Explanation, &matched, &missing, &intent, &notice, &v.Version); err != nil {
		return candidates.JobMatch{}, err
	}
	at, err := matchedAt(inverted)
	if err != nil {
		return candidates.JobMatch{}, err
	}
	v.MatchedAt = at
	var dec decoder
	dec.json(verdicts, &v.Verdicts)
	dec.json(matched, &v.MatchedSkills)
	dec.json(missing, &v.MissingSkills)
	if notice.Valid {
		var r noticeRecord
		dec.json(notice, &r)
		n := d.notificationOf(r)
		v.Notification = &n
	}
	if dec.err != nil {
		return candidates.JobMatch{}, dec.err
	}
	v.IntentID = text(intent)
	return v, nil
}

func visibleMatch(v candidates.JobMatch, now time.Time) candidates.JobMatch {
	if v.Notification != nil && !now.Before(v.Notification.ExpiresAt) {
		v.Notification = nil
	}
	return v
}

func (d Dialect) matchValues(e *encoder, v candidates.JobMatch) []any {
	var notice any
	if v.Notification != nil {
		notice = e.json(d.recordOf(*v.Notification))
	}
	return []any{v.JobHash, v.ProfileVersion, v.PreferencesVersion, e.json(v.Verdicts), v.Score, v.Rejected,
		v.Explanation, e.json(v.MatchedSkills), e.json(v.MissingSkills), optionalText(v.IntentID), notice}
}

func (db *DB) matchRow(ctx context.Context, s session, user, inverted, jobID string) (candidates.JobMatch, error) {
	v, err := db.dialect.scanMatch(s.QueryRowContext(ctx, db.stmts.selectMatchLock, user, inverted, jobID))
	if errors.Is(err, sql.ErrNoRows) {
		return candidates.JobMatch{}, nil
	}
	return v, err
}

func (db *DB) saveMatch(ctx context.Context, s session, v candidates.JobMatch, expected int64) error {
	inverted, jobID, ok := splitMatchKey(app.MatchKey(v))
	if !ok {
		return app.ErrConflict
	}
	var e encoder
	vals := db.dialect.matchValues(&e, v)
	if e.err != nil {
		return e.err
	}
	if expected == 0 {
		args := append([]any{v.UserID, inverted, jobID}, vals...)
		return written(db.exec(ctx, s, db.stmts.insertMatch, append(args, v.Version)...))
	}
	return written(db.exec(ctx, s, db.stmts.updateMatch, append(append(slices.Clone(vals), v.UserID, inverted, jobID), expected)...))
}

func (s store) GetMatch(ctx context.Context, user, key string) (candidates.JobMatch, error) {
	inverted, jobID, ok := splitMatchKey(key)
	if !ok {
		return candidates.JobMatch{}, app.ErrNotFound
	}
	v, err := s.db.dialect.scanMatch(s.db.handle.QueryRowContext(ctx, s.db.stmts.selectMatch, user, inverted, jobID))
	if errors.Is(err, sql.ErrNoRows) {
		return candidates.JobMatch{}, app.ErrNotFound
	}
	if err != nil {
		return candidates.JobMatch{}, err
	}
	return visibleMatch(v, s.db.now()), nil
}

func (s store) GetMatchByJob(ctx context.Context, user, job string) (candidates.JobMatch, error) {
	v, err := s.db.dialect.scanMatch(s.db.handle.QueryRowContext(ctx, s.db.stmts.getMatchByJob, user, job))
	if errors.Is(err, sql.ErrNoRows) {
		return candidates.JobMatch{}, app.ErrNotFound
	}
	if err != nil {
		return candidates.JobMatch{}, err
	}
	return visibleMatch(v, s.db.now()), nil
}

func (db *DB) checkMatchKey(ctx context.Context, tx *sql.Tx, v candidates.JobMatch) (string, string, error) {
	key := app.MatchKey(v)
	inverted, jobID, ok := splitMatchKey(key)
	if !ok {
		return "", "", app.ErrConflict
	}
	var stored string
	err := tx.QueryRowContext(ctx, db.stmts.matchVersion, v.UserID, v.JobID).Scan(&stored)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", "", fmt.Errorf("read match key: %w", err)
	}
	if err == nil && stored != inverted {
		return "", "", app.ErrConflict
	}
	return inverted, jobID, nil
}

func (s store) PutMatch(ctx context.Context, v candidates.JobMatch, expected int64) error {
	return s.db.write(ctx, func(tx *sql.Tx) error {
		if err := s.db.writable(ctx, tx); err != nil {
			return err
		}
		if err := v.Validate(); err != nil {
			return fmt.Errorf("match: %w", err)
		}
		inverted, jobID, err := s.db.checkMatchKey(ctx, tx, v)
		if err != nil {
			return err
		}
		now := s.db.now()
		oldRaw, err := s.db.matchRow(ctx, tx, v.UserID, inverted, jobID)
		if err != nil {
			return err
		}
		old := visibleMatch(oldRaw, now)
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
		return s.db.saveMatch(ctx, tx, visibleMatch(v, now), expected)
	})
}

func (s store) ListMatches(ctx context.Context, user string, limit int, cursor string) (app.Page[candidates.JobMatch], error) {
	query := Scope("matches", user)
	after, err := bounds(query, "", "", limit, cursor)
	if err != nil {
		return app.Page[candidates.JobMatch]{}, err
	}
	inverted, jobID := "", ""
	if after != "" {
		var ok bool
		if inverted, jobID, ok = splitMatchKey(after); !ok {
			return app.Page[candidates.JobMatch]{}, app.ErrInvalidCursor
		}
	}
	rows, err := s.db.handle.QueryContext(ctx, s.db.stmts.listMatches, user, inverted, jobID, limit+1)
	if err != nil {
		return app.Page[candidates.JobMatch]{}, fmt.Errorf("list matches: %w", err)
	}
	entries, err := collect(rows, s.db.dialect.scanMatch, func(v candidates.JobMatch) string { return app.MatchKey(v) })
	if err != nil {
		return app.Page[candidates.JobMatch]{}, err
	}
	now := s.db.now()
	return pageOf(query, entries, limit, func(v candidates.JobMatch) (candidates.JobMatch, bool) { return visibleMatch(v, now), true }), nil
}

type transitionRecord struct {
	From            *string
	To              string
	At              int64
	Actor, ActionID string
}

const applicationColumns = "user_id, job_id, state, changed_at, history, version"

func (d Dialect) scanApplication(row scanner) (applications.Application, error) {
	var v applications.Application
	var state string
	changed := d.timeTarget()
	var history sql.NullString
	if err := row.Scan(&v.UserID, &v.JobID, &state, &changed, &history, &v.Version); err != nil {
		return applications.Application{}, err
	}
	var records []transitionRecord
	var dec decoder
	dec.json(history, &records)
	if dec.err != nil {
		return applications.Application{}, dec.err
	}
	v.State, v.ChangedAt = applications.State(state), changed.instant()
	for _, r := range records {
		h := applications.RecordedTransition{To: applications.State(r.To), At: d.DecodeTimestamp(r.At).UTC(), Actor: r.Actor, ActionID: r.ActionID}
		if r.From != nil {
			from := applications.State(*r.From)
			h.From = &from
		}
		v.History = append(v.History, h)
	}
	return v, nil
}

func (d Dialect) applicationValues(e *encoder, v applications.Application) []any {
	records := make([]transitionRecord, 0, len(v.History))
	for _, h := range v.History {
		r := transitionRecord{To: string(h.To), At: d.EncodeTimestamp(h.At), Actor: h.Actor, ActionID: h.ActionID}
		if h.From != nil {
			from := string(*h.From)
			r.From = &from
		}
		records = append(records, r)
	}
	return []any{string(v.State), d.TimeArg(v.ChangedAt), e.json(records)}
}

func (db *DB) applicationRow(ctx context.Context, s session, user, jobID string) (applications.Application, error) {
	v, err := db.dialect.scanApplication(s.QueryRowContext(ctx, db.stmts.selectApplication, user, jobID))
	if errors.Is(err, sql.ErrNoRows) {
		return applications.Application{}, nil
	}
	return v, err
}

func (s store) GetApplication(ctx context.Context, user, job string) (applications.Application, error) {
	v, err := s.db.dialect.scanApplication(s.db.handle.QueryRowContext(ctx, s.db.stmts.getApplication, user, job))
	if errors.Is(err, sql.ErrNoRows) {
		return applications.Application{}, app.ErrNotFound
	}
	return v, err
}

func validApplicationHistory(old, v applications.Application) bool {
	n := len(old.History)
	if len(v.History) != n+1 {
		return false
	}
	if n == 0 {
		return v.History[0].From == nil
	}
	return reflect.DeepEqual(old.History, v.History[:n])
}

func (s store) PutApplication(ctx context.Context, v applications.Application, expected int64) error {
	return s.db.write(ctx, func(tx *sql.Tx) error {
		if err := s.db.writable(ctx, tx); err != nil {
			return err
		}
		if err := v.Validate(); err != nil {
			return fmt.Errorf("application: %w", err)
		}
		old, err := s.db.applicationRow(ctx, tx, v.UserID, v.JobID)
		if err != nil {
			return err
		}
		v.Version = old.Version
		if reflect.DeepEqual(old, v) {
			return nil
		}
		if err := checkVersion(old.Version, expected); err != nil {
			return err
		}
		if !validApplicationHistory(old, v) {
			return app.ErrConflict
		}
		var e encoder
		vals := s.db.dialect.applicationValues(&e, v)
		if e.err != nil {
			return e.err
		}
		return s.db.put(ctx, tx, expected, s.db.stmts.application, vals, v.UserID, v.JobID)
	})
}

func (s store) ListApplications(ctx context.Context, user string, limit int, cursor string) (app.Page[applications.Application], error) {
	query := Scope("applications", user)
	after, err := bounds(query, "", "", limit, cursor)
	if err != nil {
		return app.Page[applications.Application]{}, err
	}
	rows, err := s.db.handle.QueryContext(ctx, s.db.stmts.listApplications, user, after, limit+1)
	if err != nil {
		return app.Page[applications.Application]{}, fmt.Errorf("list applications: %w", err)
	}
	entries, err := collect(rows, s.db.dialect.scanApplication, func(v applications.Application) string { return v.JobID })
	if err != nil {
		return app.Page[applications.Application]{}, err
	}
	return pageOf(query, entries, limit, nil), nil
}

const feedbackColumns = "user_id, job_id, preference, changed_at, action_id, version"

func (d Dialect) scanFeedback(row scanner) (candidates.UserFeedback, error) {
	var v candidates.UserFeedback
	var preference string
	changed := d.timeTarget()
	if err := row.Scan(&v.UserID, &v.JobID, &preference, &changed, &v.ActionID, &v.Version); err != nil {
		return candidates.UserFeedback{}, err
	}
	v.Preference, v.ChangedAt = candidates.Preference(preference), changed.instant()
	return v, nil
}

func (db *DB) feedbackRow(ctx context.Context, s session, user, jobID string) (candidates.UserFeedback, error) {
	v, err := db.dialect.scanFeedback(s.QueryRowContext(ctx, db.stmts.selectFeedback, user, jobID))
	if errors.Is(err, sql.ErrNoRows) {
		return candidates.UserFeedback{}, nil
	}
	return v, err
}

func (s store) GetFeedback(ctx context.Context, user, job string) (candidates.UserFeedback, error) {
	v, err := s.db.dialect.scanFeedback(s.db.handle.QueryRowContext(ctx, s.db.stmts.getFeedback, user, job))
	if errors.Is(err, sql.ErrNoRows) {
		return candidates.UserFeedback{}, app.ErrNotFound
	}
	return v, err
}

func (s store) PutFeedback(ctx context.Context, v candidates.UserFeedback, expected int64) error {
	return s.db.write(ctx, func(tx *sql.Tx) error {
		if err := s.db.writable(ctx, tx); err != nil {
			return err
		}
		if err := v.Validate(); err != nil {
			return fmt.Errorf("feedback: %w", err)
		}
		old, err := s.db.feedbackRow(ctx, tx, v.UserID, v.JobID)
		if err != nil {
			return err
		}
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
		vals := []any{string(v.Preference), s.db.dialect.TimeArg(v.ChangedAt), v.ActionID}
		return s.db.put(ctx, tx, expected, s.db.stmts.feedback, vals, v.UserID, v.JobID)
	})
}

func (s store) ListFeedback(ctx context.Context, user string, limit int, cursor string) (app.Page[candidates.UserFeedback], error) {
	query := Scope("feedback", user)
	after, err := bounds(query, "", "", limit, cursor)
	if err != nil {
		return app.Page[candidates.UserFeedback]{}, err
	}
	rows, err := s.db.handle.QueryContext(ctx, s.db.stmts.listFeedback, user, after, limit+1)
	if err != nil {
		return app.Page[candidates.UserFeedback]{}, fmt.Errorf("list feedback: %w", err)
	}
	entries, err := collect(rows, s.db.dialect.scanFeedback, func(v candidates.UserFeedback) string { return v.JobID })
	if err != nil {
		return app.Page[candidates.UserFeedback]{}, err
	}
	return pageOf(query, entries, limit, nil), nil
}
