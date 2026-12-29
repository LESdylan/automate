package resourcegovernor_test

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"testing"
	"time"

	rg "github.com/univers42/jobRadar42/pkg/resourcegovernor"
	"github.com/univers42/jobRadar42/pkg/resourcegovernor/memstore"
)

type fixture struct {
	*testing.T
	context.Context
	*rg.Governor
	store  rg.Store
	now    time.Time
	policy rg.Policy
}

func setup(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{T: t, Context: t.Context(), store: memstore.New(), now: time.Date(2026, 1, 31, 12, 0, 0, 0, time.UTC),
		policy: rg.Policy{Limits: []rg.Limit{
			{Resource: "units", Period: "month", Class: "billing", Limit: 100},
			{Resource: "attempts", Period: "day", Class: "application", Limit: 100},
		}}}
	f.restart()
	return f
}

func (f *fixture) restart() {
	f.Helper()
	g, err := rg.New(f.store, func() time.Time { return f.now }, f.policy)
	check(f.T, err, nil)
	f.Governor = g
}

func check(t *testing.T, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("got error %v, want %v", err, want)
	}
}

func units(n int64) rg.ResourceCost { return rg.ResourceCost{"units": n} }

func (f *fixture) reserve(id string, n int64) rg.Reservation {
	f.Helper()
	r, err := f.Reserve(f.Context, id, units(n))
	check(f.T, err, nil)
	return r
}

func (f *fixture) usage() rg.UsageReport {
	f.Helper()
	u, err := f.GetUsage(f.Context)
	check(f.T, err, nil)
	return u
}

func (f *fixture) mode(want rg.OperatingMode) {
	f.Helper()
	m, err := f.GetOperatingMode(f.Context)
	check(f.T, err, nil)
	if m != want {
		f.Fatalf("got mode %q, want %q", m, want)
	}
}

func (f *fixture) snapshot(age time.Duration, actual, forecast int64) rg.UsageSnapshot {
	return rg.UsageSnapshot{Period: f.now.Format("M#2006-01"), SampledAt: f.now.Add(-age), Actual: units(actual), Forecast: units(forecast), Limits: units(100)}
}

func TestSpecification(t *testing.T) {
	for _, tc := range []struct {
		name string
		run  func(*fixture)
	}{
		{"last headroom", func(f *fixture) {
			f.reserve("base", 85)
			_, err := f.Reserve(f.Context, "lose", rg.ResourceCost{"units": 6, "attempts": 1})
			check(f.T, err, rg.ErrQuotaExceeded)
			var quota *rg.QuotaError
			if !errors.As(err, &quota) || quota.Resource != "units" {
				f.Fatalf("missing limiting resource: %v", err)
			}
			_, err = f.store.Get(f.Context, "lose")
			check(f.T, err, rg.ErrNotFound)
			if u := f.usage(); u.Claimed["attempts"] != 0 || u.Claimed["units"] != 85 {
				f.Fatal(u)
			}
			f.reserve("win", 5)
			_, err = f.Reserve(f.Context, "late", units(5))
			check(f.T, err, rg.ErrPaused)
		}},
		{"duplicate ID", func(f *fixture) {
			r := f.reserve("id", 10)
			f.now = f.now.Add(time.Minute)
			again := f.reserve("id", 10)
			if !r.ValidUntil.Equal(again.ValidUntil) || f.usage().Claimed["units"] != 10 {
				f.Fatal(again)
			}
			_, err := f.Reserve(f.Context, "id", units(9))
			check(f.T, err, rg.ErrConflict)
			_, err = f.ReserveEmergency(f.Context, "id", units(10))
			check(f.T, err, rg.ErrConflict)
			check(f.T, f.MarkStarted(f.Context, "id"), nil)
			check(f.T, f.MarkStarted(f.Context, "id"), rg.ErrConflict)
		}},
		{"commit replay", func(f *fixture) {
			f.reserve("id", 10)
			for range 2 {
				check(f.T, f.Commit(f.Context, "id", units(6)), nil)
			}
			check(f.T, f.Commit(f.Context, "id", units(7)), rg.ErrConflict)
			check(f.T, f.Release(f.Context, "id"), rg.ErrConflict)
			if u := f.usage(); u.Claimed["units"] != 6 || u.Used["units"] != 6 {
				f.Fatal(u)
			}
			if r := f.reserve("id", 10); r.Actual["units"] != 6 || r.SettledAt == nil {
				f.Fatal(r)
			}
		}},
		{"unsafe release and crash recovery", func(f *fixture) {
			f.now = f.now.Add(12*time.Hour - time.Minute)
			r := f.reserve("id", 10)
			check(f.T, f.MarkStarted(f.Context, "id"), nil)
			check(f.T, f.Release(f.Context, "id"), rg.ErrConflict)
			f.now = f.now.Add(5 * time.Minute)
			f.restart()
			for range 2 {
				check(f.T, f.SettleExpired(f.Context, f.now), nil)
			}
			check(f.T, f.Release(f.Context, "id"), rg.ErrConflict)
			check(f.T, f.Commit(f.Context, "id", units(1)), rg.ErrConflict)
			f.assertPeriods(r.Periods, 10)
			if u := f.usage(); u.Used["units"] != 0 {
				f.Fatal(u)
			}
		}},
		{"safe release", func(f *fixture) {
			f.reserve("id", 10)
			for range 2 {
				check(f.T, f.Release(f.Context, "id"), nil)
			}
			check(f.T, f.MarkStarted(f.Context, "id"), rg.ErrConflict)
			if u := f.usage(); u.Claimed["units"] != 0 || u.Used["units"] != 0 {
				f.Fatal(u)
			}
		}},
		{"underestimate", func(f *fixture) {
			f.reserve("id", 2)
			check(f.T, f.Commit(f.Context, "id", units(3)), nil)
			f.restart()
			if u := f.usage(); u.Mode != rg.Paused || u.Reason == "" || u.Used["units"] != 3 || u.Claimed["units"] != 3 {
				f.Fatal(u)
			}
			_, err := f.Reserve(f.Context, "more", units(1))
			check(f.T, err, rg.ErrPaused)
		}},
		{"shared account", func(f *fixture) {
			f.now = f.now.Add(-25 * time.Hour)
			f.reserve("first", 32)
			check(f.T, f.Commit(f.Context, "first", units(32)), nil)
			f.now = f.now.Add(25 * time.Hour)
			f.reserve("last", 8)
			check(f.T, f.Commit(f.Context, "last", units(8)), nil)
			check(f.T, f.Reconcile(f.Context, f.snapshot(0, 55, 55)), nil)
			if u := f.usage(); u.Used["units"] != 40 || u.Effective["units"] != 63 {
				f.Fatal(u)
			}
			_, err := f.Reserve(f.Context, "too much", units(28))
			check(f.T, err, rg.ErrQuotaExceeded)
		}},
		{"forecast", func(f *fixture) {
			check(f.T, f.Reconcile(f.Context, f.snapshot(0, 40, 80)), nil)
			f.mode(rg.Critical)
			f.reserve("id", 10)
			if u := f.usage(); u.Mode != rg.Paused || u.Projected["units"] != 80 {
				f.Fatal(u)
			}
		}},
		{"recovery", func(f *fixture) {
			f.reserve("first", 80)
			f.mode(rg.Critical)
			check(f.T, f.Release(f.Context, "first"), nil)
			f.now = f.now.Add(29 * time.Minute)
			f.mode(rg.Critical)
			f.reserve("breach", 80)
			check(f.T, f.Release(f.Context, "breach"), nil)
			f.restart()
			f.now = f.now.Add(29 * time.Minute)
			f.mode(rg.Critical)
			for i, m := range []rg.OperatingMode{rg.Restricted, rg.Optimized, rg.Normal} {
				if i == 0 {
					f.now = f.now.Add(time.Minute)
				} else {
					f.now = f.now.Add(30 * time.Minute)
				}
				f.mode(m)
			}
		}},
		{"emergency ceiling", func(f *fixture) {
			f.reserve("ordinary", 90)
			_, err := f.Reserve(f.Context, "denied", units(1))
			check(f.T, err, rg.ErrPaused)
			r, err := f.ReserveEmergency(f.Context, "control", units(5))
			check(f.T, err, nil)
			if !r.Emergency || f.usage().Claimed["units"] != 95 {
				f.Fatal(r)
			}
			check(f.T, f.MarkStarted(f.Context, "control"), nil)
			_, err = f.ReserveEmergency(f.Context, "excess", units(1))
			check(f.T, err, rg.ErrQuotaExceeded)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) { tc.run(setup(t)) })
	}
}

func TestBoundaries(t *testing.T) {
	for _, tc := range []struct {
		n    int64
		want rg.OperatingMode
	}{{49, rg.Normal}, {50, rg.Optimized}, {70, rg.Restricted}, {80, rg.Critical}, {90, rg.Paused}} {
		t.Run(string(tc.want), func(t *testing.T) {
			f := setup(t)
			f.reserve("hold", tc.n)
			f.mode(tc.want)
		})
	}
}

func TestSnapshotAge(t *testing.T) {
	for _, tc := range []struct {
		age  time.Duration
		want rg.OperatingMode
	}{
		{36 * time.Hour, rg.Normal}, {36*time.Hour + 1, rg.Restricted}, {72 * time.Hour, rg.Restricted}, {72*time.Hour + 1, rg.Paused},
	} {
		t.Run(tc.age.String(), func(t *testing.T) {
			f := setup(t)
			f.policy.RequireSnapshot = true
			f.restart()
			check(t, f.Reconcile(f.Context, f.snapshot(tc.age, 0, 0)), nil)
			f.mode(tc.want)
		})
	}
}

type unreadable struct{ rg.Store }

func (s unreadable) LoadCounters(context.Context, []string, time.Time, time.Time) (rg.Ledger, error) {
	return rg.Ledger{}, errors.New("read failure")
}

func TestFailClosed(t *testing.T) {
	for _, reason := range []string{"ledger failure", "missing baseline"} {
		t.Run(reason, func(t *testing.T) {
			f := setup(t)
			if reason == "ledger failure" {
				f.store = unreadable{f.store}
			} else {
				f.policy.RequireSnapshot = true
			}
			f.restart()
			m, err := f.GetOperatingMode(f.Context)
			if m != rg.Paused {
				t.Fatal(m)
			}
			check(t, err, rg.ErrUnreliable)
			_, err = f.Reserve(f.Context, "id", units(1))
			check(t, err, rg.ErrUnreliable)
		})
	}
}

func TestConcurrentReservations(t *testing.T) {
	for _, size := range []int64{2, 7, 90} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			f := setup(t)
			results := make(chan error, 64)
			for i := range cap(results) {
				go func() { _, err := f.Reserve(f.Context, fmt.Sprint(i), units(size)); results <- err }()
			}
			var count int64
			for range cap(results) {
				err := <-results
				if err == nil {
					count++
				} else if !errors.Is(err, rg.ErrQuotaExceeded) && !errors.Is(err, rg.ErrPaused) {
					t.Error(err)
				}
				if got := f.usage().Claimed["units"]; got > 90 {
					t.Fatalf("claimed %d", got)
				}
			}
			if count != 90/size || f.usage().Claimed["units"] != count*size {
				t.Fatalf("admitted %d requests at %d", count, size)
			}
		})
	}
}

func (f *fixture) assertPeriods(periods []string, n int64) {
	f.Helper()
	ledger, err := f.store.LoadCounters(f.Context, periods, f.now, f.now.Add(-24*time.Hour))
	check(f.T, err, nil)
	for _, key := range periods {
		c := ledger.Periods[key]
		if c.Used["units"] != n || c.Claimed["units"] != n {
			f.Fatalf("%s: %+v", key, c)
		}
	}
}

func TestRollover(t *testing.T) {
	for _, action := range []string{"commit", "expire without dispatch"} {
		t.Run(action, func(t *testing.T) {
			f := setup(t)
			f.now = f.now.Add(12*time.Hour - time.Minute).In(time.FixedZone("east", 7200))
			r := f.reserve("id", 10)
			if !slices.Equal(r.Periods, []string{"M#2026-01", "D#2026-01-31"}) {
				t.Fatal(r)
			}
			f.now = f.now.Add(2 * time.Minute)
			n := int64(6)
			if action == "commit" {
				check(t, f.Commit(f.Context, "id", units(n)), nil)
			} else {
				f.now = r.ValidUntil
				check(t, f.MarkStarted(f.Context, "id"), rg.ErrConflict)
				check(t, f.Release(f.Context, "id"), rg.ErrConflict)
				n = 10
			}
			f.assertPeriods(r.Periods, n)
			f.assertPeriods([]string{"M#2026-02", "D#2026-02-01"}, 0)
			check(t, f.Reconcile(f.Context, f.snapshot(0, 5, 5)), nil)
			if u := f.usage(); u.Effective["units"] != 5+n {
				t.Fatal(u)
			}
		})
	}
}

func TestManualPause(t *testing.T) {
	for _, unsafe := range []bool{false, true} {
		t.Run(fmt.Sprint(unsafe), func(t *testing.T) {
			f := setup(t)
			if unsafe {
				check(t, f.Reconcile(f.Context, f.snapshot(0, 90, 90)), nil)
			}
			check(t, f.Pause(f.Context, "maintenance", "operator"), nil)
			f.now = f.now.Add(time.Hour)
			f.restart()
			p, err := f.PauseState(f.Context)
			check(t, err, nil)
			if !p.Manual || !p.Paused || p.Actor != "operator" || p.Reason != "maintenance" {
				t.Fatal(p)
			}
			f.mode(rg.Paused)
			_, err = f.Reserve(f.Context, "ordinary", units(1))
			check(t, err, rg.ErrPaused)
			_, err = f.ReserveEmergency(f.Context, "recovery", units(1))
			check(t, err, nil)
			err = f.Resume(f.Context, "operator")
			if unsafe {
				check(t, err, rg.ErrPaused)
				f.mode(rg.Paused)
			} else {
				check(t, err, nil)
				f.mode(rg.Normal)
			}
		})
	}
}

func TestValidation(t *testing.T) {
	for _, cost := range []rg.ResourceCost{nil, {}, units(-1), {"unknown": 1}} {
		t.Run(fmt.Sprint(cost), func(t *testing.T) {
			f := setup(t)
			_, err := f.Reserve(f.Context, "id", cost)
			check(t, err, rg.ErrInvalid)
		})
	}
	for _, change := range []func(*rg.Policy){
		func(p *rg.Policy) { p.Limits = nil },
		func(p *rg.Policy) { p.Limits[0].Limit = 0 },
		func(p *rg.Policy) { p.Limits[0].Period = "year" },
		func(p *rg.Policy) { p.Limits[0].CutoffBasisPoints = 9001 },
		func(p *rg.Policy) { p.Limits[0].EmergencyBasisPoints = 9501 },
		func(p *rg.Policy) { p.Limits[0].EmergencyBasisPoints = 8900 },
		func(p *rg.Policy) { p.SnapshotHardAge = time.Hour },
		func(p *rg.Policy) { p.ReservationTTL = -1 },
		func(p *rg.Policy) { p.Limits = append(p.Limits, p.Limits[0]) },
	} {
		p := setup(t).policy
		change(&p)
		check(t, p.Validate(), rg.ErrInvalid)
	}
}

func TestIntegerAdmission(t *testing.T) {
	for _, limit := range []int64{11, math.MaxInt64} {
		t.Run(fmt.Sprint(limit), func(t *testing.T) {
			f := setup(t)
			f.policy.Limits[0].Limit = limit
			f.restart()
			cutoff := limit/10*9 + limit%10*9/10
			d, err := f.Evaluate(f.Context, units(cutoff+1))
			check(t, err, nil)
			if d.Allowed || d.Reason == "" {
				t.Fatal(d)
			}
			f.reserve("fit", cutoff)
			_, err = f.Reserve(f.Context, "excess", units(1))
			check(t, err, rg.ErrQuotaExceeded)
		})
	}
}

func TestInterruptedRecovery(t *testing.T) {
	for _, interruption := range []string{"ledger", "snapshot"} {
		t.Run(interruption, func(t *testing.T) {
			f := setup(t)
			f.reserve("hold", 80)
			check(t, f.Release(f.Context, "hold"), nil)
			f.now = f.now.Add(29 * time.Minute)
			original := f.store
			if interruption == "ledger" {
				f.store = unreadable{original}
			} else {
				f.policy.RequireSnapshot = true
			}
			f.restart()
			mode, err := f.GetOperatingMode(f.Context)
			check(t, err, rg.ErrUnreliable)
			if mode != rg.Paused {
				t.Fatal(mode)
			}
			f.store = original
			f.restart()
			if interruption == "snapshot" {
				check(t, f.Reconcile(f.Context, f.snapshot(0, 0, 0)), nil)
			}
			f.mode(rg.Paused)
			f.now = f.now.Add(29 * time.Minute)
			f.mode(rg.Paused)
			f.now = f.now.Add(time.Minute)
			f.mode(rg.Critical)
		})
	}
}

func TestVelocity(t *testing.T) {
	for _, tc := range []struct {
		name            string
		remaining       time.Duration
		used, projected int64
	}{{"units", 36 * time.Hour, 32, 80}, {"attempts", 16 * time.Hour, 48, 80}} {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t)
			f.now = f.now.Add(12*time.Hour - tc.remaining)
			cost := rg.ResourceCost{tc.name: tc.used}
			r, err := f.Reserve(f.Context, "hold", cost)
			check(t, err, nil)
			check(t, f.Commit(f.Context, r.ID, cost), nil)
			if u := f.usage(); u.Projected[tc.name] != tc.projected || u.Mode != rg.Critical {
				t.Fatal(u)
			}
			f.now = f.now.Add(24 * time.Hour)
			ledger, err := f.store.LoadCounters(f.Context, r.Periods, f.now, f.now.Add(-24*time.Hour))
			check(t, err, nil)
			if ledger.Recent[tc.name] != 0 {
				t.Fatal(ledger)
			}
		})
	}
}

func TestSnapshotIntegrity(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*rg.UsageSnapshot)
	}{
		{"missing actual", func(s *rg.UsageSnapshot) { s.Actual = nil }},
		{"missing forecast", func(s *rg.UsageSnapshot) { s.Forecast = nil }},
		{"limit mismatch", func(s *rg.UsageSnapshot) { s.Limits = units(101) }},
		{"missing limit", func(s *rg.UsageSnapshot) { s.Limits = nil }},
		{"future", func(s *rg.UsageSnapshot) { s.SampledAt = s.SampledAt.Add(time.Hour) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t)
			f.policy.RequireSnapshot = true
			f.restart()
			snapshot := f.snapshot(36*time.Hour, 10, 20)
			check(t, f.Reconcile(f.Context, snapshot), nil)
			snapshot.Actual["units"] = 100
			f.now = f.now.Add(time.Second)
			next := f.snapshot(0, 0, 0)
			tc.mutate(&next)
			check(t, f.Reconcile(f.Context, next), rg.ErrInvalid)
			if u := f.usage(); u.Effective["units"] != 10 || u.Mode != rg.Restricted {
				t.Fatal(u)
			}
		})
	}
}

func TestTransitionRace(t *testing.T) {
	for _, action := range []string{"start or cancel", "commit or expire"} {
		t.Run(action, func(t *testing.T) {
			f := setup(t)
			r := f.reserve("id", 10)
			result := make(chan error, 1)
			if action == "start or cancel" {
				go func() { result <- f.MarkStarted(f.Context, r.ID) }()
				release := f.Release(f.Context, r.ID)
				if start := <-result; start == nil {
					check(t, release, rg.ErrConflict)
				} else {
					check(t, start, rg.ErrConflict)
					check(t, release, nil)
				}
			} else {
				go func() { result <- f.Commit(f.Context, r.ID, units(6)) }()
				check(t, f.SettleExpired(f.Context, r.ValidUntil), nil)
				if err := <-result; err == nil {
					f.assertPeriods(r.Periods, 6)
				} else {
					check(t, err, rg.ErrConflict)
					f.assertPeriods(r.Periods, 10)
				}
			}
		})
	}
}

func TestCommitOverflow(t *testing.T) {
	for _, amount := range []int64{-1, math.MaxInt64} {
		t.Run(fmt.Sprint(amount), func(t *testing.T) {
			f := setup(t)
			f.reserve("first", 1)
			f.reserve("second", 1)
			check(t, f.Commit(f.Context, "first", units(amount)), rg.ErrInvalid)
			if u := f.usage(); u.Claimed["units"] != 2 || u.Used["units"] != 0 {
				t.Fatal(u)
			}
		})
	}
}

func TestTerminalRetention(t *testing.T) {
	for _, action := range []string{"commit", "release"} {
		t.Run(action, func(t *testing.T) {
			f := setup(t)
			f.reserve("id", 10)
			settle := func() error {
				if action == "commit" {
					return f.Commit(f.Context, "id", units(5))
				}
				return f.Release(f.Context, "id")
			}
			check(t, settle(), nil)
			f.now = f.now.Add(7*24*time.Hour - time.Nanosecond)
			check(t, settle(), nil)
			f.now = f.now.Add(time.Nanosecond)
			check(t, settle(), rg.ErrNotFound)
		})
	}
}

type interruptedCreation struct {
	rg.Store
	pause func() error
}

func (s interruptedCreation) Create(ctx context.Context, r rg.Reservation, claims []rg.Claim, state rg.State) (rg.Reservation, error) {
	if err := s.pause(); err != nil {
		return rg.Reservation{}, err
	}
	return s.Store.Create(ctx, r, claims, state)
}

func TestPauseDuringAdmission(t *testing.T) {
	for _, emergency := range []bool{false, true} {
		t.Run(fmt.Sprint(emergency), func(t *testing.T) {
			f := setup(t)
			control := f.Governor
			f.store = interruptedCreation{f.store, func() error { return control.Pause(f.Context, "maintenance", "operator") }}
			f.restart()
			if emergency {
				_, err := f.ReserveEmergency(f.Context, "id", units(5))
				check(t, err, nil)
				if f.usage().Claimed["units"] != 5 {
					t.Fatal("emergency reservation missing")
				}
			} else {
				_, err := f.Reserve(f.Context, "id", units(5))
				check(t, err, rg.ErrPaused)
				if f.usage().Claimed["units"] != 0 {
					t.Fatal("paused work was charged")
				}
			}
			f.mode(rg.Paused)
		})
	}
}

type inconsistent struct {
	rg.Store
	fault string
}

func (s inconsistent) LoadCounters(ctx context.Context, keys []string, now, start time.Time) (rg.Ledger, error) {
	ledger, err := s.Store.LoadCounters(ctx, keys, now, start)
	if err != nil {
		return rg.Ledger{}, err
	}
	switch s.fault {
	case "period absent":
		delete(ledger.Periods, keys[0])
	case "negative":
		ledger.Periods[keys[0]] = rg.Counters{Claimed: units(-1)}
	case "used exceeds claimed":
		ledger.Periods[keys[1]] = rg.Counters{Claimed: units(1), Used: units(2)}
	case "no observation":
		ledger.Observed = 0
	}
	return ledger, nil
}

func TestLedgerIntegrity(t *testing.T) {
	for _, fault := range []string{"period absent", "negative", "used exceeds claimed", "no observation"} {
		t.Run(fault, func(t *testing.T) {
			f := setup(t)
			f.store = inconsistent{f.store, fault}
			f.restart()
			_, err := f.Reserve(f.Context, "id", units(1))
			check(t, err, rg.ErrUnreliable)
			_, err = f.store.Get(f.Context, "id")
			check(t, err, rg.ErrNotFound)
		})
	}
}

func TestFutureBucket(t *testing.T) {
	now := time.Unix(0, 0).UTC()
	for _, delta := range []time.Duration{time.Nanosecond, 24 * time.Hour} {
		t.Run(delta.String(), func(t *testing.T) {
			l, err := rg.NewLedger(now, now.Add(-24*time.Hour))
			check(t, err, nil)
			check(t, l.AddBucket(now.Add(delta), units(3)), nil)
			if l.Recent["units"] != 3 || l.Overlap["units"] != 3 {
				t.Fatal(l)
			}
		})
	}
}

func TestReadClock(t *testing.T) {
	for _, operation := range []string{"usage", "mode", "evaluate", "pause state", "sweep", "reserve replay", "commit replay", "resume"} {
		t.Run(operation, func(t *testing.T) {
			f := setup(t)
			r := f.reserve("done", 1)
			check(t, f.Commit(f.Context, r.ID, r.Reserved), nil)
			before, err := f.store.LoadState(f.Context)
			check(t, err, nil)
			f.now = f.now.Add(2 * time.Minute)
			switch operation {
			case "usage":
				_, err = f.GetUsage(f.Context)
			case "mode":
				_, err = f.GetOperatingMode(f.Context)
			case "evaluate":
				_, err = f.Evaluate(f.Context, units(1))
			case "pause state":
				_, err = f.PauseState(f.Context)
			case "sweep":
				err = f.SettleExpired(f.Context, f.now)
			case "reserve replay":
				_, err = f.Reserve(f.Context, r.ID, r.Reserved)
			case "commit replay":
				err = f.Commit(f.Context, r.ID, r.Reserved)
			case "resume":
				err = f.Resume(f.Context, "operator")
			}
			check(t, err, nil)
			after, err := f.store.LoadState(f.Context)
			check(t, err, nil)
			if after.Version != before.Version || !after.LastActedAt.Equal(before.LastActedAt) {
				t.Fatalf("read changed state from %+v to %+v", before, after)
			}
		})
	}
}

type resetConflict struct {
	rg.Store
	writes int
}

func (s *resetConflict) SaveState(ctx context.Context, state rg.State) error {
	s.writes++
	if s.writes == 1 {
		if err := s.Store.SaveState(ctx, rg.State{Version: state.Version, LastActedAt: state.LastActedAt.Add(time.Hour)}); err != nil {
			return err
		}
	}
	return s.Store.SaveState(ctx, state)
}

func TestResetConflict(t *testing.T) {
	f := setup(t)
	s := &resetConflict{Store: f.store}
	f.store = s
	f.restart()
	check(t, f.ResetClock(f.Context, f.now, "operator", "repair"), rg.ErrConflict)
	state, err := s.LoadState(f.Context)
	check(t, err, nil)
	if s.writes != 1 || state.Pause.Manual || !state.LastActedAt.Equal(f.now.Add(time.Hour)) {
		t.Fatalf("writes %d, state %+v", s.writes, state)
	}
}
