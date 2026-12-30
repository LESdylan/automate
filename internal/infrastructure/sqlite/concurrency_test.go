package sqlite_test

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	app "github.com/LESdylan/automate/internal/application"
	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
	"github.com/LESdylan/automate/tests/contracts"
)

const contenders = 32

func TestConcurrentLease(t *testing.T) {
	db := open(t, filepath.Join(t.TempDir(), "jobradar.db"))
	ctx := t.Context()
	now := contracts.Now()
	outcomes := make([]error, contenders)
	var wg sync.WaitGroup
	for i := range contenders {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := db.State().AcquireLease(ctx, "tick", fmt.Sprintf("owner-%d", i), time.Minute, now)
			outcomes[i] = err
		}()
	}
	wg.Wait()
	winners := 0
	for i, err := range outcomes {
		if err == nil {
			winners++
			continue
		}
		if !errors.Is(err, app.ErrConflict) {
			t.Fatalf("worker %d: %v", i, err)
		}
	}
	if winners != 1 {
		t.Fatalf("%d workers hold the lease", winners)
	}
	lease, err := db.State().GetLease(ctx, "tick")
	if err != nil {
		t.Fatal(err)
	}
	if lease.Owner == nil || lease.Fence != 1 || lease.Version != 1 {
		t.Fatalf("%+v", lease)
	}
}

func runReservationContenders(ctx context.Context, gov rg.Store, governor *rg.Governor, periods []string, now time.Time, cost int64) ([]error, []int64) {
	outcomes := make([]error, contenders)
	observed := make([]int64, contenders)
	var wg sync.WaitGroup
	for i := range contenders {
		wg.Add(1)
		go func() {
			defer wg.Done()
			id := fmt.Sprintf("reservation-%d", i)
			if _, err := governor.Reserve(ctx, id, rg.ResourceCost{"requests": cost}); err != nil {
				outcomes[i] = err
				return
			}
			ledger, err := gov.LoadCounters(ctx, periods, now, now.Add(-24*time.Hour))
			if err != nil {
				outcomes[i] = err
				return
			}
			observed[i] = ledger.Periods[periods[0]].Claimed["requests"]
		}()
	}
	wg.Wait()
	return outcomes, observed
}

func countGrantedReservations(t *testing.T, outcomes []error, observed []int64, ceiling int64) int {
	t.Helper()
	granted := 0
	for i, err := range outcomes {
		if err != nil {
			if !errors.Is(err, rg.ErrQuotaExceeded) && !errors.Is(err, rg.ErrPaused) && !errors.Is(err, rg.ErrConflict) {
				t.Fatalf("worker %d: %v", i, err)
			}
			continue
		}
		granted++
		if observed[i] > ceiling {
			t.Fatalf("worker %d observed %d above the ceiling %d", i, observed[i], ceiling)
		}
	}
	if granted == 0 {
		t.Fatal("no reservation granted")
	}
	return granted
}

type reservationExpectation struct {
	periods  []string
	now      time.Time
	cost     int64
	ceiling  int64
	outcomes []error
	observed []int64
}

func verifyReservationOutcomes(t *testing.T, ctx context.Context, gov rg.Store, want reservationExpectation) {
	t.Helper()
	granted := countGrantedReservations(t, want.outcomes, want.observed, want.ceiling)
	ledger, err := gov.LoadCounters(ctx, want.periods, want.now, want.now.Add(-24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range want.periods {
		counters := ledger.Periods[key]
		if counters.Claimed["requests"] != int64(granted)*want.cost || counters.Claimed["requests"] > want.ceiling {
			t.Fatalf("%s: %+v after %d grants", key, counters, granted)
		}
		if counters.Used["requests"] != 0 {
			t.Fatalf("%s: used %+v", key, counters)
		}
	}
	for i, err := range want.outcomes {
		if err != nil {
			continue
		}
		r, err := gov.Get(ctx, fmt.Sprintf("reservation-%d", i))
		if err != nil {
			t.Fatal(err)
		}
		if r.State != rg.Open || r.Reserved["requests"] != want.cost {
			t.Fatalf("%+v", r)
		}
	}
}

func TestConcurrentReservations(t *testing.T) {
	db := open(t, filepath.Join(t.TempDir(), "jobradar.db"))
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	now := contracts.Now()
	const ceiling, cost = 90, 10
	governor, err := rg.New(db.Governor(), func() time.Time { return now }, rg.Policy{
		Limits: []rg.Limit{{Resource: "requests", Period: "month", Limit: 100}},
	})
	if err != nil {
		t.Fatal(err)
	}
	periods := []string{"M#1970-01", "D#1970-01-01"}
	outcomes, observed := runReservationContenders(ctx, db.Governor(), governor, periods, now, cost)
	verifyReservationOutcomes(t, ctx, db.Governor(), reservationExpectation{periods: periods, now: now, cost: cost, ceiling: ceiling, outcomes: outcomes, observed: observed})
}
