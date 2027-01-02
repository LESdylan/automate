package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"testing"
	"time"

	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
	"github.com/LESdylan/automate/pkg/resourcegovernor/storetest"
)

func serializeSQLiteDB(ctx context.Context, db *DB) (string, error) {
	conn, err := db.handle.Conn(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = conn.Close() }()
	var data []byte
	err = conn.Raw(func(driver any) error {
		serializer, ok := driver.(interface{ Serialize() ([]byte, error) })
		if !ok {
			return errors.New("sqlite serialization unavailable")
		}
		var err error
		data, err = serializer.Serialize()
		return err
	})
	return string(data), err
}

func readLedgerBucketCount(t *testing.T, ctx context.Context, db *DB, day time.Time) (int, error) {
	t.Helper()
	var raw string
	err := db.handle.QueryRowContext(ctx, "SELECT buckets FROM resource_usage_ledger WHERE day = ?", day.Format(time.DateOnly)).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var buckets map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &buckets); err != nil {
		return 0, err
	}
	if len(buckets) == 0 {
		t.Fatal("empty ledger row")
	}
	return len(buckets), nil
}

func TestStorage(t *testing.T) {
	storetest.RunStorage(t, func(t *testing.T) storetest.Storage {
		db, _ := openInternal(t, ":memory:")
		return storetest.Storage{
			Store: db.Governor(),
			Dump:  func(ctx context.Context) (string, error) { return serializeSQLiteDB(ctx, db) },
			DropCounter: func(ctx context.Context, key string) error {
				_, err := db.handle.ExecContext(ctx, "DELETE FROM resource_quotas WHERE period_key = ?", key)
				return err
			},
			Buckets: func(ctx context.Context, day time.Time) (int, error) {
				return readLedgerBucketCount(t, ctx, db, day)
			},
		}
	})
}

func runGovernorUpgradeCase(t *testing.T, period string) {
	t.Helper()
	ctx := t.Context()
	db, _ := openInternal(t, ":memory:")
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	g, err := rg.New(db.Governor(), func() time.Time { return now }, rg.Policy{Limits: []rg.Limit{{Resource: "requests", Period: "month", Limit: 1000}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.Reserve(ctx, "hold", rg.ResourceCost{"requests": 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.handle.ExecContext(ctx, "DELETE FROM resource_quotas WHERE period_key = ?", period); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		"ALTER TABLE resource_reservations DROP COLUMN start_blocked",
		"ALTER TABLE governor_state DROP COLUMN latest_ledger_day",
		"ALTER TABLE governor_state DROP COLUMN last_recovery",
		"ALTER TABLE candidate_profiles DROP COLUMN chat_keys",
		"ALTER TABLE user_preferences DROP COLUMN chat_keys",
		"ALTER TABLE sources DROP COLUMN rematch_after",
		"DROP TABLE private_tasks",
		"DELETE FROM schema_version WHERE version > 3",
		"UPDATE governor_state SET opened_periods = NULL",
	} {
		if _, err := db.handle.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := g.GetUsage(ctx); !errors.Is(err, rg.ErrUnreliable) {
		t.Fatalf("usage after counter loss: %v", err)
	}
}

func TestGovernorUpgrade(t *testing.T) {
	for _, period := range []string{"M#2026-01", "D#2026-01-01"} {
		t.Run(period, func(t *testing.T) {
			runGovernorUpgradeCase(t, period)
		})
	}
}

func assertGovernorRowCounts(t *testing.T, ctx context.Context, db *DB, want [2]int) {
	t.Helper()
	for i, query := range []string{"SELECT count(*) FROM resource_reservations", "SELECT count(*) FROM resource_usage_ledger"} {
		var n int
		if err := db.handle.QueryRowContext(ctx, query).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != want[i] {
			t.Fatalf("%s: got %d rows, want %d", query, n, want[i])
		}
	}
}

func TestGovernorRetention(t *testing.T) {
	ctx := t.Context()
	db, _ := openInternal(t, ":memory:")
	day := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	now := day
	s := db.Governor()
	g, err := rg.New(s, func() time.Time { return now }, rg.Policy{Limits: []rg.Limit{{Resource: "requests", Period: "day", Limit: 1000}}})
	if err != nil {
		t.Fatal(err)
	}
	r, err := g.Reserve(ctx, "hold", rg.ResourceCost{"requests": 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := g.Commit(ctx, r.ID, r.Reserved); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		at            time.Time
		before, after [2]int
	}{
		{day.AddDate(0, 0, 7).Add(time.Hour), [2]int{1, 1}, [2]int{0, 1}},
		{day.AddDate(0, 13, 0).Add(time.Hour), [2]int{0, 1}, [2]int{0, 0}},
	} {
		now = tc.at
		if err := g.Pause(ctx, "maintenance", "operator"); err != nil {
			t.Fatal(err)
		}
		assertGovernorRowCounts(t, ctx, db, tc.before)
		if err := g.Resume(ctx, "operator"); err != nil {
			t.Fatal(err)
		}
		assertGovernorRowCounts(t, ctx, db, tc.after)
	}
}

type ledgerAgePhase struct {
	day         time.Time
	periods     []string
	age         time.Duration
	wantBuckets bool
}

func verifyLedgerAgePhase(t *testing.T, ctx context.Context, db *DB, s rg.Store, g *rg.Governor, now *time.Time, phase ledgerAgePhase) {
	t.Helper()
	*now = phase.day.Add(phase.age)
	if _, err := s.ListExpired(ctx, *now); err != nil {
		t.Fatal(err)
	}
	if err := g.Pause(ctx, "maintenance", "operator"); err != nil {
		t.Fatal(err)
	}
	if err := g.Resume(ctx, "operator"); err != nil {
		t.Fatal(err)
	}
	var buckets sql.NullString
	if err := db.handle.QueryRowContext(ctx, "SELECT buckets FROM resource_usage_ledger").Scan(&buckets); err != nil || buckets.Valid != phase.wantBuckets {
		t.Fatalf("age %v: buckets %+v, error %v", phase.age, buckets, err)
	}
	l, err := s.LoadCounters(ctx, phase.periods, *now, phase.day)
	if err != nil || l.Overlap["requests"] != 1 {
		t.Fatalf("age %v: %+v, %v", phase.age, l, err)
	}
}

func TestGovernorLedgerRetention(t *testing.T) {
	ctx := t.Context()
	db, _ := openInternal(t, ":memory:")
	day := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	now := day
	s := db.Governor()
	g, err := rg.New(s, func() time.Time { return now }, rg.Policy{Limits: []rg.Limit{{Resource: "requests", Period: "day", Limit: 1000}}})
	if err != nil {
		t.Fatal(err)
	}
	r, err := g.Reserve(ctx, "first", rg.ResourceCost{"requests": 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := g.Commit(ctx, r.ID, r.Reserved); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		age     time.Duration
		buckets bool
	}{
		{8*24*time.Hour - time.Second, true}, {8 * 24 * time.Hour, false},
	} {
		verifyLedgerAgePhase(t, ctx, db, s, g, &now, ledgerAgePhase{day: day, periods: r.Periods, age: tc.age, wantBuckets: tc.buckets})
	}
	now = day.Add(time.Hour)
	if err := g.ResetClock(ctx, now, "operator", "repair"); err != nil {
		t.Fatal(err)
	}
	now = now.Add(30 * time.Minute)
	if err := g.Resume(ctx, "operator"); err != nil {
		t.Fatal(err)
	}
	next, err := g.Reserve(ctx, "second", r.Reserved)
	if err != nil {
		t.Fatal(err)
	}
	if err := g.Commit(ctx, next.ID, next.Reserved); err != nil {
		t.Fatal(err)
	}
	l, err := s.LoadCounters(ctx, r.Periods, now, day)
	if err != nil || l.Overlap["requests"] != 2 || l.Recent["requests"] != 2 {
		t.Fatalf("reopened day: %+v, %v", l, err)
	}
}
