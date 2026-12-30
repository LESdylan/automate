package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"time"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/infrastructure/sqlstore"
	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
	driver "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

type DB struct {
	*sqlstore.DB
	handle *sql.DB
}

const purgeBatch = sqlstore.PurgeBatch

var dialect = sqlstore.Dialect{
	Name:           "sqlite",
	Greatest:       "MAX",
	OpenPeriodsSQL: "SELECT json_group_object(p.value, json('true')) FROM resource_reservations AS r, json_each(r.periods) AS p WHERE r.state = 'OPEN'",
	MinTime:        int64(math.MinInt64),
	TimeArg: func(t time.Time) any {
		if t.IsZero() {
			return nil
		}
		return t.UnixMilli()
	},
	ScanTime: func(src any) (time.Time, error) {
		v, ok := src.(int64)
		if !ok {
			return time.Time{}, fmt.Errorf("sqlite time: unexpected %T", src)
		}
		return time.UnixMilli(v).UTC(), nil
	},
	EncodeTimestamp: func(t time.Time) int64 { return t.UnixMilli() },
	DecodeTimestamp: func(v int64) time.Time { return time.UnixMilli(v) },
}

func Open(ctx context.Context, path string) (*DB, error) {
	handle, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("open sqlite %s: %w", path, err)
	}
	handle.SetMaxOpenConns(1)
	handle.SetMaxIdleConns(1)
	db := &DB{handle: handle}
	for _, pragma := range []string{
		"PRAGMA journal_mode=WAL",
		"PRAGMA busy_timeout=5000",
		"PRAGMA foreign_keys=ON",
		"PRAGMA synchronous=NORMAL",
	} {
		if _, err := handle.ExecContext(ctx, pragma); err != nil {
			_ = handle.Close()
			return nil, fmt.Errorf("open sqlite %s: %s: %w", path, pragma, err)
		}
	}
	if err := db.migrate(ctx); err != nil {
		_ = handle.Close()
		return nil, fmt.Errorf("open sqlite %s: %w", path, err)
	}
	db.DB = sqlstore.New(handle, dialect, db.write, db.writeGovernor)
	return db, nil
}

func constraint(err error) bool {
	var e *driver.Error
	if !errors.As(err, &e) {
		return false
	}
	switch e.Code() {
	case sqlite3.SQLITE_CONSTRAINT_PRIMARYKEY, sqlite3.SQLITE_CONSTRAINT_UNIQUE, sqlite3.SQLITE_CONSTRAINT_ROWID:
		return true
	}
	return false
}

func transaction(ctx context.Context, db *DB, fn func(*sql.Tx) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	tx, err := db.handle.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := fn(tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit transaction: %w", err)
	}
	return nil
}

func (db *DB) write(ctx context.Context, fn func(*sql.Tx) error) error {
	err := transaction(ctx, db, fn)
	if constraint(err) {
		return app.ErrConflict
	}
	return err
}

func (db *DB) writeGovernor(ctx context.Context, fn func(*sql.Tx) error) error {
	err := transaction(ctx, db, fn)
	if constraint(err) {
		return rg.ErrConflict
	}
	return err
}
