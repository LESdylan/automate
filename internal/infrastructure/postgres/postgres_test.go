package postgres

import (
	"context"
	"crypto/rand"
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/univers42/jobRadar42/tests/contracts"
)

type fixedClock struct{ at time.Time }

func (c fixedClock) Now() time.Time { return c.at }

type testClock struct{ at time.Time }

func (c *testClock) Now() time.Time { return c.at }

func testDSN(t *testing.T) string {
	t.Helper()
	dsn := os.Getenv("POSTGRES_DSN")
	if dsn == "" {
		t.Skip("POSTGRES_DSN is unset")
	}
	return dsn
}

func testSchema() string { return "radar_" + strings.ToLower(rand.Text()) }

func cleanupSchema(t *testing.T, dsn, schema string) {
	t.Helper()
	t.Cleanup(func() {
		handle, err := sql.Open("pgx", dsn)
		if err != nil {
			t.Errorf("open cleanup connection: %v", err)
			return
		}
		defer func() { _ = handle.Close() }()
		if _, err := handle.ExecContext(context.WithoutCancel(t.Context()), "DROP SCHEMA IF EXISTS "+quote(schema)+" CASCADE"); err != nil {
			t.Errorf("drop schema %s: %v", schema, err)
		}
	})
}

func openOptions(t *testing.T, options Options) *DB {
	t.Helper()
	db, err := Open(t.Context(), testDSN(t), options)
	if err != nil {
		t.Fatalf("open schema %q: %v", options.Schema, err)
	}
	db.SetClock(fixedClock{at: contracts.Now()})
	return db
}

func closeDB(t *testing.T, db *DB) {
	t.Helper()
	if err := db.Close(); err != nil {
		t.Errorf("close: %v", err)
	}
}

func fresh(t *testing.T) *DB {
	t.Helper()
	dsn := testDSN(t)
	schema := testSchema()
	cleanupSchema(t, dsn, schema)
	db := openOptions(t, Options{Schema: schema})
	t.Cleanup(func() { closeDB(t, db) })
	return db
}

func freshClock(t *testing.T) (*DB, *testClock) {
	t.Helper()
	db := fresh(t)
	clock := &testClock{at: contracts.Now()}
	db.SetClock(clock)
	return db, clock
}

func queryColumn(t *testing.T, db *DB, query string, args ...any) []string {
	t.Helper()
	rows, err := db.handle.QueryContext(t.Context(), query, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			t.Fatal(err)
		}
		out = append(out, value)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}
