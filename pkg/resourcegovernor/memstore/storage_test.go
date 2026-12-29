package memstore

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/univers42/jobRadar42/pkg/resourcegovernor/storetest"
)

func TestStorage(t *testing.T) {
	storetest.RunStorage(t, func(t *testing.T) storetest.Storage {
		s := New()
		return storetest.Storage{Store: s, Dump: func(ctx context.Context) (string, error) {
			s.mu.RLock()
			defer s.mu.RUnlock()
			return fmt.Sprintf("%#v %#v %#v %#v", s.state, s.counters, s.reservations, s.ledger), ctx.Err()
		}, DropCounter: func(_ context.Context, key string) error {
			delete(s.counters, key)
			return nil
		}, Buckets: func(_ context.Context, day time.Time) (int, error) { return len(s.ledger[day].buckets), nil }}
	})
}
