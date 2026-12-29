package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"slices"

	app "github.com/univers42/jobRadar42/internal/application"
	"github.com/univers42/jobRadar42/internal/domain/sources"
)

type scanner interface{ Scan(dest ...any) error }

func checkVersion(got, expected int64) error {
	if got != expected || got == math.MaxInt64 {
		return app.ErrConflict
	}
	return nil
}

func versionOf(ctx context.Context, s session, query string, args ...any) (int64, error) {
	var version int64
	err := s.QueryRowContext(ctx, query, args...).Scan(&version)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("read version: %w", err)
	}
	return version, nil
}

func put(ctx context.Context, s session, expected int64, insert, update string, vals []any, key ...any) error {
	if expected == 0 {
		return written(exec(ctx, s, insert, append(slices.Clone(key), vals...)...))
	}
	return written(exec(ctx, s, update, append(append(slices.Clone(vals), key...), expected)...))
}

func collect[T any](rows *sql.Rows, scan func(scanner) (T, error), key func(T) string) ([]entry[T], error) {
	defer func() { _ = rows.Close() }()
	var out []entry[T]
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, entry[T]{key: key(v), value: v})
	}
	return out, rows.Err()
}

const sourceColumns = "source_id, company_id, company_name, provider, token, host, board_url, geographic_coverage, enabled, priority, state, access_restrictions, last_successful_at, last_attempted_at, next_scheduled_at, polling_interval, failure_count, relevant_job_rate, publication_frequency, reliability, ranked_at, cooldown_until, baseline_complete, sync_pending, cache_pages, cache_snapshot_hash, version"

const insertSource = "INSERT INTO sources (" + sourceColumns + ") VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1) ON CONFLICT(source_id) DO UPDATE SET company_id = excluded.company_id, company_name = excluded.company_name, provider = excluded.provider, token = excluded.token, host = excluded.host, board_url = excluded.board_url, geographic_coverage = excluded.geographic_coverage, enabled = excluded.enabled, priority = excluded.priority, state = excluded.state, access_restrictions = excluded.access_restrictions, last_successful_at = excluded.last_successful_at, last_attempted_at = excluded.last_attempted_at, next_scheduled_at = excluded.next_scheduled_at, polling_interval = excluded.polling_interval, failure_count = excluded.failure_count, relevant_job_rate = excluded.relevant_job_rate, publication_frequency = excluded.publication_frequency, reliability = excluded.reliability, ranked_at = excluded.ranked_at, cooldown_until = excluded.cooldown_until, baseline_complete = excluded.baseline_complete, sync_pending = excluded.sync_pending, cache_pages = excluded.cache_pages, cache_snapshot_hash = excluded.cache_snapshot_hash, version = 1 WHERE sources.version = 0"

const updateSource = "UPDATE sources SET company_id = ?, company_name = ?, provider = ?, token = ?, host = ?, board_url = ?, geographic_coverage = ?, enabled = ?, priority = ?, state = ?, access_restrictions = ?, last_successful_at = ?, last_attempted_at = ?, next_scheduled_at = ?, polling_interval = ?, failure_count = ?, relevant_job_rate = ?, publication_frequency = ?, reliability = ?, ranked_at = ?, cooldown_until = ?, baseline_complete = ?, sync_pending = ?, cache_pages = ?, cache_snapshot_hash = ?, version = version + 1 WHERE source_id = ? AND version = ?"

func scanSource(row scanner) (sources.Source, error) {
	var v sources.Source
	var provider, priority, state string
	var coverage, restrictions, pages, snapshot sql.NullString
	var lastSuccessful, lastAttempted, nextScheduled, ranked, cooldown sql.NullInt64
	var rate, frequency, reliability sql.NullFloat64
	err := row.Scan(&v.SourceID, &v.CompanyID, &v.CompanyName, &provider, &v.Token, &v.Host, &v.BoardURL,
		&coverage, &v.Enabled, &priority, &state, &restrictions,
		&lastSuccessful, &lastAttempted, &nextScheduled, &v.PollingInterval, &v.FailureCount,
		&rate, &frequency, &reliability, &ranked, &cooldown,
		&v.BaselineComplete, &v.SyncPending, &pages, &snapshot, &v.Version)
	if err != nil {
		return sources.Source{}, err
	}
	var d decoder
	d.json(coverage, &v.GeographicCoverage)
	d.json(restrictions, &v.AccessRestrictions)
	d.json(pages, &v.Cache.Pages)
	if d.err != nil {
		return sources.Source{}, d.err
	}
	v.Provider, v.Priority, v.State = sources.Provider(provider), sources.Priority(priority), sources.State(state)
	v.LastSuccessfulAt, v.LastAttemptedAt, v.NextScheduledAt = instantPtr(lastSuccessful), instantPtr(lastAttempted), instantPtr(nextScheduled)
	v.RelevantJobRate, v.PublicationFrequency, v.Reliability = number(rate), number(frequency), number(reliability)
	v.RankedAt, v.CooldownUntil = instantPtr(ranked), instantPtr(cooldown)
	v.Cache.SnapshotHash = text(snapshot)
	return v, nil
}

func sourceValues(e *encoder, v sources.Source) []any {
	return []any{
		v.CompanyID, v.CompanyName, string(v.Provider), v.Token, v.Host, v.BoardURL,
		e.json(v.GeographicCoverage), v.Enabled, string(v.Priority), string(v.State), e.json(v.AccessRestrictions),
		millisecondsPtr(v.LastSuccessfulAt), millisecondsPtr(v.LastAttemptedAt), millisecondsPtr(v.NextScheduledAt),
		int64(v.PollingInterval), v.FailureCount,
		optionalNumber(v.RelevantJobRate), optionalNumber(v.PublicationFrequency), optionalNumber(v.Reliability),
		millisecondsPtr(v.RankedAt), millisecondsPtr(v.CooldownUntil),
		v.BaselineComplete, v.SyncPending, e.json(v.Cache.Pages), optionalText(v.Cache.SnapshotHash),
	}
}

func (s store) GetSource(ctx context.Context, id string) (sources.Source, error) {
	row := s.db.handle.QueryRowContext(ctx, "SELECT "+sourceColumns+" FROM sources WHERE source_id = ?", id)
	v, err := scanSource(row)
	if errors.Is(err, sql.ErrNoRows) {
		return sources.Source{}, app.ErrNotFound
	}
	return v, err
}

func (s store) PutSource(ctx context.Context, v sources.Source, expected int64) error {
	return s.db.write(ctx, func(tx *sql.Tx) error {
		if err := s.db.writable(ctx, tx); err != nil {
			return err
		}
		current, err := versionOf(ctx, tx, "SELECT version FROM sources WHERE source_id = ?", v.SourceID)
		if err != nil {
			return err
		}
		if err := checkVersion(current, expected); err != nil {
			return err
		}
		if err := v.Validate(); err != nil {
			return fmt.Errorf("source: %w", err)
		}
		var e encoder
		vals := sourceValues(&e, v)
		if e.err != nil {
			return e.err
		}
		return put(ctx, tx, expected, insertSource, updateSource, vals, v.SourceID)
	})
}

func (s store) ListSources(ctx context.Context, limit int, cursor string) (app.Page[sources.Source], error) {
	query := scope("sources")
	after, err := bounds(query, "", "", limit, cursor)
	if err != nil {
		return app.Page[sources.Source]{}, err
	}
	rows, err := s.db.handle.QueryContext(ctx, "SELECT "+sourceColumns+" FROM sources WHERE source_id > ? ORDER BY source_id LIMIT ?", after, limit+1)
	if err != nil {
		return app.Page[sources.Source]{}, fmt.Errorf("list sources: %w", err)
	}
	entries, err := collect(rows, scanSource, func(v sources.Source) string { return v.SourceID })
	if err != nil {
		return app.Page[sources.Source]{}, err
	}
	return pageOf(query, entries, limit, nil), nil
}

const companyColumns = "company_id, name, countries, restrictions, version"

const insertCompany = "INSERT INTO companies (" + companyColumns + ") VALUES (?, ?, ?, ?, 1) ON CONFLICT(company_id) DO UPDATE SET name = excluded.name, countries = excluded.countries, restrictions = excluded.restrictions, version = 1 WHERE companies.version = 0"

const updateCompany = "UPDATE companies SET name = ?, countries = ?, restrictions = ?, version = version + 1 WHERE company_id = ? AND version = ?"

func scanCompany(row scanner) (sources.Company, error) {
	var v sources.Company
	var countries, restrictions sql.NullString
	if err := row.Scan(&v.CompanyID, &v.Name, &countries, &restrictions, &v.Version); err != nil {
		return sources.Company{}, err
	}
	var d decoder
	d.json(countries, &v.Countries)
	d.json(restrictions, &v.Restrictions)
	return v, d.err
}

func (s store) GetCompany(ctx context.Context, id string) (sources.Company, error) {
	row := s.db.handle.QueryRowContext(ctx, "SELECT "+companyColumns+" FROM companies WHERE company_id = ?", id)
	v, err := scanCompany(row)
	if errors.Is(err, sql.ErrNoRows) {
		return sources.Company{}, app.ErrNotFound
	}
	return v, err
}

func (s store) PutCompany(ctx context.Context, v sources.Company, expected int64) error {
	return s.db.write(ctx, func(tx *sql.Tx) error {
		if err := s.db.writable(ctx, tx); err != nil {
			return err
		}
		current, err := versionOf(ctx, tx, "SELECT version FROM companies WHERE company_id = ?", v.CompanyID)
		if err != nil {
			return err
		}
		if err := checkVersion(current, expected); err != nil {
			return err
		}
		if err := v.Validate(); err != nil {
			return fmt.Errorf("company: %w", err)
		}
		var e encoder
		vals := []any{v.Name, e.json(v.Countries), e.json(v.Restrictions)}
		if e.err != nil {
			return e.err
		}
		return put(ctx, tx, expected, insertCompany, updateCompany, vals, v.CompanyID)
	})
}
