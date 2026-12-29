package postgres

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

//go:embed migrations/*.sql
var migrations embed.FS

var identifierPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,62}$`)

func quote(name string) string { return `"` + name + `"` }

func lockKey(schema string) int64 {
	var key int64 = 17
	for _, c := range []byte("jobradar42/migrate/" + schema) {
		key = key*31 + int64(c)
	}
	return key
}

func migrationVersion(name string) (int64, error) {
	base := strings.TrimSuffix(strings.TrimPrefix(name, "migrations/"), ".sql")
	digits, _, _ := strings.Cut(base, "_")
	version, err := strconv.ParseInt(digits, 10, 64)
	if err != nil || version <= 0 {
		return 0, fmt.Errorf("invalid migration name %s", name)
	}
	return version, nil
}

func (db *DB) migrate(ctx context.Context) error {
	files, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil {
		return fmt.Errorf("list migrations: %w", err)
	}
	slices.Sort(files)
	versions := make([]int64, len(files))
	for i, name := range files {
		version, err := migrationVersion(name)
		if err != nil {
			return err
		}
		versions[i] = version
	}
	conn, err := db.handle.Conn(ctx)
	if err != nil {
		return fmt.Errorf("postgres connection: %w", err)
	}
	defer func() { _ = conn.Close() }()
	key := lockKey(db.schema)
	if _, err := conn.ExecContext(ctx, "SELECT pg_advisory_lock($1)", key); err != nil {
		return fmt.Errorf("lock migrations: %w", err)
	}
	err = db.apply(ctx, conn, files, versions)
	if _, unlockErr := conn.ExecContext(context.WithoutCancel(ctx), "SELECT pg_advisory_unlock($1)", key); unlockErr != nil {
		return errors.Join(err, fmt.Errorf("unlock migrations: %w", unlockErr))
	}
	return err
}

func (db *DB) apply(ctx context.Context, conn *sql.Conn, files []string, versions []int64) error {
	if _, err := conn.ExecContext(ctx, "CREATE SCHEMA IF NOT EXISTS "+quote(db.schema)); err != nil {
		return fmt.Errorf("create schema %s: %w", db.schema, err)
	}
	if _, err := conn.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS schema_version (version bigint PRIMARY KEY)"); err != nil {
		return fmt.Errorf("create schema_version: %w", err)
	}
	var current int64
	if err := conn.QueryRowContext(ctx, "SELECT COALESCE(MAX(version), 0) FROM schema_version").Scan(&current); err != nil {
		return fmt.Errorf("read schema version: %w", err)
	}
	if len(versions) > 0 && current > versions[len(versions)-1] {
		return fmt.Errorf("schema version %d is newer than the supported version %d", current, versions[len(versions)-1])
	}
	for i, name := range files {
		if versions[i] <= current {
			continue
		}
		script, err := migrations.ReadFile(name)
		if err != nil {
			return fmt.Errorf("read migration %s: %w", name, err)
		}
		if err := applyMigration(ctx, conn, name, script, versions[i]); err != nil {
			return err
		}
	}
	return nil
}

func applyMigration(ctx context.Context, conn *sql.Conn, name string, script []byte, version int64) error {
	tx, err := conn.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return fmt.Errorf("begin migration %s: %w", name, err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, string(script)); err != nil {
		return fmt.Errorf("apply migration %s: %w", name, err)
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO schema_version (version) VALUES ($1)", version); err != nil {
		return fmt.Errorf("record migration %s: %w", name, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit migration %s: %w", name, err)
	}
	return nil
}
