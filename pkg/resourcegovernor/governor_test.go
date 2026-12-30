package resourcegovernor_test

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"testing"
	"time"

	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
	"github.com/LESdylan/automate/pkg/resourcegovernor/memstore"
)

type fixture struct {
	*testing.T
	*rg.Governor
	store  rg.Store
	now    time.Time
	policy rg.Policy
}

func setup(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{T: t, store: memstore.New(), now: time.Date(2026, 1, 31, 12, 0, 0, 0, time.UTC),
		policy: rg.Policy{Limits: []rg.Limit{
			{Resource: "units", Period: "month", Class: "billing", Limit: 100},
			{Resource: "attempts", Period: "day", Class: "application", Limit: 100},
		}}}
	f.restart()
	return f
}

func (f *fixture) ctx() context.Context {
	return f.Context()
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
	r, err := f.Reserve(f.ctx(), id, units(n))
	check(f.T, err, nil)
	return r
}

func (f *fixture) usage() rg.UsageReport {
	f.Helper()
	u, err := f.GetUsage(f.ctx())
	check(f.T, err, nil)
	return u
}

func (f *fixture) mode(want rg.OperatingMode) {
	f.Helper()
	m, err := f.GetOperatingMode(f.ctx())
	check(f.T, err, nil)
	if m != want {
		f.Fatalf("got mode %q, want %q", m, want)
	}
}

func (f *fixture) snapshot(age time.Duration, actual, forecast int64) rg.UsageSnapshot {
	return rg.UsageSnapshot{Period: f.now.Format("M#2006-01"), SampledAt: f.now.Add(-age), Actual: units(actual), Forecast: units(forecast), Limits: units(100)}
}

func specLastHeadroom(f *fixture) {
	f.reserve("base", 85)
	_, err := f.Reserve(f.ctx(), "lose", rg.ResourceCost{"units": 6, "attempts": 1})
	check(f.T, err, rg.ErrQuotaExceeded)
	var quota *rg.QuotaError
	if !errors.As(err, &quota) || quota.Resource != "units" {
		f.Fatalf("missing limiting resource: %v", err)
	}
	_, err = f.store.Get(f.ctx(), "lose")
	check(f.T, err, rg.ErrNotFound)
	if u := f.usage(); u.Claimed["attempts"] != 0 || u.Claimed["units"] != 85 {
		f.Fatal(u)
	}
	f.reserve("win", 5)
	_, err = f.Reserve(f.ctx(), "late", units(5))
	check(f.T, err, rg.ErrPaused)
}

func specDuplicateID(f *fixture) {
	r := f.reserve("id", 10)
	f.now = f.now.Add(time.Minute)
	again := f.reserve("id", 10)
	if !r.ValidUntil.Equal(again.ValidUntil) || f.usage().Claimed["units"] != 10 {
		f.Fatal(again)
	}
	_, err := f.Reserve(f.ctx(), "id", units(9))
	check(f.T, err, rg.ErrConflict)
	_, err = f.ReserveEmergency(f.ctx(), "id", units(10))
	check(f.T, err, rg.ErrConflict)
	check(f.T, f.MarkStarted(f.ctx(), "id"), nil)
	check(f.T, f.MarkStarted(f.ctx(), "id"), rg.ErrConflict)
}

func specCommitReplay(f *fixture) {
	f.reserve("id", 10)
	for range 2 {
		check(f.T, f.Commit(f.ctx(), "id", units(6)), nil)
	}
	check(f.T, f.Commit(f.ctx(), "id", units(7)), rg.ErrConflict)
	check(f.T, f.Release(f.ctx(), "id"), rg.ErrConflict)
	if u := f.usage(); u.Claimed["units"] != 6 || u.Used["units"] != 6 {
		f.Fatal(u)
	}
	if r := f.reserve("id", 10); r.Actual["units"] != 6 || r.SettledAt == nil {
		f.Fatal(r)
	}
}

func specUnsafeReleaseAndCrashRecovery(f *fixture) {
	f.now = f.now.Add(12*time.Hour - time.Minute)
	r := f.reserve("id", 10)
	check(f.T, f.MarkStarted(f.ctx(), "id"), nil)
	check(f.T, f.Release(f.ctx(), "id"), rg.ErrConflict)
	f.now = f.now.Add(5 * time.Minute)
	f.restart()
	for range 2 {
		check(f.T, f.SettleExpired(f.ctx(), f.now), nil)
	}
	check(f.T, f.Release(f.ctx(), "id"), rg.ErrConflict)
	check(f.T, f.Commit(f.ctx(), "id", units(1)), rg.ErrConflict)
	f.assertPeriods(r.Periods, 10)
	if u := f.usage(); u.Used["units"] != 0 {
		f.Fatal(u)
	}
}

func specSafeRelease(f *fixture) {
	f.reserve("id", 10)
	for range 2 {
		check(f.T, f.Release(f.ctx(), "id"), nil)
	}
	check(f.T, f.MarkStarted(f.ctx(), "id"), rg.ErrConflict)
	if u := f.usage(); u.Claimed["units"] != 0 || u.Used["units"] != 0 {
		f.Fatal(u)
	}
}

func specUnderestimate(f *fixture) {
	f.reserve("id", 2)
	check(f.T, f.Commit(f.ctx(), "id", units(3)), nil)
	f.restart()
	if u := f.usage(); u.Mode != rg.Paused || u.Reason == "" || u.Used["units"] != 3 || u.Claimed["units"] != 3 {
		f.Fatal(u)
	}
	_, err := f.Reserve(f.ctx(), "more", units(1))
	check(f.T, err, rg.ErrPaused)
}

func specSharedAccount(f *fixture) {
	f.now = f.now.Add(-25 * time.Hour)
	f.reserve("first", 32)
	check(f.T, f.Commit(f.ctx(), "first", units(32)), nil)
	f.now = f.now.Add(25 * time.Hour)
	f.reserve("last", 8)
	check(f.T, f.Commit(f.ctx(), "last", units(8)), nil)
	check(f.T, f.Reconcile(f.ctx(), f.snapshot(0, 55, 55)), nil)
	if u := f.usage(); u.Used["units"] != 40 || u.Effective["units"] != 63 {
		f.Fatal(u)
	}
	_, err := f.Reserve(f.ctx(), "too much", units(28))
	check(f.T, err, rg.ErrQuotaExceeded)
}

func specForecast(f *fixture) {
	check(f.T, f.Reconcile(f.ctx(), f.snapshot(0, 40, 80)), nil)
	f.mode(rg.Critical)
	f.reserve("id", 10)
	if u := f.usage(); u.Mode != rg.Paused || u.Projected["units"] != 80 {
		f.Fatal(u)
	}
}

func specRecovery(f *fixture) {
	f.reserve("first", 80)
	f.mode(rg.Critical)
	check(f.T, f.Release(f.ctx(), "first"), nil)
	f.now = f.now.Add(29 * time.Minute)
	f.mode(rg.Critical)
	f.reserve("breach", 80)
	check(f.T, f.Release(f.ctx(), "breach"), nil)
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
}

func specEmergencyCeiling(f *fixture) {
	f.reserve("ordinary", 90)
	_, err := f.Reserve(f.ctx(), "denied", units(1))
	check(f.T, err, rg.ErrPaused)
	r, err := f.ReserveEmergency(f.ctx(), "control", units(5))
	check(f.T, err, nil)
	if !r.Emergency || f.usage().Claimed["units"] != 95 {
		f.Fatal(r)
	}
	check(f.T, f.MarkStarted(f.ctx(), "control"), nil)
	_, err = f.ReserveEmergency(f.ctx(), "excess", units(1))
	check(f.T, err, rg.ErrQuotaExceeded)
}

func TestSpecification(t *testing.T) {
	for _, tc := range []struct {
		name string
		run  func(*fixture)
	}{
		{"last headroom", specLastHeadroom},
		{"duplicate ID", specDuplicateID},
		{"commit replay", specCommitReplay},
		{"unsafe release and crash recovery", specUnsafeReleaseAndCrashRecovery},
		{"safe release", specSafeRelease},
		{"underestimate", specUnderestimate},
		{"shared account", specSharedAccount},
		{"forecast", specForecast},
		{"recovery", specRecovery},
		{"emergency ceiling", specEmergencyCeiling},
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
			check(t, f.Reconcile(f.ctx(), f.snapshot(tc.age, 0, 0)), nil)
			f.mode(tc.want)
		})
	}
}

type unreadable struct{ rg.Store }

func (s unreadable) LoadCounters(context.Context, []string, time.Time, time.Time) (rg.Ledger, error) {
	return rg.Ledger{}, errors.New("read failure")
}

func TestFailClosed(t *testing.T) {
	f := setup(t)
	f.store = unreadable{f.store}
	f.restart()
	m, err := f.GetOperatingMode(f.ctx())
	if m != rg.Paused {
		t.Fatal(m)
	}
	check(t, err, rg.ErrUnreliable)
	_, err = f.Reserve(f.ctx(), "id", units(1))
	check(t, err, rg.ErrUnreliable)
}

func TestMissingSnapshotPausesWorkAndKeepsControl(t *testing.T) {
	for _, tc := range []struct {
		name   string
		before func(*fixture)
	}{
		{"never sampled", func(*fixture) {}},
		{"sampled in an earlier month", func(f *fixture) {
			check(f.T, f.Reconcile(f.ctx(), f.snapshot(0, 0, 0)), nil)
			f.now = f.now.Add(13 * time.Hour)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t)
			f.policy.RequireSnapshot = true
			f.restart()
			tc.before(f)
			f.mode(rg.Paused)
			_, err := f.Reserve(f.ctx(), "work", units(1))
			check(t, err, rg.ErrPaused)
			_, err = f.ReserveEmergency(f.ctx(), "control", units(1))
			check(t, err, nil)
			check(t, f.Reconcile(f.ctx(), f.snapshot(0, 0, 0)), nil)
			f.mode(rg.Paused)
			f.now = f.now.Add(30 * time.Minute)
			f.mode(rg.Critical)
		})
	}
}

func runConcurrentBatch(t *testing.T, size int64) {
	t.Helper()
	f := setup(t)
	results := make(chan error, 64)
	for i := range cap(results) {
		go func() { _, err := f.Reserve(f.ctx(), fmt.Sprint(i), units(size)); results <- err }()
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
}

func TestConcurrentReservations(t *testing.T) {
	for _, size := range []int64{2, 7, 90} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			runConcurrentBatch(t, size)
		})
	}
}

func (f *fixture) assertPeriods(periods []string, n int64) {
	f.Helper()
	ledger, err := f.store.LoadCounters(f.ctx(), periods, f.now, f.now.Add(-24*time.Hour))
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
				check(t, f.Commit(f.ctx(), "id", units(n)), nil)
			} else {
				f.now = r.ValidUntil
				check(t, f.MarkStarted(f.ctx(), "id"), rg.ErrConflict)
				check(t, f.Release(f.ctx(), "id"), rg.ErrConflict)
				n = 10
			}
			f.assertPeriods(r.Periods, n)
			f.assertPeriods([]string{"M#2026-02", "D#2026-02-01"}, 0)
			check(t, f.Reconcile(f.ctx(), f.snapshot(0, 5, 5)), nil)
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
				check(t, f.Reconcile(f.ctx(), f.snapshot(0, 90, 90)), nil)
			}
			check(t, f.Pause(f.ctx(), "maintenance", "operator"), nil)
			f.now = f.now.Add(time.Hour)
			f.restart()
			p, err := f.PauseState(f.ctx())
			check(t, err, nil)
			if !p.Manual || !p.Paused || p.Actor != "operator" || p.Reason != "maintenance" {
				t.Fatal(p)
			}
			f.mode(rg.Paused)
			_, err = f.Reserve(f.ctx(), "ordinary", units(1))
			check(t, err, rg.ErrPaused)
			_, err = f.ReserveEmergency(f.ctx(), "recovery", units(1))
			check(t, err, nil)
			err = f.Resume(f.ctx(), "operator")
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
			_, err := f.Reserve(f.ctx(), "id", cost)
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
			d, err := f.Evaluate(f.ctx(), units(cutoff+1))
			check(t, err, nil)
			if d.Allowed || d.Reason == "" {
				t.Fatal(d)
			}
			f.reserve("fit", cutoff)
			_, err = f.Reserve(f.ctx(), "excess", units(1))
			check(t, err, rg.ErrQuotaExceeded)
		})
	}
}

func TestInterruptedRecovery(t *testing.T) {
	for _, interruption := range []string{"ledger", "snapshot"} {
		t.Run(interruption, func(t *testing.T) {
			f := setup(t)
			f.reserve("hold", 80)
			check(t, f.Release(f.ctx(), "hold"), nil)
			f.now = f.now.Add(29 * time.Minute)
			original := f.store
			if interruption == "ledger" {
				f.store = unreadable{original}
			} else {
				f.policy.RequireSnapshot = true
			}
			f.restart()
			mode, err := f.GetOperatingMode(f.ctx())
			if interruption == "ledger" {
				check(t, err, rg.ErrUnreliable)
			} else {
				check(t, err, nil)
			}
			if mode != rg.Paused {
				t.Fatal(mode)
			}
			f.store = original
			f.restart()
			if interruption == "snapshot" {
				check(t, f.Reconcile(f.ctx(), f.snapshot(0, 0, 0)), nil)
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
			r, err := f.Reserve(f.ctx(), "hold", cost)
			check(t, err, nil)
			check(t, f.Commit(f.ctx(), r.ID, cost), nil)
			if u := f.usage(); u.Projected[tc.name] != tc.projected || u.Mode != rg.Critical {
				t.Fatal(u)
			}
			f.now = f.now.Add(24 * time.Hour)
			ledger, err := f.store.LoadCounters(f.ctx(), r.Periods, f.now, f.now.Add(-24*time.Hour))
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
			check(t, f.Reconcile(f.ctx(), snapshot), nil)
			snapshot.Actual["units"] = 100
			f.now = f.now.Add(time.Second)
			next := f.snapshot(0, 0, 0)
			tc.mutate(&next)
			check(t, f.Reconcile(f.ctx(), next), rg.ErrInvalid)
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
				go func() { result <- f.MarkStarted(f.ctx(), r.ID) }()
				release := f.Release(f.ctx(), r.ID)
				if start := <-result; start == nil {
					check(t, release, rg.ErrConflict)
				} else {
					check(t, start, rg.ErrConflict)
					check(t, release, nil)
				}
			} else {
				go func() { result <- f.Commit(f.ctx(), r.ID, units(6)) }()
				check(t, f.SettleExpired(f.ctx(), r.ValidUntil), nil)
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
			check(t, f.Commit(f.ctx(), "first", units(amount)), rg.ErrInvalid)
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
					return f.Commit(f.ctx(), "id", units(5))
				}
				return f.Release(f.ctx(), "id")
			}
			check(t, settle(), nil)
			f.now = f.now.Add(7*24*time.Hour - time.Nanosecond)
			check(t, settle(), nil)
			f.now = f.now.Add(time.Nanosecond)
			check(t, settle(), rg.ErrNotFound)
		})
	}
}

func TestReservePrunesExpiredRetention(t *testing.T) {
	f := setup(t)
	f.reserve("old", 10)
	check(t, f.Commit(f.ctx(), "old", units(5)), nil)
	f.now = f.now.Add(10 * 24 * time.Hour)
	f.reserve("next", 1)
	f.reserve("last", 1)
	_, err := f.store.Get(f.ctx(), "old")
	check(t, err, rg.ErrNotFound)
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
			f.store = interruptedCreation{f.store, func() error { return control.Pause(f.ctx(), "maintenance", "operator") }}
			f.restart()
			if emergency {
				_, err := f.ReserveEmergency(f.ctx(), "id", units(5))
				check(t, err, nil)
				if f.usage().Claimed["units"] != 5 {
					t.Fatal("emergency reservation missing")
				}
			} else {
				_, err := f.Reserve(f.ctx(), "id", units(5))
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
			_, err := f.Reserve(f.ctx(), "id", units(1))
			check(t, err, rg.ErrUnreliable)
			_, err = f.store.Get(f.ctx(), "id")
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
			check(t, f.Commit(f.ctx(), r.ID, r.Reserved), nil)
			before, err := f.store.LoadState(f.ctx())
			check(t, err, nil)
			f.now = f.now.Add(2 * time.Minute)
			switch operation {
			case "usage":
				_, err = f.GetUsage(f.ctx())
			case "mode":
				_, err = f.GetOperatingMode(f.ctx())
			case "evaluate":
				_, err = f.Evaluate(f.ctx(), units(1))
			case "pause state":
				_, err = f.PauseState(f.ctx())
			case "sweep":
				err = f.SettleExpired(f.ctx(), f.now)
			case "reserve replay":
				_, err = f.Reserve(f.ctx(), r.ID, r.Reserved)
			case "commit replay":
				err = f.Commit(f.ctx(), r.ID, r.Reserved)
			case "resume":
				err = f.Resume(f.ctx(), "operator")
			}
			check(t, err, nil)
			after, err := f.store.LoadState(f.ctx())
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
	check(t, f.ResetClock(f.ctx(), f.now, "operator", "repair"), rg.ErrConflict)
	state, err := s.LoadState(f.ctx())
	check(t, err, nil)
	if s.writes != 1 || state.Pause.Manual || !state.LastActedAt.Equal(f.now.Add(time.Hour)) {
		t.Fatalf("writes %d, state %+v", s.writes, state)
	}
}
