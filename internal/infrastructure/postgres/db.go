package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"time"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/infrastructure/sqlstore"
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
	purgeBatch          = sqlstore.PurgeBatch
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
	*sqlstore.DB
	handle *sql.DB
	schema string
}

var dialect = sqlstore.Dialect{
	Name:           "postgres",
	ForUpdate:      " FOR UPDATE",
	Greatest:       "greatest",
	OpenPeriodsSQL: "SELECT json_object_agg(period, true)::text FROM resource_reservations CROSS JOIN LATERAL json_array_elements_text(periods::json) AS p(period) WHERE state = 'OPEN'",
	MinTime:        time.Time{},
	Rebind:         sqlstore.RebindDollar,
	TimeArg: func(t time.Time) any {
		if t.IsZero() {
			return nil
		}
		return t.UTC()
	},
	ScanTime: func(src any) (time.Time, error) {
		v, ok := src.(time.Time)
		if !ok {
			return time.Time{}, fmt.Errorf("postgres time: unexpected %T", src)
		}
		return v.UTC(), nil
	},
	EncodeTimestamp: func(t time.Time) int64 { return t.UnixMicro() },
	DecodeTimestamp: func(v int64) time.Time { return time.UnixMicro(v) },
}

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
	db := &DB{handle: handle, schema: options.Schema}
	if err := db.migrate(ctx); err != nil {
		_ = handle.Close()
		return nil, fmt.Errorf("open postgres schema %s: %w", options.Schema, err)
	}
	db.DB = sqlstore.New(handle, dialect, db.write, db.writeGovernor)
	return db, nil
}

type session interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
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
