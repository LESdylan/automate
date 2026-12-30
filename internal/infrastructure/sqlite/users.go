package sqlite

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

const insertUser = "INSERT INTO users (" + userColumns + ") VALUES (?, ?, ?, ?, 1) ON CONFLICT(user_id) DO UPDATE SET telegram_user_id = excluded.telegram_user_id, chat_id = excluded.chat_id, enabled = excluded.enabled, version = 1 WHERE users.version = 0"

const updateUser = "UPDATE users SET telegram_user_id = ?, chat_id = ?, enabled = ?, version = version + 1 WHERE user_id = ? AND version = ?"

func (s store) GetUser(ctx context.Context, id string) (candidates.User, error) {
	var v candidates.User
	var chat sql.NullString
	err := s.db.handle.QueryRowContext(ctx, sqlSelect+userColumns+" FROM users WHERE user_id = ?", id).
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
		current, err := versionOf(ctx, tx, "SELECT version FROM users WHERE user_id = ?", v.UserID)
		if err != nil {
			return err
		}
		if err := checkVersion(current, expected); err != nil {
			return err
		}
		return put(ctx, tx, expected, insertUser, updateUser, []any{v.TelegramUserID, optionalText(v.ChatID), v.Enabled}, v.UserID)
	})
}

const profileColumns = "user_id, categories, titles, skills, experience_years, seniority, languages, countries, remote_eligibility, accepted_seniority_levels, skill_aliases, version"

const insertProfile = "INSERT INTO candidate_profiles (" + profileColumns + ") VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1) ON CONFLICT(user_id) DO UPDATE SET categories = excluded.categories, titles = excluded.titles, skills = excluded.skills, experience_years = excluded.experience_years, seniority = excluded.seniority, languages = excluded.languages, countries = excluded.countries, remote_eligibility = excluded.remote_eligibility, accepted_seniority_levels = excluded.accepted_seniority_levels, skill_aliases = excluded.skill_aliases, version = 1 WHERE candidate_profiles.version = 0"

const updateProfile = "UPDATE candidate_profiles SET categories = ?, titles = ?, skills = ?, experience_years = ?, seniority = ?, languages = ?, countries = ?, remote_eligibility = ?, accepted_seniority_levels = ?, skill_aliases = ?, version = version + 1 WHERE user_id = ? AND version = ?"

func scanProfile(row scanner) (candidates.CandidateProfile, error) {
	var v candidates.CandidateProfile
	var categories, titles, skills, languages, countries, remote, levels, aliases sql.NullString
	var years sql.NullFloat64
	var seniority sql.NullString
	if err := row.Scan(&v.UserID, &categories, &titles, &skills, &years, &seniority, &languages, &countries, &remote, &levels, &aliases, &v.Version); err != nil {
		return candidates.CandidateProfile{}, err
	}
	var d decoder
	d.json(levels, &v.AcceptedSeniorityLevels)
	d.json(aliases, &v.SkillAliases)
	d.json(categories, &v.Categories)
	d.json(titles, &v.Titles)
	d.json(skills, &v.Skills)
	d.json(languages, &v.Languages)
	d.json(countries, &v.Countries)
	d.json(remote, &v.RemoteEligibility)
	v.ExperienceYears, v.Seniority = number(years), text(seniority)
	return v, d.err
}

func (s store) GetProfile(ctx context.Context, id string) (candidates.CandidateProfile, error) {
	v, err := scanProfile(s.db.handle.QueryRowContext(ctx, sqlSelect+profileColumns+" FROM candidate_profiles WHERE user_id = ?", id))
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
		current, err := versionOf(ctx, tx, "SELECT version FROM candidate_profiles WHERE user_id = ?", v.UserID)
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
			optionalText(v.Seniority), e.json(v.Languages), e.json(v.Countries), e.json(v.RemoteEligibility), e.json(v.AcceptedSeniorityLevels), e.json(v.SkillAliases)}
		if e.err != nil {
			return e.err
		}
		return put(ctx, tx, expected, insertProfile, updateProfile, vals, v.UserID)
	})
}

const preferencesColumns = "user_id, company_ids, employment_types, locations, remote_policies, hard_dimensions, weights, threshold, alerts_enabled, excluded_company_ids, excluded_title_keywords, accepts_relocation, version"

const insertPreferences = "INSERT INTO user_preferences (" + preferencesColumns + ") VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1) ON CONFLICT(user_id) DO UPDATE SET company_ids = excluded.company_ids, employment_types = excluded.employment_types, locations = excluded.locations, remote_policies = excluded.remote_policies, hard_dimensions = excluded.hard_dimensions, weights = excluded.weights, threshold = excluded.threshold, alerts_enabled = excluded.alerts_enabled, excluded_company_ids = excluded.excluded_company_ids, excluded_title_keywords = excluded.excluded_title_keywords, accepts_relocation = excluded.accepts_relocation, version = 1 WHERE user_preferences.version = 0"

const updatePreferences = "UPDATE user_preferences SET company_ids = ?, employment_types = ?, locations = ?, remote_policies = ?, hard_dimensions = ?, weights = ?, threshold = ?, alerts_enabled = ?, excluded_company_ids = ?, excluded_title_keywords = ?, accepts_relocation = ?, version = version + 1 WHERE user_id = ? AND version = ?"

func scanPreferences(row scanner) (candidates.UserPreferences, error) {
	var v candidates.UserPreferences
	var companies, employment, locations, remote, hard, weights, excluded, keywords sql.NullString
	if err := row.Scan(&v.UserID, &companies, &employment, &locations, &remote, &hard, &weights, &v.Threshold, &v.AlertsEnabled, &excluded, &keywords, &v.AcceptsRelocation, &v.Version); err != nil {
		return candidates.UserPreferences{}, err
	}
	var d decoder
	d.json(excluded, &v.ExcludedCompanyIDs)
	d.json(keywords, &v.ExcludedTitleKeywords)
	d.json(companies, &v.CompanyIDs)
	d.json(employment, &v.EmploymentTypes)
	d.json(locations, &v.Locations)
	d.json(remote, &v.RemotePolicies)
	d.json(hard, &v.HardDimensions)
	d.json(weights, &v.Weights)
	return v, d.err
}

func (s store) GetPreferences(ctx context.Context, id string) (candidates.UserPreferences, error) {
	v, err := scanPreferences(s.db.handle.QueryRowContext(ctx, sqlSelect+preferencesColumns+" FROM user_preferences WHERE user_id = ?", id))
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
		current, err := versionOf(ctx, tx, "SELECT version FROM user_preferences WHERE user_id = ?", v.UserID)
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
			e.json(v.HardDimensions), e.json(v.Weights), v.Threshold, v.AlertsEnabled, e.json(v.ExcludedCompanyIDs), e.json(v.ExcludedTitleKeywords), v.AcceptsRelocation}
		if e.err != nil {
			return e.err
		}
		return put(ctx, tx, expected, insertPreferences, updatePreferences, vals, v.UserID)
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

func recordOf(n candidates.Notification) noticeRecord {
	r := noticeRecord{ID: n.ID, UserID: n.UserID, JobID: n.JobID, ChatID: n.ChatID,
		CreatedAt: n.CreatedAt.UnixMilli(), Status: n.Status, ExpiresAt: n.ExpiresAt.UnixMilli(), Version: n.Version}
	if n.NotifiedAt != nil {
		at := n.NotifiedAt.UnixMilli()
		r.NotifiedAt = &at
	}
	return r
}

func (r noticeRecord) notification() candidates.Notification {
	n := candidates.Notification{ID: r.ID, UserID: r.UserID, JobID: r.JobID, ChatID: r.ChatID,
		CreatedAt: time.UnixMilli(r.CreatedAt).UTC(), Status: r.Status, ExpiresAt: time.UnixMilli(r.ExpiresAt).UTC(), Version: r.Version}
	if r.NotifiedAt != nil {
		at := time.UnixMilli(*r.NotifiedAt).UTC()
		n.NotifiedAt = &at
	}
	return n
}

const matchColumns = "user_id, inverted_time, job_id, job_hash, profile_version, preferences_version, verdicts, score, rejected, explanation, matched_skills, missing_skills, intent_id, notification, version"

const insertMatch = "INSERT INTO job_matches (" + matchColumns + ") VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT(user_id, inverted_time, job_id) DO UPDATE SET job_hash = excluded.job_hash, profile_version = excluded.profile_version, preferences_version = excluded.preferences_version, verdicts = excluded.verdicts, score = excluded.score, rejected = excluded.rejected, explanation = excluded.explanation, matched_skills = excluded.matched_skills, missing_skills = excluded.missing_skills, intent_id = excluded.intent_id, notification = excluded.notification, version = excluded.version WHERE job_matches.version = excluded.version - 1"

const updateMatch = "UPDATE job_matches SET job_hash = ?, profile_version = ?, preferences_version = ?, verdicts = ?, score = ?, rejected = ?, explanation = ?, matched_skills = ?, missing_skills = ?, intent_id = ?, notification = ?, version = version + 1 WHERE user_id = ? AND inverted_time = ? AND job_id = ? AND version = ?"

func scanMatch(row scanner) (candidates.JobMatch, error) {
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
	var d decoder
	d.json(verdicts, &v.Verdicts)
	d.json(matched, &v.MatchedSkills)
	d.json(missing, &v.MissingSkills)
	if notice.Valid {
		var r noticeRecord
		d.json(notice, &r)
		n := r.notification()
		v.Notification = &n
	}
	if d.err != nil {
		return candidates.JobMatch{}, d.err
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

func matchValues(e *encoder, v candidates.JobMatch) []any {
	var notice any
	if v.Notification != nil {
		notice = e.json(recordOf(*v.Notification))
	}
	return []any{v.JobHash, v.ProfileVersion, v.PreferencesVersion, e.json(v.Verdicts), v.Score, v.Rejected,
		v.Explanation, e.json(v.MatchedSkills), e.json(v.MissingSkills), optionalText(v.IntentID), notice}
}

func matchRow(ctx context.Context, s session, user, inverted, jobID string) (candidates.JobMatch, error) {
	v, err := scanMatch(s.QueryRowContext(ctx, sqlSelect+matchColumns+" FROM job_matches WHERE user_id = ? AND inverted_time = ? AND job_id = ?", user, inverted, jobID))
	if errors.Is(err, sql.ErrNoRows) {
		return candidates.JobMatch{}, nil
	}
	return v, err
}

func saveMatch(ctx context.Context, s session, v candidates.JobMatch, expected int64) error {
	inverted, jobID, ok := splitMatchKey(app.MatchKey(v))
	if !ok {
		return app.ErrConflict
	}
	var e encoder
	vals := matchValues(&e, v)
	if e.err != nil {
		return e.err
	}
	if expected == 0 {
		args := append([]any{v.UserID, inverted, jobID}, vals...)
		return written(exec(ctx, s, insertMatch, append(args, v.Version)...))
	}
	return written(exec(ctx, s, updateMatch, append(append(slices.Clone(vals), v.UserID, inverted, jobID), expected)...))
}

func (s store) GetMatch(ctx context.Context, user, key string) (candidates.JobMatch, error) {
	inverted, jobID, ok := splitMatchKey(key)
	if !ok {
		return candidates.JobMatch{}, app.ErrNotFound
	}
	v, err := scanMatch(s.db.handle.QueryRowContext(ctx, sqlSelect+matchColumns+" FROM job_matches WHERE user_id = ? AND inverted_time = ? AND job_id = ?", user, inverted, jobID))
	if errors.Is(err, sql.ErrNoRows) {
		return candidates.JobMatch{}, app.ErrNotFound
	}
	if err != nil {
		return candidates.JobMatch{}, err
	}
	return visibleMatch(v, s.db.now()), nil
}

func (s store) GetMatchByJob(ctx context.Context, user, job string) (candidates.JobMatch, error) {
	v, err := scanMatch(s.db.handle.QueryRowContext(ctx, sqlSelect+matchColumns+" FROM job_matches WHERE user_id = ? AND job_id = ?", user, job))
	if errors.Is(err, sql.ErrNoRows) {
		return candidates.JobMatch{}, app.ErrNotFound
	}
	if err != nil {
		return candidates.JobMatch{}, err
	}
	return visibleMatch(v, s.db.now()), nil
}

func checkMatchKey(ctx context.Context, tx *sql.Tx, v candidates.JobMatch) (string, string, error) {
	key := app.MatchKey(v)
	inverted, jobID, ok := splitMatchKey(key)
	if !ok {
		return "", "", app.ErrConflict
	}
	var stored string
	err := tx.QueryRowContext(ctx, "SELECT inverted_time FROM job_matches WHERE user_id = ? AND job_id = ?", v.UserID, v.JobID).Scan(&stored)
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
		inverted, jobID, err := checkMatchKey(ctx, tx, v)
		if err != nil {
			return err
		}
		now := s.db.now()
		oldRaw, err := matchRow(ctx, tx, v.UserID, inverted, jobID)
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
		return saveMatch(ctx, tx, visibleMatch(v, now), expected)
	})
}

func (s store) ListMatches(ctx context.Context, user string, limit int, cursor string) (app.Page[candidates.JobMatch], error) {
	query := scope("matches", user)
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
	rows, err := s.db.handle.QueryContext(ctx, sqlSelect+matchColumns+" FROM job_matches WHERE user_id = ? AND (inverted_time, job_id) > (?, ?) ORDER BY inverted_time, job_id LIMIT ?", user, inverted, jobID, limit+1)
	if err != nil {
		return app.Page[candidates.JobMatch]{}, fmt.Errorf("list matches: %w", err)
	}
	entries, err := collect(rows, scanMatch, func(v candidates.JobMatch) string { return app.MatchKey(v) })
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

const insertApplication = "INSERT INTO applications (" + applicationColumns + ") VALUES (?, ?, ?, ?, ?, 1) ON CONFLICT(user_id, job_id) DO UPDATE SET state = excluded.state, changed_at = excluded.changed_at, history = excluded.history, version = 1 WHERE applications.version = 0"

const updateApplication = "UPDATE applications SET state = ?, changed_at = ?, history = ?, version = version + 1 WHERE user_id = ? AND job_id = ? AND version = ?"

func scanApplication(row scanner) (applications.Application, error) {
	var v applications.Application
	var state string
	var changed sql.NullInt64
	var history sql.NullString
	if err := row.Scan(&v.UserID, &v.JobID, &state, &changed, &history, &v.Version); err != nil {
		return applications.Application{}, err
	}
	var records []transitionRecord
	var d decoder
	d.json(history, &records)
	if d.err != nil {
		return applications.Application{}, d.err
	}
	v.State, v.ChangedAt = applications.State(state), instant(changed)
	for _, r := range records {
		h := applications.RecordedTransition{To: applications.State(r.To), At: time.UnixMilli(r.At).UTC(), Actor: r.Actor, ActionID: r.ActionID}
		if r.From != nil {
			from := applications.State(*r.From)
			h.From = &from
		}
		v.History = append(v.History, h)
	}
	return v, nil
}

func applicationValues(e *encoder, v applications.Application) []any {
	records := make([]transitionRecord, 0, len(v.History))
	for _, h := range v.History {
		r := transitionRecord{To: string(h.To), At: h.At.UnixMilli(), Actor: h.Actor, ActionID: h.ActionID}
		if h.From != nil {
			from := string(*h.From)
			r.From = &from
		}
		records = append(records, r)
	}
	return []any{string(v.State), milliseconds(v.ChangedAt), e.json(records)}
}

func applicationRow(ctx context.Context, s session, user, jobID string) (applications.Application, error) {
	v, err := scanApplication(s.QueryRowContext(ctx, sqlSelect+applicationColumns+" FROM applications WHERE user_id = ? AND job_id = ?", user, jobID))
	if errors.Is(err, sql.ErrNoRows) {
		return applications.Application{}, nil
	}
	return v, err
}

func (s store) GetApplication(ctx context.Context, user, job string) (applications.Application, error) {
	v, err := scanApplication(s.db.handle.QueryRowContext(ctx, sqlSelect+applicationColumns+" FROM applications WHERE user_id = ? AND job_id = ?", user, job))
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
		old, err := applicationRow(ctx, tx, v.UserID, v.JobID)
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
		vals := applicationValues(&e, v)
		if e.err != nil {
			return e.err
		}
		return put(ctx, tx, expected, insertApplication, updateApplication, vals, v.UserID, v.JobID)
	})
}

func (s store) ListApplications(ctx context.Context, user string, limit int, cursor string) (app.Page[applications.Application], error) {
	query := scope("applications", user)
	after, err := bounds(query, "", "", limit, cursor)
	if err != nil {
		return app.Page[applications.Application]{}, err
	}
	rows, err := s.db.handle.QueryContext(ctx, sqlSelect+applicationColumns+" FROM applications WHERE user_id = ? AND job_id > ? ORDER BY job_id LIMIT ?", user, after, limit+1)
	if err != nil {
		return app.Page[applications.Application]{}, fmt.Errorf("list applications: %w", err)
	}
	entries, err := collect(rows, scanApplication, func(v applications.Application) string { return v.JobID })
	if err != nil {
		return app.Page[applications.Application]{}, err
	}
	return pageOf(query, entries, limit, nil), nil
}

const feedbackColumns = "user_id, job_id, preference, changed_at, action_id, version"

const insertFeedback = "INSERT INTO user_feedback (" + feedbackColumns + ") VALUES (?, ?, ?, ?, ?, 1) ON CONFLICT(user_id, job_id) DO UPDATE SET preference = excluded.preference, changed_at = excluded.changed_at, action_id = excluded.action_id, version = 1 WHERE user_feedback.version = 0"

const updateFeedback = "UPDATE user_feedback SET preference = ?, changed_at = ?, action_id = ?, version = version + 1 WHERE user_id = ? AND job_id = ? AND version = ?"

func scanFeedback(row scanner) (candidates.UserFeedback, error) {
	var v candidates.UserFeedback
	var preference string
	var changed sql.NullInt64
	if err := row.Scan(&v.UserID, &v.JobID, &preference, &changed, &v.ActionID, &v.Version); err != nil {
		return candidates.UserFeedback{}, err
	}
	v.Preference, v.ChangedAt = candidates.Preference(preference), instant(changed)
	return v, nil
}

func feedbackRow(ctx context.Context, s session, user, jobID string) (candidates.UserFeedback, error) {
	v, err := scanFeedback(s.QueryRowContext(ctx, sqlSelect+feedbackColumns+" FROM user_feedback WHERE user_id = ? AND job_id = ?", user, jobID))
	if errors.Is(err, sql.ErrNoRows) {
		return candidates.UserFeedback{}, nil
	}
	return v, err
}

func (s store) GetFeedback(ctx context.Context, user, job string) (candidates.UserFeedback, error) {
	v, err := scanFeedback(s.db.handle.QueryRowContext(ctx, sqlSelect+feedbackColumns+" FROM user_feedback WHERE user_id = ? AND job_id = ?", user, job))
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
		old, err := feedbackRow(ctx, tx, v.UserID, v.JobID)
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
		vals := []any{string(v.Preference), milliseconds(v.ChangedAt), v.ActionID}
		return put(ctx, tx, expected, insertFeedback, updateFeedback, vals, v.UserID, v.JobID)
	})
}

func (s store) ListFeedback(ctx context.Context, user string, limit int, cursor string) (app.Page[candidates.UserFeedback], error) {
	query := scope("feedback", user)
	after, err := bounds(query, "", "", limit, cursor)
	if err != nil {
		return app.Page[candidates.UserFeedback]{}, err
	}
	rows, err := s.db.handle.QueryContext(ctx, sqlSelect+feedbackColumns+" FROM user_feedback WHERE user_id = ? AND job_id > ? ORDER BY job_id LIMIT ?", user, after, limit+1)
	if err != nil {
		return app.Page[candidates.UserFeedback]{}, fmt.Errorf("list feedback: %w", err)
	}
	entries, err := collect(rows, scanFeedback, func(v candidates.UserFeedback) string { return v.JobID })
	if err != nil {
		return app.Page[candidates.UserFeedback]{}, err
	}
	return pageOf(query, entries, limit, nil), nil
}
