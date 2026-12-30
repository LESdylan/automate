package sqlite

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
	"github.com/LESdylan/automate/tests/contracts"
)

func TestUnreliableCounters(t *testing.T) {
	for _, tc := range []struct {
		name    string
		claimed any
		used    any
		version int64
	}{
		{"malformed", "not json", "{}", 1},
		{"negative claim", `{"requests":-1}`, "{}", 1},
		{"negative usage", `{"requests":1}`, `{"requests":-1}`, 1},
		{"usage above claim", `{"requests":1}`, `{"requests":2}`, 1},
		{"missing claim", nil, "{}", 1},
		{"zero version", `{"requests":1}`, "{}", 0},
		{"empty resource", `{"":1}`, "{}", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := fresh(t)
			ctx := t.Context()
			_, err := db.handle.ExecContext(ctx,
				"INSERT INTO resource_quotas (period_key, claimed, used, version) VALUES (?, ?, ?, ?)",
				"M#1970-01", tc.claimed, tc.used, tc.version)
			if err != nil {
				t.Fatal(err)
			}
			_, err = db.Governor().LoadCounters(ctx, []string{"M#1970-01"}, contracts.Now(), contracts.Now().Add(-24*time.Hour))
			if !errors.Is(err, rg.ErrUnreliable) {
				t.Fatalf("got %v, want %v", err, rg.ErrUnreliable)
			}
		})
	}
}

func TestUnreliableLedger(t *testing.T) {
	for _, tc := range []struct {
		name           string
		totals, bucket any
	}{
		{"malformed totals", "not json", nil},
		{"malformed buckets", `{"requests":1}`, "not json"},
		{"negative bucket", `{"requests":1}`, `{"0":{"requests":-1}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := fresh(t)
			ctx := t.Context()
			expiry := contracts.Now().Add(24 * time.Hour).UnixMilli()
			_, err := db.handle.ExecContext(ctx,
				"INSERT INTO resource_usage_ledger (month, day, totals, buckets, expires_at, compact_at) VALUES (?, ?, ?, ?, ?, ?)",
				"1970-01", "1970-01-01", tc.totals, tc.bucket, expiry, expiry)
			if err != nil {
				t.Fatal(err)
			}
			_, err = db.Governor().LoadCounters(ctx, []string{"M#1970-01"}, contracts.Now(), contracts.Now().Add(-24*time.Hour))
			if !errors.Is(err, rg.ErrUnreliable) {
				t.Fatalf("got %v, want %v", err, rg.ErrUnreliable)
			}
		})
	}
}

func TestMissingCountersAreZero(t *testing.T) {
	db := fresh(t)
	ledger, err := db.Governor().LoadCounters(t.Context(), []string{"M#1970-01", "D#1970-01-01"}, contracts.Now(), contracts.Now().Add(-24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"M#1970-01", "D#1970-01-01"} {
		c, ok := ledger.Periods[key]
		if !ok || c.Version != 0 || c.Claimed["requests"] != 0 || c.Used["requests"] != 0 {
			t.Fatalf("%s: %+v", key, c)
		}
	}
}

func fresh(t *testing.T) *DB {
	t.Helper()
	db, _ := openInternal(t, filepath.Join(t.TempDir(), "jobradar.db"))
	return db
}
