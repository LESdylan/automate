package dynamodb

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
	"github.com/LESdylan/automate/pkg/resourcegovernor/storetest"
	sdk "github.com/aws/aws-sdk-go-v2/service/dynamodb"
)

type countedGets struct {
	API
	gets map[key]int
}

func (c countedGets) GetItem(ctx context.Context, in *sdk.GetItemInput, opts ...func(*sdk.Options)) (*sdk.GetItemOutput, error) {
	c.gets[key{stringAttr(in.Key, "PK"), stringAttr(in.Key, "SK")}]++
	return c.API.GetItem(ctx, in, opts...)
}

func (c countedGets) governorGets() int {
	n := 0
	for k, count := range c.gets {
		if k == governorKey() || k.pk == "QUOTA" || strings.HasPrefix(k.pk, "LEDGER#") {
			n += count
		}
	}
	return n
}

func cycle(t *testing.T, ctx context.Context, g *rg.Governor, id string) rg.UsageReport {
	t.Helper()
	r, err := g.Reserve(ctx, id, rg.ResourceCost{"requests": 2})
	check(t, err, nil)
	check(t, g.MarkStarted(ctx, r.ID), nil)
	_, err = g.GetOperatingMode(ctx)
	check(t, err, nil)
	_, err = g.PauseState(ctx)
	check(t, err, nil)
	check(t, g.Commit(ctx, r.ID, rg.ResourceCost{"requests": 1}), nil)
	u, err := g.GetUsage(ctx)
	check(t, err, nil)
	return u
}

func cachedGovernor(t *testing.T) (*rg.Governor, *rg.Governor, countedGets) {
	t.Helper()
	g, elsewhere, counted, _ := cachedGovernorStore(t)
	return g, elsewhere, counted
}

func cachedGovernorStore(t *testing.T) (*rg.Governor, *rg.Governor, countedGets, *Store) {
	t.Helper()
	s := fresh(t)
	counted := countedGets{API: s.client, gets: map[key]int{}}
	other := New(s.client, s.table)
	s.client = counted
	now := time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	policy := rg.Policy{Limits: []rg.Limit{{Resource: "requests", Period: "month", Limit: 1000}}}
	g, err := rg.New(s, clock, policy)
	check(t, err, nil)
	elsewhere, err := rg.New(other, clock, policy)
	check(t, err, nil)
	return g, elsewhere, counted, other
}

func TestReadCacheServesGovernorRowsOncePerRun(t *testing.T) {
	g, _, counted := cachedGovernor(t)
	plain := t.Context()
	cycle(t, plain, g, "warm")
	clear(counted.gets)
	cycle(t, plain, g, "uncached")
	uncached := counted.governorGets()
	clear(counted.gets)
	run := WithReadCache(plain)
	got := cycle(t, run, g, "cached")
	cached := counted.governorGets()
	if cached > 5 || uncached < 4*cached {
		t.Fatalf("governor rows read %d times with the cache and %d without", cached, uncached)
	}
	want, err := g.GetUsage(plain)
	check(t, err, nil)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("cached usage = %+v, stored usage = %+v", got, want)
	}
	before := len(counted.gets)
	_, err = g.Reserve(run, "lookup", rg.ResourceCost{"requests": 1})
	check(t, err, nil)
	if counted.gets[key{"RSV", "lookup"}] == 0 || len(counted.gets) == before {
		t.Fatal("a row outside the governor's accounting was served from the cache")
	}
}

func TestReadCacheCannotAdmitWorkAfterAnotherProcessPauses(t *testing.T) {
	g, elsewhere, _ := cachedGovernor(t)
	plain := t.Context()
	run := WithReadCache(plain)
	cycle(t, run, g, "first")
	check(t, elsewhere.Pause(plain, "maintenance", "admin"), nil)
	if _, err := g.Reserve(run, "second", rg.ResourceCost{"requests": 1}); err == nil {
		t.Fatal("a reservation was admitted from a stale view after a pause")
	} else {
		check(t, err, rg.ErrPaused)
	}
	p, err := g.PauseState(run)
	check(t, err, nil)
	if !p.Paused {
		t.Fatal("the run still sees the state from before the refused write")
	}
	p, err = g.PauseState(WithReadCache(plain))
	check(t, err, nil)
	if !p.Paused {
		t.Fatal("a new run does not see the pause")
	}
}

func TestReadCacheRefusesWorkWhenAccountingRowsVanish(t *testing.T) {
	g, _, _, other := cachedGovernorStore(t)
	plain := t.Context()
	run := WithReadCache(plain)
	cycle(t, run, g, "first")
	const month = "M#2026-01"
	c, err := other.counters(plain, month)
	check(t, err, nil)
	b := other.batch()
	b.remove(key{"QUOTA", month}, c.Version)
	check(t, other.transact(plain, b), nil)
	if _, err = g.Reserve(run, "second", rg.ResourceCost{"requests": 1}); err == nil {
		t.Fatal("a reservation was admitted after its quota row vanished")
	}
	_, err = g.Reserve(WithReadCache(plain), "third", rg.ResourceCost{"requests": 1})
	check(t, err, rg.ErrUnreliable)
}

func TestReadCacheKeepsUsageRecordedByAnotherProcess(t *testing.T) {
	g, elsewhere, _ := cachedGovernor(t)
	plain := t.Context()
	run := WithReadCache(plain)
	mine, err := g.Reserve(run, "mine", rg.ResourceCost{"requests": 2})
	check(t, err, nil)
	check(t, g.MarkStarted(run, mine.ID), nil)
	theirs, err := elsewhere.Reserve(plain, "theirs", rg.ResourceCost{"requests": 5})
	check(t, err, nil)
	check(t, elsewhere.MarkStarted(plain, theirs.ID), nil)
	check(t, elsewhere.Commit(plain, theirs.ID, rg.ResourceCost{"requests": 5}), nil)
	check(t, g.Commit(run, mine.ID, rg.ResourceCost{"requests": 2}), nil)
	for name, ctx := range map[string]context.Context{"stored": plain, "run": run} {
		u, err := g.GetUsage(ctx)
		check(t, err, nil)
		if u.Used["requests"] != 7 || u.Claimed["requests"] != 7 {
			t.Fatalf("%s usage = %+v, want 7 used and claimed", name, u)
		}
	}
}

func TestFreshReadsEmptiesTheRunCache(t *testing.T) {
	g, elsewhere, counted := cachedGovernor(t)
	plain := t.Context()
	run := WithReadCache(plain)
	cycle(t, run, g, "first")
	check(t, elsewhere.Pause(plain, "maintenance", "admin"), nil)
	clear(counted.gets)
	p, err := g.PauseState(FreshReads(run))
	check(t, err, nil)
	if !p.Paused || counted.gets[governorKey()] != 1 {
		t.Fatalf("pause = %+v after %d reads of the state row", p, counted.gets[governorKey()])
	}
	if FreshReads(plain) != plain {
		t.Fatal("a context without a cache was replaced")
	}
}

type runScoped struct {
	*Store
	cache *readCache
}

func (r runScoped) in(ctx context.Context) context.Context {
	return context.WithValue(ctx, readCacheKey{}, r.cache)
}

func (r runScoped) LoadState(ctx context.Context) (rg.State, error) {
	return r.Store.LoadState(r.in(ctx))
}

func (r runScoped) SaveState(ctx context.Context, s rg.State) error {
	return r.Store.SaveState(r.in(ctx), s)
}

func (r runScoped) LoadCounters(ctx context.Context, periods []string, now, start time.Time) (rg.Ledger, error) {
	return r.Store.LoadCounters(r.in(ctx), periods, now, start)
}

func (r runScoped) Create(ctx context.Context, v rg.Reservation, claims []rg.Claim, s rg.State) (rg.Reservation, error) {
	return r.Store.Create(r.in(ctx), v, claims, s)
}

func (r runScoped) Transition(ctx context.Context, before, after rg.Reservation, s rg.State) error {
	return r.Store.Transition(r.in(ctx), before, after, s)
}

func (r runScoped) Get(ctx context.Context, id string) (rg.Reservation, error) {
	return r.Store.Get(r.in(ctx), id)
}

func (r runScoped) ListExpired(ctx context.Context, now time.Time) ([]rg.Reservation, error) {
	return r.Store.ListExpired(r.in(ctx), now)
}

func TestGovernorContractHoldsInsideOneRun(t *testing.T) {
	storetest.Run(t, func(t *testing.T) rg.Store {
		return runScoped{Store: fresh(t), cache: &readCache{rows: map[key]item{}}}
	})
}
