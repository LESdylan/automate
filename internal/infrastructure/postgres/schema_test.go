package postgres

import (
	"database/sql"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/LESdylan/automate/internal/domain/sources"
	"github.com/LESdylan/automate/tests/contracts"
)

func TestOptionsNormalize(t *testing.T) {
	for _, tc := range []struct {
		name    string
		options Options
		want    Options
		fail    bool
	}{
		{"defaults", Options{}, Options{Schema: "public", MaxOpenConns: 4}, false},
		{"explicit", Options{Schema: "radar", MaxOpenConns: 8, ConnMaxLifetime: time.Minute, StatementTimeout: 2 * time.Second},
			Options{Schema: "radar", MaxOpenConns: 8, ConnMaxLifetime: time.Minute, StatementTimeout: 2 * time.Second}, false},
		{"underscore", Options{Schema: "_radar_1"}, Options{Schema: "_radar_1", MaxOpenConns: 4}, false},
		{"longest", Options{Schema: strings.Repeat("a", 63)}, Options{Schema: strings.Repeat("a", 63), MaxOpenConns: 4}, false},
		{"empty schema", Options{Schema: ""}, Options{Schema: "public", MaxOpenConns: 4}, false},
		{"too long", Options{Schema: strings.Repeat("a", 64)}, Options{}, true},
		{"leading digit", Options{Schema: "1radar"}, Options{}, true},
		{"space", Options{Schema: "two words"}, Options{}, true},
		{"semicolon", Options{Schema: "public; DROP SCHEMA public"}, Options{}, true},
		{"quote", Options{Schema: `a"b`}, Options{}, true},
		{"dash", Options{Schema: "a-b"}, Options{}, true},
		{"dot", Options{Schema: "a.b"}, Options{}, true},
		{"accent", Options{Schema: "schéma"}, Options{}, true},
		{"newline", Options{Schema: "a\nb"}, Options{}, true},
		{"negative conns", Options{MaxOpenConns: -1}, Options{}, true},
		{"negative lifetime", Options{ConnMaxLifetime: -time.Second}, Options{}, true},
		{"negative timeout", Options{StatementTimeout: -time.Second}, Options{}, true},
		{"submillisecond timeout", Options{StatementTimeout: time.Microsecond}, Options{}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.options.normalize()
			if tc.fail {
				if err == nil {
					t.Fatalf("normalize %+v succeeded", tc.options)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestOpenRejectsInvalidOptions(t *testing.T) {
	if _, err := Open(t.Context(), "postgres://127.0.0.1:1/none", Options{Schema: "bad schema"}); err == nil {
		t.Fatal("open with an invalid schema succeeded")
	}
}

func TestSessionSettings(t *testing.T) {
	schema := testSchema()
	cleanupSchema(t, testDSN(t), schema)
	db := openOptions(t, Options{Schema: schema, MaxOpenConns: 2, ConnMaxLifetime: time.Minute, StatementTimeout: 2 * time.Second})
	defer closeDB(t, db)
	if got := db.handle.Stats().MaxOpenConnections; got != 2 {
		t.Fatalf("max open connections %d, want 2", got)
	}
	for _, tc := range []struct{ query, want string }{
		{"SHOW statement_timeout", "2s"},
		{"SHOW timezone", "UTC"},
		{"SELECT current_schema()", schema},
	} {
		var got string
		if err := db.handle.QueryRowContext(t.Context(), tc.query).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != tc.want {
			t.Fatalf("%s = %q, want %q", tc.query, got, tc.want)
		}
	}
}

func TestMigrationVersion(t *testing.T) {
	for _, tc := range []struct {
		name string
		want int64
		fail bool
	}{
		{"migrations/0001_init.sql", 1, false},
		{"migrations/0002_matching.sql", 2, false},
		{"migrations/0010_later.sql", 10, false},
		{"migrations/0000_zero.sql", 0, true},
		{"migrations/init.sql", 0, true},
		{"migrations/-1_init.sql", 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := migrationVersion(tc.name)
			if tc.fail {
				if err == nil {
					t.Fatalf("version of %s is %d", tc.name, got)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("got %d, %v, want %d", got, err, tc.want)
			}
		})
	}
}

func TestKeyLookupIndexes(t *testing.T) {
	db := fresh(t)
	for _, tc := range []struct{ index, columns string }{
		{"job_matches_job", "(user_id, job_id)"},
		{"source_memberships_job", "(job_id, source_id, external_id)"},
	} {
		t.Run(tc.index, func(t *testing.T) {
			got := queryColumn(t, db, "SELECT indexdef FROM pg_indexes WHERE schemaname = $1 AND indexname = $2", db.schema, tc.index)
			if len(got) != 1 || !strings.HasSuffix(got[0], tc.columns) {
				t.Fatalf("%s: %v, want columns %s", tc.index, got, tc.columns)
			}
		})
	}
}

func schemaSnapshot(t *testing.T, db *DB) []string {
	t.Helper()
	var out []string
	for _, q := range []string{
		"SELECT table_name || '.' || column_name || ':' || data_type FROM information_schema.columns WHERE table_schema = $1 ORDER BY table_name, column_name",
		"SELECT indexdef FROM pg_indexes WHERE schemaname = $1 ORDER BY indexdef",
	} {
		out = append(out, queryColumn(t, db, q, db.schema)...)
	}
	for _, q := range []string{
		"SELECT version FROM schema_version ORDER BY version",
		"SELECT source_id || ':' || version FROM sources ORDER BY source_id",
		"SELECT count(*) FROM jobs",
		"SELECT count(*) FROM resource_quotas",
	} {
		out = append(out, q+" => "+strings.Join(queryColumn(t, db, q), ","))
	}
	return out
}

func TestMigrationIsIdempotent(t *testing.T) {
	schema := testSchema()
	cleanupSchema(t, testDSN(t), schema)
	ctx := t.Context()
	source := sources.Source{
		SourceID: "lever:board", Token: "board", Provider: sources.Lever, CompanyID: "company",
		State: sources.Active, Priority: sources.Normal,
	}
	first := openOptions(t, Options{Schema: schema})
	if err := first.Sources().PutSource(ctx, source, 0); err != nil {
		t.Fatal(err)
	}
	before := schemaSnapshot(t, first)
	closeDB(t, first)
	for attempt := range 2 {
		again := openOptions(t, Options{Schema: schema})
		after := schemaSnapshot(t, again)
		if !slices.Equal(before, after) {
			t.Fatalf("attempt %d changed the schema:\n%s\n%s", attempt, strings.Join(before, "\n"), strings.Join(after, "\n"))
		}
		got, err := again.Sources().GetSource(ctx, source.SourceID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Version != 1 {
			t.Fatalf("attempt %d: %+v", attempt, got)
		}
		closeDB(t, again)
	}
}

func TestNewerSchemaVersionRefused(t *testing.T) {
	db := fresh(t)
	if _, err := db.handle.ExecContext(t.Context(), "INSERT INTO schema_version (version) VALUES ($1)", int64(9999)); err != nil {
		t.Fatal(err)
	}
	again, err := Open(t.Context(), testDSN(t), Options{Schema: db.schema})
	if err == nil {
		closeDB(t, again)
		t.Fatal("a newer schema version was accepted")
	}
}

func TestUpgradeFromMigrationOne(t *testing.T) {
	schema := testSchema()
	cleanupSchema(t, testDSN(t), schema)
	ctx := t.Context()
	script, err := migrations.ReadFile("migrations/0001_init.sql")
	if err != nil {
		t.Fatal(err)
	}
	handle, err := sql.Open("pgx", testDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	handle.SetMaxOpenConns(1)
	observed := contracts.Now()
	for _, statement := range []struct {
		query string
		args  []any
	}{
		{"CREATE SCHEMA " + quote(schema), nil},
		{"SET search_path TO " + quote(schema), nil},
		{string(script), nil},
		{"CREATE TABLE schema_version (version bigint PRIMARY KEY)", nil},
		{"INSERT INTO schema_version VALUES (1)", nil},
		{"INSERT INTO candidate_profiles (user_id, seniority, version) VALUES ('u', 'mid', 1)", nil},
		{"INSERT INTO user_preferences (user_id, threshold, alerts_enabled, version) VALUES ('u', 60, true, 1)", nil},
		{"INSERT INTO jobs (job_id, external_id, source_id, company_id, company_name, first_observed_at, last_observed_at, last_updated_at, content_hash, status, version) VALUES ('j', 'e', 's', 'c', 'company', $1, $1, $1, 'hash', 'active', 1)", []any{observed}},
	} {
		if _, err := handle.ExecContext(ctx, statement.query, statement.args...); err != nil {
			_ = handle.Close()
			t.Fatalf("%s: %v", statement.query, err)
		}
	}
	if err := handle.Close(); err != nil {
		t.Fatal(err)
	}
	db := openOptions(t, Options{Schema: schema})
	defer closeDB(t, db)
	profile, err := db.Matches().GetProfile(ctx, "u")
	if err != nil || profile.Seniority == nil || *profile.Seniority != "mid" || len(profile.AcceptedSeniorityLevels) != 0 || len(profile.SkillAliases) != 0 {
		t.Fatalf("profile %+v: %v", profile, err)
	}
	prefs, err := db.Matches().GetPreferences(ctx, "u")
	if err != nil || !prefs.AlertsEnabled || prefs.AcceptsRelocation || len(prefs.ExcludedCompanyIDs) != 0 || len(prefs.ExcludedTitleKeywords) != 0 {
		t.Fatalf("preferences %+v: %v", prefs, err)
	}
	job, err := db.Jobs().GetJob(ctx, "j")
	if err != nil || job.ContentHash != "hash" || job.RelocationSupport != nil {
		t.Fatalf("job %+v: %v", job, err)
	}
	if got := queryColumn(t, db, "SELECT version FROM schema_version ORDER BY version"); !slices.Equal(got, []string{"1", "2", "3", "4", "5", "6", "7", "8"}) {
		t.Fatalf("versions %v", got)
	}
}
