package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"time"

	app "github.com/LESdylan/automate/internal/application"
	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
	driver "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

type DB struct {
	handle *sql.DB
	mu     sync.RWMutex
	clock  app.Clock
}

type systemClock struct{}

func (systemClock) Now() time.Time { return time.Now() }

func Open(ctx context.Context, path string) (*DB, error) {
	handle, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("open sqlite %s: %w", path, err)
	}
	handle.SetMaxOpenConns(1)
	handle.SetMaxIdleConns(1)
	db := &DB{handle: handle, clock: systemClock{}}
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
	return db, nil
}

func (db *DB) Close() error {
	if err := db.handle.Close(); err != nil {
		return fmt.Errorf("close sqlite: %w", err)
	}
	return nil
}

func (db *DB) SetClock(clock app.Clock) {
	db.mu.Lock()
	defer db.mu.Unlock()
	db.clock = clock
}

func (db *DB) now() time.Time {
	db.mu.RLock()
	defer db.mu.RUnlock()
	return db.clock.Now()
}

func (db *DB) Sources() app.SourceStore           { return store{db: db} }
func (db *DB) Jobs() app.JobStore                 { return store{db: db} }
func (db *DB) Matches() app.MatchStore            { return store{db: db} }
func (db *DB) Applications() app.ApplicationStore { return store{db: db} }
func (db *DB) Outbox() app.OutboxStore            { return store{db: db} }
func (db *DB) Events() app.EventStore             { return store{db: db} }
func (db *DB) State() app.StateStore              { return store{db: db} }
func (db *DB) Governor() rg.Store                 { return store{db: db} }

type store struct{ db *DB }

const sqlSelect = "SELECT "

var (
	_ app.SourceStore      = store{}
	_ app.JobStore         = store{}
	_ app.MatchStore       = store{}
	_ app.ApplicationStore = store{}
	_ app.OutboxStore      = store{}
	_ app.EventStore       = store{}
	_ app.StateStore       = store{}
	_ rg.Store             = store{}
)

type session interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func exec(ctx context.Context, s session, query string, args ...any) (int64, error) {
	result, err := s.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, fmt.Errorf("sqlite exec: %w", err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("sqlite rows affected: %w", err)
	}
	return n, nil
}

func written(n int64, err error) error {
	if err != nil {
		return err
	}
	if n != 1 {
		return app.ErrConflict
	}
	return nil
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

func (db *DB) writable(ctx context.Context, s session) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	want, ok := app.LeaseFromContext(ctx)
	if !ok {
		return nil
	}
	current, err := leaseRow(ctx, s, want.Name)
	if err != nil {
		return err
	}
	if !owns(current, want) || !db.now().Before(current.ValidUntil) {
		return app.ErrConflict
	}
	return nil
}
