package dynamodb

import (
	"context"
	"fmt"
	"testing"
	"time"

	sdk "github.com/aws/aws-sdk-go-v2/service/dynamodb"
	rg "github.com/univers42/jobRadar42/pkg/resourcegovernor"
	"github.com/univers42/jobRadar42/pkg/resourcegovernor/storetest"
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

func TestExistingGovernor(t *testing.T) {
	ctx, s := t.Context(), fresh(t)
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	r := rg.Reservation{ID: "old", State: rg.Open, ValidUntil: at, Periods: []string{"M#2026-01"}, Reserved: rg.ResourceCost{"requests": 1}}
	row, err := encode(key{"RSV", r.ID}, &r, 1)
	check(t, err, nil)
	b := s.batch()
	b.putItem(row, 0)
	b.put(governorKey(), &rg.State{Mode: rg.Normal}, 0)
	check(t, b.saveCounters(r.Periods[0], rg.Counters{Claimed: r.Reserved}, nil), nil)
	check(t, s.transact(ctx, b), nil)
	for range 2 {
		state, err := s.LoadState(ctx)
		check(t, err, nil)
		if !state.OpenedPeriods[r.Periods[0]] {
			t.Fatal(state)
		}
		expired, err := s.ListExpired(ctx, at)
		check(t, err, nil)
		if len(expired) != 1 || expired[0].ID != r.ID {
			t.Fatal(expired)
		}
	}
}

func TestLedgerEncoding(t *testing.T) {
	day := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, n := range []int{0, 3000} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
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
		})
	}
}
