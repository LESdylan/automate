package sqlstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/domain/sources"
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

const sourceColumns = "source_id, company_id, company_name, provider, token, host, board_url, geographic_coverage, enabled, priority, state, access_restrictions, last_successful_at, last_attempted_at, next_scheduled_at, polling_interval, failure_count, relevant_job_rate, publication_frequency, reliability, ranked_at, cooldown_until, baseline_complete, sync_pending, cache_pages, cache_snapshot_hash, rematch_after, version"

func (d Dialect) scanSource(row scanner) (sources.Source, error) {
	var v sources.Source
	var provider, priority, state string
	var coverage, restrictions, pages, snapshot, rematch sql.NullString
	lastSuccessful, lastAttempted, nextScheduled, ranked, cooldown := d.timeTarget(), d.timeTarget(), d.timeTarget(), d.timeTarget(), d.timeTarget()
	var rate, frequency, reliability sql.NullFloat64
	err := row.Scan(&v.SourceID, &v.CompanyID, &v.CompanyName, &provider, &v.Token, &v.Host, &v.BoardURL,
		&coverage, &v.Enabled, &priority, &state, &restrictions,
		&lastSuccessful, &lastAttempted, &nextScheduled, &v.PollingInterval, &v.FailureCount,
		&rate, &frequency, &reliability, &ranked, &cooldown,
		&v.BaselineComplete, &v.SyncPending, &pages, &snapshot, &rematch, &v.Version)
	if err != nil {
		return sources.Source{}, err
	}
	var dec decoder
	dec.json(coverage, &v.GeographicCoverage)
	dec.json(restrictions, &v.AccessRestrictions)
	dec.json(pages, &v.Cache.Pages)
	if dec.err != nil {
		return sources.Source{}, dec.err
	}
	v.Provider, v.Priority, v.State = sources.Provider(provider), sources.Priority(priority), sources.State(state)
	v.LastSuccessfulAt, v.LastAttemptedAt, v.NextScheduledAt = lastSuccessful.instantPtr(), lastAttempted.instantPtr(), nextScheduled.instantPtr()
	v.RelevantJobRate, v.PublicationFrequency, v.Reliability = number(rate), number(frequency), number(reliability)
	v.RankedAt, v.CooldownUntil = ranked.instantPtr(), cooldown.instantPtr()
	v.Cache.SnapshotHash, v.RematchAfter = text(snapshot), text(rematch)
	return v, nil
}

func (d Dialect) sourceValues(e *encoder, v sources.Source) []any {
	return []any{
		v.CompanyID, v.CompanyName, string(v.Provider), v.Token, v.Host, v.BoardURL,
		e.json(v.GeographicCoverage), v.Enabled, string(v.Priority), string(v.State), e.json(v.AccessRestrictions),
		d.timePtrArg(v.LastSuccessfulAt), d.timePtrArg(v.LastAttemptedAt), d.timePtrArg(v.NextScheduledAt),
		int64(v.PollingInterval), v.FailureCount,
		optionalNumber(v.RelevantJobRate), optionalNumber(v.PublicationFrequency), optionalNumber(v.Reliability),
		d.timePtrArg(v.RankedAt), d.timePtrArg(v.CooldownUntil),
		v.BaselineComplete, v.SyncPending, e.json(v.Cache.Pages), optionalText(v.Cache.SnapshotHash), optionalText(v.RematchAfter),
	}
}

func (s store) GetSource(ctx context.Context, id string) (sources.Source, error) {
	row := s.db.handle.QueryRowContext(ctx, s.db.stmts.getSource, id)
	v, err := s.db.dialect.scanSource(row)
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
		current, err := versionOf(ctx, tx, s.db.stmts.sourceVersion, v.SourceID)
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
		vals := s.db.dialect.sourceValues(&e, v)
		if e.err != nil {
			return e.err
		}
		return s.db.put(ctx, tx, expected, s.db.stmts.source, vals, v.SourceID)
	})
}

func (s store) ListSources(ctx context.Context, limit int, cursor string) (app.Page[sources.Source], error) {
	query := Scope("sources")
	after, err := bounds(query, "", "", limit, cursor)
	if err != nil {
		return app.Page[sources.Source]{}, err
	}
	rows, err := s.db.handle.QueryContext(ctx, s.db.stmts.listSources, after, limit+1)
	if err != nil {
		return app.Page[sources.Source]{}, fmt.Errorf("list sources: %w", err)
	}
	entries, err := collect(rows, s.db.dialect.scanSource, func(v sources.Source) string { return v.SourceID })
	if err != nil {
		return app.Page[sources.Source]{}, err
	}
	return pageOf(query, entries, limit, nil), nil
}

const companyColumns = "company_id, name, countries, restrictions, version"

func scanCompany(row scanner) (sources.Company, error) {
	var v sources.Company
	var countries, restrictions sql.NullString
	if err := row.Scan(&v.CompanyID, &v.Name, &countries, &restrictions, &v.Version); err != nil {
		return sources.Company{}, err
	}
	var dec decoder
	dec.json(countries, &v.Countries)
	dec.json(restrictions, &v.Restrictions)
	return v, dec.err
}

func (s store) GetCompany(ctx context.Context, id string) (sources.Company, error) {
	row := s.db.handle.QueryRowContext(ctx, s.db.stmts.getCompany, id)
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
		current, err := versionOf(ctx, tx, s.db.stmts.companyVersion, v.CompanyID)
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
		return s.db.put(ctx, tx, expected, s.db.stmts.company, vals, v.CompanyID)
	})
}
