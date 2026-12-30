package sqlstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"time"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/domain/jobs"
	"github.com/LESdylan/automate/internal/domain/sources"
)

func live(v jobs.Job, now time.Time) bool {
	return v.Version != 0 && (v.ExpiresAt == nil || now.Before(*v.ExpiresAt)) &&
		(v.ExpiredAt == nil || now.Before(v.ExpiredAt.Add(90*24*time.Hour)))
}

func jobLive(version sql.NullInt64, expires, expired nullTime, now time.Time) bool {
	if !version.Valid || version.Int64 == 0 {
		return false
	}
	if expires.valid && !now.Before(expires.value) {
		return false
	}
	if expired.valid && !now.Before(expired.value.Add(90*24*time.Hour)) {
		return false
	}
	return true
}

const jobColumns = "job_id, external_id, source_id, company_id, company_name, original_application_url, canonical_url, title, excerpt, required_skills, preferred_skills, experience_min_years, experience_max_years, seniority, employment_type, category, languages, location, country, remote_policy, remote_eligibility_restrictions, salary_min, salary_max, currency, salary_period, published_at, provider_updated_at, first_observed_at, last_observed_at, last_updated_at, content_hash, status, expired_at, expires_at, repost_of, possible_duplicate_of, relocation_support, version"

func (d Dialect) scanJob(row scanner) (jobs.Job, error) {
	var v jobs.Job
	var original, canonical, title, excerpt, required, preferred sql.NullString
	var minYears, maxYears sql.NullFloat64
	var seniority, employment, category, languages, location sql.NullString
	var country, remote, restrictions sql.NullString
	var salaryMin, salaryMax, currency, period sql.NullString
	published, providerUpdated, expiredAt, expiresAt := d.timeTarget(), d.timeTarget(), d.timeTarget(), d.timeTarget()
	firstObserved, lastObserved, lastUpdated := d.timeTarget(), d.timeTarget(), d.timeTarget()
	var repost, possible sql.NullString
	var status string
	err := row.Scan(&v.JobID, &v.ExternalID, &v.SourceID, &v.CompanyID, &v.CompanyName,
		&original, &canonical, &title, &excerpt, &required, &preferred,
		&minYears, &maxYears, &seniority, &employment, &category, &languages, &location,
		&country, &remote, &restrictions, &salaryMin, &salaryMax, &currency, &period,
		&published, &providerUpdated, &firstObserved, &lastObserved, &lastUpdated,
		&v.ContentHash, &status, &expiredAt, &expiresAt, &repost, &possible, &v.RelocationSupport, &v.Version)
	if err != nil {
		return jobs.Job{}, err
	}
	var dec decoder
	dec.json(required, &v.RequiredSkills)
	dec.json(preferred, &v.PreferredSkills)
	dec.json(languages, &v.Languages)
	dec.json(location, &v.Location)
	dec.json(restrictions, &v.RemoteEligibilityRestrictions)
	if dec.err != nil {
		return jobs.Job{}, dec.err
	}
	v.OriginalApplicationURL, v.CanonicalURL, v.Title, v.Excerpt = text(original), text(canonical), text(title), text(excerpt)
	v.ExperienceMinYears, v.ExperienceMaxYears = number(minYears), number(maxYears)
	v.Seniority, v.EmploymentType, v.Category = enumPtr[jobs.Seniority](seniority), enumPtr[jobs.EmploymentType](employment), text(category)
	v.Country, v.RemotePolicy = text(country), enumPtr[jobs.RemotePolicy](remote)
	v.SalaryMin, v.SalaryMax, v.Currency, v.SalaryPeriod = text(salaryMin), text(salaryMax), text(currency), enumPtr[jobs.SalaryPeriod](period)
	v.PublishedAt, v.ProviderUpdatedAt = published.instantPtr(), providerUpdated.instantPtr()
	v.FirstObservedAt, v.LastObservedAt, v.LastUpdatedAt = firstObserved.instant(), lastObserved.instant(), lastUpdated.instant()
	v.Status = jobs.Status(status)
	v.ExpiredAt, v.ExpiresAt = expiredAt.instantPtr(), expiresAt.instantPtr()
	v.RepostOf, v.PossibleDuplicateOf = text(repost), text(possible)
	return v, nil
}

func (d Dialect) jobValues(e *encoder, v jobs.Job) []any {
	return []any{
		v.ExternalID, v.SourceID, v.CompanyID, v.CompanyName,
		optionalText(v.OriginalApplicationURL), optionalText(v.CanonicalURL), optionalText(v.Title), optionalText(v.Excerpt),
		e.json(v.RequiredSkills), e.json(v.PreferredSkills),
		optionalNumber(v.ExperienceMinYears), optionalNumber(v.ExperienceMaxYears),
		optionalEnum(v.Seniority), optionalEnum(v.EmploymentType), optionalText(v.Category),
		e.json(v.Languages), e.json(v.Location),
		optionalText(v.Country), optionalEnum(v.RemotePolicy), e.json(v.RemoteEligibilityRestrictions),
		optionalText(v.SalaryMin), optionalText(v.SalaryMax), optionalText(v.Currency), optionalEnum(v.SalaryPeriod),
		d.timePtrArg(v.PublishedAt), d.timePtrArg(v.ProviderUpdatedAt),
		d.TimeArg(v.FirstObservedAt), d.TimeArg(v.LastObservedAt), d.TimeArg(v.LastUpdatedAt),
		v.ContentHash, string(v.Status), d.timePtrArg(v.ExpiredAt), d.timePtrArg(v.ExpiresAt),
		optionalText(v.RepostOf), optionalText(v.PossibleDuplicateOf), v.RelocationSupport,
	}
}

func (db *DB) jobRow(ctx context.Context, s session, query, id string) (jobs.Job, error) {
	v, err := db.dialect.scanJob(s.QueryRowContext(ctx, query, id))
	if errors.Is(err, sql.ErrNoRows) {
		return jobs.Job{}, nil
	}
	return v, err
}

func (db *DB) writeJob(ctx context.Context, s session, v jobs.Job, expected int64) error {
	var e encoder
	vals := db.dialect.jobValues(&e, v)
	if e.err != nil {
		return e.err
	}
	return db.put(ctx, s, expected, db.stmts.job, vals, v.JobID)
}

func prepareJob(old, v jobs.Job, expected int64) (jobs.Job, bool, error) {
	if err := v.Validate(); err != nil {
		return v, false, fmt.Errorf("job: %w", err)
	}
	v.Version = old.Version
	if reflect.DeepEqual(old, v) {
		return old, false, nil
	}
	if err := checkVersion(old.Version, expected); err != nil {
		return v, false, err
	}
	if old.Version != 0 && (old.ExternalID != v.ExternalID || old.SourceID != v.SourceID || !old.FirstObservedAt.Equal(v.FirstObservedAt)) {
		return v, false, app.ErrConflict
	}
	v.Version++
	return v, true, nil
}

func (s store) GetJob(ctx context.Context, id string) (jobs.Job, error) {
	v, err := s.db.jobRow(ctx, s.db.handle, s.db.stmts.getJob, id)
	if err != nil {
		return jobs.Job{}, err
	}
	if !live(v, s.db.now()) {
		return jobs.Job{}, app.ErrNotFound
	}
	return v, nil
}

func (s store) PutJob(ctx context.Context, v jobs.Job, expected int64) error {
	return s.db.write(ctx, func(tx *sql.Tx) error {
		if err := s.db.writable(ctx, tx); err != nil {
			return err
		}
		old, err := s.db.jobRow(ctx, tx, s.db.stmts.getJobLock, v.JobID)
		if err != nil {
			return err
		}
		next, changed, err := prepareJob(old, v, expected)
		if err != nil || !changed {
			return err
		}
		return s.db.writeJob(ctx, tx, next, expected)
	})
}

const memberColumns = "source_id, external_id, job_id, content_hash, state, alias_of, ended_at, pending_match, silent, version"

func (d Dialect) scanMember(row scanner) (sources.Membership, error) {
	var v sources.Membership
	var alias sql.NullString
	ended := d.timeTarget()
	if err := row.Scan(&v.SourceID, &v.ExternalID, &v.JobID, &v.ContentHash, &v.State, &alias, &ended, &v.PendingMatch, &v.Silent, &v.Version); err != nil {
		return sources.Membership{}, err
	}
	v.AliasOf, v.EndedAt = text(alias), ended.instantPtr()
	return v, nil
}

func (d Dialect) memberValues(v sources.Membership) []any {
	return []any{v.JobID, v.ContentHash, v.State, optionalText(v.AliasOf), d.timePtrArg(v.EndedAt), v.PendingMatch, v.Silent}
}

func (db *DB) memberRow(ctx context.Context, s session, sourceID, externalID string) (sources.Membership, error) {
	v, err := db.dialect.scanMember(s.QueryRowContext(ctx, db.stmts.selectMember, sourceID, externalID))
	if errors.Is(err, sql.ErrNoRows) {
		return sources.Membership{}, nil
	}
	return v, err
}

func prepareMember(old, v sources.Membership, expected int64) (sources.Membership, bool, error) {
	if err := v.Validate(); err != nil {
		return v, false, fmt.Errorf("membership: %w", err)
	}
	v.Version = old.Version
	if reflect.DeepEqual(old, v) {
		return old, false, nil
	}
	if err := checkVersion(old.Version, expected); err != nil {
		return v, false, err
	}
	v.Version++
	return v, true, nil
}

func (s store) PutMembership(ctx context.Context, v sources.Membership, expected int64) error {
	return s.db.write(ctx, func(tx *sql.Tx) error {
		if err := s.db.writable(ctx, tx); err != nil {
			return err
		}
		old, err := s.db.memberRow(ctx, tx, v.SourceID, v.ExternalID)
		if err != nil {
			return err
		}
		next, changed, err := prepareMember(old, v, expected)
		if err != nil || !changed {
			return err
		}
		return s.db.put(ctx, tx, expected, s.db.stmts.member, s.db.dialect.memberValues(next), next.SourceID, next.ExternalID)
	})
}

func (s store) ListMemberships(ctx context.Context, id string, limit int, cursor string) (app.Page[sources.Membership], error) {
	query := Scope("members", id)
	after, err := bounds(query, "", "", limit, cursor)
	if err != nil {
		return app.Page[sources.Membership]{}, err
	}
	rows, err := s.db.handle.QueryContext(ctx, s.db.stmts.listMembers, id, after, limit+1)
	if err != nil {
		return app.Page[sources.Membership]{}, fmt.Errorf("list memberships: %w", err)
	}
	entries, err := collect(rows, s.db.dialect.scanMember, func(v sources.Membership) string { return v.ExternalID })
	if err != nil {
		return app.Page[sources.Membership]{}, err
	}
	now := s.db.now()
	return pageOf(query, entries, limit, func(v sources.Membership) (sources.Membership, bool) {
		return v, v.EndedAt == nil || now.Before(v.EndedAt.Add(90*24*time.Hour))
	}), nil
}

func (s store) ListJobMemberships(ctx context.Context, jobID string, limit int, cursor string) (app.Page[sources.Membership], error) {
	query := Scope("jobmembers", jobID)
	after, err := bounds(query, "", "", limit, cursor)
	if err != nil {
		return app.Page[sources.Membership]{}, err
	}
	sourceID, externalID := "", ""
	if after != "" {
		var ok bool
		if sourceID, externalID, ok = splitMemberPointer(after); !ok {
			return app.Page[sources.Membership]{}, app.ErrInvalidCursor
		}
	}
	rows, err := s.db.handle.QueryContext(ctx, s.db.stmts.listJobMembers, jobID, sourceID, externalID, limit+1)
	if err != nil {
		return app.Page[sources.Membership]{}, fmt.Errorf("list job memberships: %w", err)
	}
	entries, err := collect(rows, s.db.dialect.scanMember, func(v sources.Membership) string { return memberPointer(v) })
	if err != nil {
		return app.Page[sources.Membership]{}, err
	}
	now := s.db.now()
	return pageOf(query, entries, limit, func(v sources.Membership) (sources.Membership, bool) {
		return v, v.EndedAt == nil || now.Before(v.EndedAt.Add(90*24*time.Hour))
	}), nil
}

type dedupBucket struct{ kind, hash string }

func bucket(k jobs.DedupKey) dedupBucket { return dedupBucket{k.Kind, k.Hash} }

func (db *DB) dedupRow(ctx context.Context, s session, k jobs.DedupKey) (jobs.DedupKey, error) {
	var v jobs.DedupKey
	err := s.QueryRowContext(ctx, db.stmts.selectDedup, k.Kind, k.Hash, k.JobID).Scan(&v.Kind, &v.Hash, &v.JobID, &v.Version)
	if errors.Is(err, sql.ErrNoRows) {
		return jobs.DedupKey{}, nil
	}
	return v, err
}

func checkKey(old, k jobs.DedupKey, expected int64, remove bool) error {
	if err := k.Validate(); err != nil {
		return fmt.Errorf("dedup key: %w", err)
	}
	if remove && old.Version == 0 {
		return app.ErrConflict
	}
	if !remove && old.Version != 0 && expected == 0 {
		return nil
	}
	return checkVersion(old.Version, expected)
}

func (db *DB) addDedup(ctx context.Context, s session, k jobs.DedupKey) error {
	return written(db.exec(ctx, s, db.stmts.upsertDedup, k.Kind, k.Hash, k.JobID))
}

func (db *DB) removeDedup(ctx context.Context, s session, k jobs.DedupKey) error {
	return written(db.exec(ctx, s, db.stmts.deleteDedup, k.Kind, k.Hash, k.JobID))
}

func (s store) ListDedup(ctx context.Context, kind, hash string, limit int, cursor string) (app.Page[jobs.DedupKey], error) {
	query := Scope("dedup", kind, hash)
	after, err := bounds(query, "", "", limit, cursor)
	if err != nil {
		return app.Page[jobs.DedupKey]{}, err
	}
	rows, err := s.db.handle.QueryContext(ctx, s.db.stmts.listDedup, kind, hash, after, limit+1)
	if err != nil {
		return app.Page[jobs.DedupKey]{}, fmt.Errorf("list dedup keys: %w", err)
	}
	now := s.db.now()
	visible := map[string]bool{}
	entries, err := collect(rows, func(row scanner) (jobs.DedupKey, error) {
		var k jobs.DedupKey
		var version sql.NullInt64
		expires, expired := s.db.dialect.timeTarget(), s.db.dialect.timeTarget()
		if err := row.Scan(&k.Kind, &k.Hash, &k.JobID, &k.Version, &version, &expires, &expired); err != nil {
			return jobs.DedupKey{}, err
		}
		visible[k.JobID] = jobLive(version, expires, expired, now)
		return k, nil
	}, func(k jobs.DedupKey) string { return k.JobID })
	if err != nil {
		return app.Page[jobs.DedupKey]{}, err
	}
	return pageOf(query, entries, limit, func(k jobs.DedupKey) (jobs.DedupKey, bool) { return k, visible[k.JobID] }), nil
}

func (s store) PutDedup(ctx context.Context, k jobs.DedupKey, expected int64) error {
	return s.db.write(ctx, func(tx *sql.Tx) error {
		if err := s.db.writable(ctx, tx); err != nil {
			return err
		}
		old, err := s.db.dedupRow(ctx, tx, k)
		if err != nil {
			return err
		}
		if err := checkKey(old, k, expected, false); err != nil {
			return err
		}
		job, err := s.db.jobRow(ctx, tx, s.db.stmts.getJobLock, k.JobID)
		if err != nil {
			return err
		}
		if !live(job, s.db.now()) {
			return app.ErrNotFound
		}
		return s.db.addDedup(ctx, tx, k)
	})
}

func (s store) DeleteDedup(ctx context.Context, k jobs.DedupKey, expected int64) error {
	return s.db.write(ctx, func(tx *sql.Tx) error {
		if err := s.db.writable(ctx, tx); err != nil {
			return err
		}
		old, err := s.db.dedupRow(ctx, tx, k)
		if err != nil {
			return err
		}
		if err := checkKey(old, k, expected, true); err != nil {
			return err
		}
		return s.db.removeDedup(ctx, tx, k)
	})
}

func (db *DB) validateDeltaKeyGroup(ctx context.Context, tx *sql.Tx, jobID string, keys []jobs.DedupKey, remove bool, seen map[dedupBucket]bool) (bool, error) {
	added := false
	for _, k := range keys {
		if k.JobID != jobID || seen[bucket(k)] {
			return false, app.ErrConflict
		}
		seen[bucket(k)] = true
		old, err := db.dedupRow(ctx, tx, k)
		if err != nil {
			return false, err
		}
		if err := checkKey(old, k, k.Version, remove); err != nil {
			return false, err
		}
		if old.Version == 0 {
			added = true
		}
	}
	return added, nil
}

func (db *DB) validateDeltaKeys(ctx context.Context, tx *sql.Tx, jobID string, d app.JobDelta) (bool, error) {
	changed := len(d.Remove) > 0
	seen := make(map[dedupBucket]bool)
	for _, group := range []struct {
		keys   []jobs.DedupKey
		remove bool
	}{{d.Remove, true}, {d.Add, false}} {
		added, err := db.validateDeltaKeyGroup(ctx, tx, jobID, group.keys, group.remove, seen)
		if err != nil {
			return false, err
		}
		if added {
			changed = true
		}
	}
	return changed, nil
}

type deltaState struct {
	oldJob        jobs.Job
	job           jobs.Job
	jobChanged    bool
	oldMember     sources.Membership
	member        sources.Membership
	memberChanged bool
}

func (db *DB) writeDelta(ctx context.Context, tx *sql.Tx, state deltaState, d app.JobDelta) error {
	if state.jobChanged {
		if err := db.writeJob(ctx, tx, state.job, state.oldJob.Version); err != nil {
			return err
		}
	}
	if state.memberChanged {
		if err := db.put(ctx, tx, state.oldMember.Version, db.stmts.member, db.dialect.memberValues(state.member), state.member.SourceID, state.member.ExternalID); err != nil {
			return err
		}
	}
	for _, k := range d.Remove {
		if err := db.removeDedup(ctx, tx, k); err != nil {
			return err
		}
	}
	for _, k := range d.Add {
		if err := db.addDedup(ctx, tx, k); err != nil {
			return err
		}
	}
	return nil
}

func (db *DB) applyDeltaTx(ctx context.Context, tx *sql.Tx, d app.JobDelta) error {
	j, m := d.Job, d.Member
	if j.JobID != m.JobID || j.SourceID != m.SourceID || j.ExternalID != m.ExternalID {
		return app.ErrConflict
	}
	oldJob, err := db.jobRow(ctx, tx, db.stmts.getJobLock, j.JobID)
	if err != nil {
		return err
	}
	oldMember, err := db.memberRow(ctx, tx, m.SourceID, m.ExternalID)
	if err != nil {
		return err
	}
	job, jobChanged, err := prepareJob(oldJob, j, j.Version)
	if err != nil {
		return err
	}
	member, memberChanged, err := prepareMember(oldMember, m, m.Version)
	if err != nil {
		return err
	}
	keysChanged, err := db.validateDeltaKeys(ctx, tx, j.JobID, d)
	if err != nil {
		return err
	}
	if !jobChanged && !memberChanged && !keysChanged {
		return nil
	}
	if oldMember.Version != m.Version || oldJob.Version != j.Version {
		return app.ErrConflict
	}
	return db.writeDelta(ctx, tx, deltaState{oldJob: oldJob, job: job, jobChanged: jobChanged, oldMember: oldMember, member: member, memberChanged: memberChanged}, d)
}

func (s store) ApplyDelta(ctx context.Context, d app.JobDelta) error {
	return s.db.write(ctx, func(tx *sql.Tx) error {
		if err := s.db.writable(ctx, tx); err != nil {
			return err
		}
		return s.db.applyDeltaTx(ctx, tx, d)
	})
}
