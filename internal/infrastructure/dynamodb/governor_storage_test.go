package dynamodb

import (
	"context"
	"fmt"
	"testing"
	"time"

	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
	"github.com/LESdylan/automate/pkg/resourcegovernor/storetest"
	sdk "github.com/aws/aws-sdk-go-v2/service/dynamodb"
)

func TestStorage(t *testing.T) {
	storetest.RunStorage(t, func(t *testing.T) storetest.Storage {
		s := fresh(t)
		return storetest.Storage{Store: s, DropCounter: func(ctx context.Context, period string) error {
			c, err := s.counters(ctx, period)
			if err != nil {
				return err
			}
			b := s.batch()
			b.remove(key{"QUOTA", period}, c.Version)
			return s.transact(ctx, b)
		}, Buckets: func(ctx context.Context, day time.Time) (int, error) {
			row, err := s.day(ctx, day)
			if row.version > 0 && len(row.hours) == 0 {
				t.Fatal("empty ledger row")
			}
			return len(row.hours), err
		}, Capacity: func() (float64, float64) {
			c := s.Meter().Snapshot()
			s.Meter().Reset()
			return c.Read, c.Write
		}}
	})
}

type expiryClient struct {
	counterClient
	t *testing.T
}

func (c expiryClient) Query(_ context.Context, in *sdk.QueryInput, _ ...func(*sdk.Options)) (*sdk.QueryOutput, error) {
	if stringAttr(in.ExpressionAttributeValues, ":p") == "RSV" {
		c.t.Error("queried settled history")
	}
	return &sdk.QueryOutput{}, nil
}

func TestExpiryPartition(t *testing.T) {
	s := New(expiryClient{t: t}, "table")
	_, err := s.ListExpired(t.Context(), time.Unix(0, 0))
	check(t, err, nil)
}

func runLedgerEncodingCase(t *testing.T, day time.Time, n int) {
	t.Helper()
	c := &counterClient{}
	s := New(c, "table")
	for i := range max(n, 1) {
		at := day.Add(time.Duration(i) * 24 * time.Hour / time.Duration(max(n, 1)))
		b := s.batch()
		check(t, s.recordUsage(t.Context(), b, rg.Reservation{SettledAt: &at, Actual: rg.ResourceCost{"requests": int64(min(n, 1))}}), nil)
		if n == 0 {
			if len(b.ops) != 0 {
				t.Fatal("zero usage wrote a ledger row")
			}
			return
		}
		if len(b.ops) != 1 || b.ops[0].Put == nil {
			t.Fatal(b.ops)
		}
		c.row = b.ops[0].Put.Item
	}
	d, err := s.day(t.Context(), day)
	check(t, err, nil)
	if len(d.hours) != 24 || d.totals["requests"] != int64(n) {
		t.Fatal(d)
	}
}

func TestLedgerEncoding(t *testing.T) {
	day := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, n := range []int{0, 3000} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			runLedgerEncodingCase(t, day, n)
		})
	}
}

func testGovernorUsageReads(t *testing.T, g *rg.Governor, s *Store, now *time.Time) {
	t.Helper()
	ctx := t.Context()
	meter := s.Meter()
	meter.Reset()
	for range 100 {
		*now = now.Add(time.Minute)
		_, err := g.GetUsage(ctx)
		check(t, err, nil)
	}
	if got := meter.Snapshot(); got.Write != 0 || got.Read <= 0 {
		t.Fatalf("100 reads consumed %+v", got)
	}
}

func testGovernorDailyCommits(t *testing.T, g *rg.Governor, s *Store, now *time.Time) {
	t.Helper()
	ctx := t.Context()
	meter := s.Meter()
	var tenth float64
	for i := 1; i <= 400; i++ {
		r, err := g.Reserve(ctx, now.Format(time.DateOnly), rg.ResourceCost{"requests": 1})
		check(t, err, nil)
		meter.Reset()
		check(t, g.Commit(ctx, r.ID, r.Reserved), nil)
		writes := meter.Snapshot().Write
		if i == 10 {
			tenth = writes
		}
		if i == 400 && (writes <= 0 || writes > tenth) {
			t.Fatalf("commit 10 used %g writes, commit 400 used %g", tenth, writes)
		}
		*now = now.AddDate(0, 0, 1)
	}
}

func TestGovernorCapacity(t *testing.T) {
	for _, operation := range []string{"daily commits", "usage reads"} {
		t.Run(operation, func(t *testing.T) {
			s := fresh(t)
			now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
			g, err := rg.New(s, func() time.Time { return now }, rg.Policy{Limits: []rg.Limit{{Resource: "requests", Period: "month", Limit: 1000}}})
			check(t, err, nil)
			if operation == "usage reads" {
				testGovernorUsageReads(t, g, s, &now)
				return
			}
			testGovernorDailyCommits(t, g, s, &now)
		})
	}
}
