package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	app "github.com/LESdylan/automate/internal/application"
	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
)

type Options struct {
	Schema           string
	MaxOpenConns     int
	ConnMaxLifetime  time.Duration
	StatementTimeout time.Duration
}

const (
	defaultSchema       = "public"
	defaultMaxOpenConns = 4
	writeAttempts       = 3
)

func (o Options) normalize() (Options, error) {
	if o.Schema == "" {
		o.Schema = defaultSchema
	}
	if !identifierPattern.MatchString(o.Schema) {
		return Options{}, fmt.Errorf("postgres schema %q is not an identifier", o.Schema)
	}
	if o.MaxOpenConns == 0 {
		o.MaxOpenConns = defaultMaxOpenConns
	}
	if o.MaxOpenConns < 0 || o.ConnMaxLifetime < 0 || o.StatementTimeout < 0 {
		return Options{}, fmt.Errorf("postgres options: negative connection limit or duration")
	}
	if o.StatementTimeout > 0 && o.StatementTimeout < time.Millisecond {
		return Options{}, fmt.Errorf("postgres statement timeout %s is below one millisecond", o.StatementTimeout)
	}
	return o, nil
}

type DB struct {
	handle *sql.DB
	schema string
	mu     sync.RWMutex
	clock  app.Clock
}

type systemClock struct{}

func (systemClock) Now() time.Time { return time.Now() }

func Open(ctx context.Context, dsn string, options Options) (*DB, error) {
	options, err := options.normalize()
	if err != nil {
		return nil, err
	}
	config, err := pgx.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("parse postgres dsn: %w", err)
	}
	config.RuntimeParams["search_path"] = quote(options.Schema)
	config.RuntimeParams["timezone"] = "UTC"
	if options.StatementTimeout > 0 {
		config.RuntimeParams["statement_timeout"] = strconv.FormatInt(options.StatementTimeout.Milliseconds(), 10)
	}
	handle := stdlib.OpenDB(*config)
	handle.SetMaxOpenConns(options.MaxOpenConns)
	handle.SetMaxIdleConns(options.MaxOpenConns)
	handle.SetConnMaxLifetime(options.ConnMaxLifetime)
	db := &DB{handle: handle, schema: options.Schema, clock: systemClock{}}
	if err := db.migrate(ctx); err != nil {
		_ = handle.Close()
		return nil, fmt.Errorf("open postgres schema %s: %w", options.Schema, err)
	}
	return db, nil
}

func (db *DB) Close() error {
	if err := db.handle.Close(); err != nil {
		return fmt.Errorf("close postgres: %w", err)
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
		return 0, fmt.Errorf("postgres exec: %w", err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("postgres rows affected: %w", err)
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

const (
	codeUniqueViolation      = "23505"
	codeSerializationFailure = "40001"
	codeDeadlockDetected     = "40P01"
)

func sqlState(err error) string {
	var e *pgconn.PgError
	if !errors.As(err, &e) {
		return ""
	}
	return e.Code
}

func retryable(err error) bool {
	switch sqlState(err) {
	case codeSerializationFailure, codeDeadlockDetected:
		return true
	}
	return false
}

func (db *DB) attempt(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := db.handle.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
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

func (db *DB) transaction(ctx context.Context, conflict error, fn func(*sql.Tx) error) error {
	var last error
	for range writeAttempts {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := db.attempt(ctx, fn)
		if err == nil {
			return nil
		}
		if !retryable(err) {
			if sqlState(err) == codeUniqueViolation {
				return fmt.Errorf("%w: %w", conflict, err)
			}
			return err
		}
		last = err
	}
	return last
}

func (db *DB) write(ctx context.Context, fn func(*sql.Tx) error) error {
	return db.transaction(ctx, app.ErrConflict, fn)
}

func (db *DB) writeGovernor(ctx context.Context, fn func(*sql.Tx) error) error {
	err := db.transaction(ctx, rg.ErrConflict, fn)
	if errors.Is(err, app.ErrConflict) {
		return fmt.Errorf("%w: %w", rg.ErrConflict, err)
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
	current, err := leaseRow(ctx, s, want.Name, true)
	if err != nil {
		return err
	}
	if !owns(current, want) || !db.now().Before(current.ValidUntil) {
		return app.ErrConflict
	}
	return nil
}

type relation struct {
	insert string
	update string
}

func newRelation(name, columns string, key int) relation {
	names := strings.Split(columns, ", ")
	values := names[key : len(names)-1]
	args := make([]string, len(names)-1)
	for i := range args {
		args[i] = "$" + strconv.Itoa(i+1)
	}
	sets := make([]string, 0, len(values)+1)
	for _, column := range values {
		sets = append(sets, column+" = excluded."+column)
	}
	insert := "INSERT INTO " + name + " (" + columns + ") VALUES (" + strings.Join(args, ", ") + ", 1) ON CONFLICT (" +
		strings.Join(names[:key], ", ") + ") DO UPDATE SET " + strings.Join(append(sets, "version = 1"), ", ") + " WHERE " + name + ".version = 0"
	updates := make([]string, 0, len(values)+1)
	for i, column := range values {
		updates = append(updates, column+" = $"+strconv.Itoa(i+1))
	}
	where := make([]string, 0, key+1)
	n := len(values)
	for _, column := range names[:key] {
		n++
		where = append(where, column+" = $"+strconv.Itoa(n))
	}
	where = append(where, "version = $"+strconv.Itoa(n+1))
	update := "UPDATE " + name + " SET " + strings.Join(append(updates, "version = version + 1"), ", ") + " WHERE " + strings.Join(where, " AND ")
	return relation{insert: insert, update: update}
}

func put(ctx context.Context, s session, expected int64, insert, update string, vals []any, key ...any) error {
	if expected == 0 {
		return written(exec(ctx, s, insert, append(slices.Clone(key), vals...)...))
	}
	return written(exec(ctx, s, update, append(append(slices.Clone(vals), key...), expected)...))
}

func forUpdate(query string, lock bool) string {
	if lock {
		return query + " FOR UPDATE"
	}
	return query
}
