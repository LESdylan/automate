package sqlstore

import (
	"context"
	"database/sql"
	"time"
)

const PurgeBatch = 200

func (db *DB) Purge(ctx context.Context, now time.Time) (int64, error) {
	var total int64
	err := db.write(ctx, func(tx *sql.Tx) error {
		total = 0
		at, cutoff := db.dialect.TimeArg(now), db.dialect.TimeArg(now.Add(-90*24*time.Hour))
		for _, batch := range []struct {
			query string
			args  []any
		}{
			{db.stmts.purgeDedup, []any{at, cutoff, PurgeBatch}},
			{db.stmts.purgeMembers, []any{cutoff, PurgeBatch}},
			{db.stmts.purgeJobs, []any{cutoff, PurgeBatch}},
			{db.stmts.purgeOutbox, []any{at, PurgeBatch}},
			{db.stmts.purgeIntents, []any{at, PurgeBatch}},
			{db.stmts.purgeTasks, []any{at, PurgeBatch}},
		} {
			n, err := db.exec(ctx, tx, batch.query, batch.args...)
			if err != nil {
				return err
			}
			total += n
		}
		events, _, err := db.pruneEvents(ctx, tx, now, PurgeBatch)
		if err != nil {
			return err
		}
		if events > 0 {
			if _, err := db.exec(ctx, tx, db.stmts.purgeDecrementEvents, events); err != nil {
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
