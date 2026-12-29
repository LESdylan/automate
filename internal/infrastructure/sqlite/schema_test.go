package sqlite

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/univers42/jobRadar42/internal/domain/sources"
)

type testClock struct{ at time.Time }

func (c *testClock) Now() time.Time { return c.at }

func openInternal(t *testing.T, path string) (*DB, *testClock) {
	t.Helper()
	clock := &testClock{at: time.Unix(0, 0).UTC()}
	db, err := Open(t.Context(), path)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	db.SetClock(clock)
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close: %v", err)
		}
	})
	return db, clock
}

func schemaSnapshot(t *testing.T, db *DB) []string {
	t.Helper()
	var out []string
	rows, err := db.handle.QueryContext(t.Context(), "SELECT type, name, COALESCE(sql, '') FROM sqlite_master ORDER BY type, name")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var kind, name, definition string
		if err := rows.Scan(&kind, &name, &definition); err != nil {
			t.Fatal(err)
		}
		out = append(out, kind+"|"+name+"|"+definition)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		"SELECT version FROM schema_version ORDER BY version",
		"SELECT source_id || ':' || version FROM sources ORDER BY source_id",
		"SELECT count(*) FROM jobs",
		"SELECT count(*) FROM resource_quotas",
	} {
		values, err := queryColumn(t, db, query)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, query+" => "+strings.Join(values, ","))
	}
	return out
}

func queryColumn(t *testing.T, db *DB, query string) ([]string, error) {
	t.Helper()
	rows, err := db.handle.QueryContext(t.Context(), query)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			return nil, err
		}
		out = append(out, value)
	}
	return out, rows.Err()
}

func TestMigrationIsIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "jobradar.db")
	ctx := t.Context()
	source := sources.Source{
		SourceID: "lever:board", Token: "board", Provider: sources.Lever, CompanyID: "company",
		State: sources.Active, Priority: sources.Normal,
	}
	first, _ := openInternal(t, path)
	if err := first.Sources().PutSource(ctx, source, 0); err != nil {
		t.Fatal(err)
	}
	before := schemaSnapshot(t, first)
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	for attempt := range 2 {
		again, _ := openInternal(t, path)
		after := schemaSnapshot(t, again)
		if !slices.Equal(before, after) {
			t.Fatalf("attempt %d changed the database:\n%s\n%s", attempt, strings.Join(before, "\n"), strings.Join(after, "\n"))
		}
		got, err := again.Sources().GetSource(ctx, source.SourceID)
		if err != nil {
			t.Fatal(err)
		}
		source.Version = 1
		if got.Version != source.Version {
			t.Fatalf("attempt %d: %+v", attempt, got)
		}
		if err := again.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestOpenRejectsUnusablePath(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing", "nested.db")
	if _, err := Open(t.Context(), path); err == nil {
		t.Fatalf("open %q succeeded", path)
	}
}
