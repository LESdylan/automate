package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/univers42/jobRadar42/pkg/resourcegovernor/storetest"
)

func TestStorage(t *testing.T) {
	storetest.RunStorage(t, func(t *testing.T) storetest.Storage {
		db, _ := openInternal(t, ":memory:")
		return storetest.Storage{Store: db.Governor(), DropCounter: func(ctx context.Context, key string) error {
			_, err := db.handle.ExecContext(ctx, "DELETE FROM resource_quotas WHERE period_key = ?", key)
			return err
		}, Buckets: func(ctx context.Context, day time.Time) (int, error) {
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
		}}
	})
}
