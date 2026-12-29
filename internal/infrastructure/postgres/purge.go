package postgres

import (
	"context"
	"database/sql"
	"time"
)

const purgeBatch = 200

const purgeDedupSQL = "DELETE FROM dedup_keys WHERE (kind, hash, job_id) IN (SELECT d.kind, d.hash, d.job_id FROM dedup_keys d LEFT JOIN jobs j ON j.job_id = d.job_id WHERE j.job_id IS NULL OR (j.expires_at IS NOT NULL AND j.expires_at <= $1) OR (j.expired_at IS NOT NULL AND j.expired_at <= $2) LIMIT $3)"

const purgeMembersSQL = "DELETE FROM source_memberships WHERE (source_id, external_id) IN (SELECT source_id, external_id FROM source_memberships WHERE ended_at IS NOT NULL AND ended_at <= $1 ORDER BY ended_at, source_id, external_id LIMIT $2)"

const purgeJobsSQL = "DELETE FROM jobs WHERE job_id IN (SELECT job_id FROM jobs WHERE expired_at IS NOT NULL AND expired_at <= $1 ORDER BY expired_at, job_id LIMIT $2)"

const purgeOutboxSQL = "DELETE FROM notification_outbox WHERE (due_at, id) IN (SELECT due_at, id FROM notification_outbox WHERE expires_at <= $1 ORDER BY expires_at, id LIMIT $2)"

const purgeIntentsSQL = "DELETE FROM notification_intents WHERE id IN (SELECT id FROM notification_intents WHERE expires_at <= $1 ORDER BY expires_at, id LIMIT $2)"

const purgeReservationsSQL = "DELETE FROM resource_reservations WHERE reservation_id IN (SELECT reservation_id FROM resource_reservations WHERE expires_at IS NOT NULL AND expires_at <= $1 ORDER BY expires_at, reservation_id LIMIT $2)"

const purgeLedgerSQL = "DELETE FROM resource_usage_ledger WHERE (month, day) IN (SELECT month, day FROM resource_usage_ledger WHERE expires_at <= $1 ORDER BY expires_at, month, day LIMIT $2)"

func (db *DB) Purge(ctx context.Context, now time.Time) (int64, error) {
	var total int64
	err := db.write(ctx, func(tx *sql.Tx) error {
		total = 0
		at, cutoff := instant(now), instant(now.Add(-90*24*time.Hour))
		for _, batch := range []struct {
			query string
			args  []any
		}{
			{purgeDedupSQL, []any{at, cutoff, purgeBatch}},
			{purgeMembersSQL, []any{cutoff, purgeBatch}},
			{purgeJobsSQL, []any{cutoff, purgeBatch}},
			{purgeOutboxSQL, []any{at, purgeBatch}},
			{purgeIntentsSQL, []any{at, purgeBatch}},
			{purgeReservationsSQL, []any{at, purgeBatch}},
			{purgeLedgerSQL, []any{at, purgeBatch}},
		} {
			n, err := exec(ctx, tx, batch.query, batch.args...)
			if err != nil {
				return err
			}
			total += n
		}
		events, _, err := pruneEvents(ctx, tx, now, purgeBatch)
		if err != nil {
			return err
		}
		if events > 0 {
			if _, err := exec(ctx, tx, "UPDATE system_state SET event_count = greatest(event_count - $1, 0) WHERE state_key = 'STATE'", events); err != nil {
				return err
			}
		}
		total += events
		return nil
	})
	if err != nil {
		return 0, err
	}
	return total, nil
}
