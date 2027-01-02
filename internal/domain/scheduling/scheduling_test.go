package scheduling

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/LESdylan/automate/internal/domain/sources"
)

func epoch() time.Time { return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC) }

func ptr[T any](v T) *T { return &v }

func board(id, host string, tier sources.Priority, next *time.Time) sources.Source {
	provider, token, _ := strings.Cut(id, ":")
	return sources.Source{
		SourceID:        id,
		CompanyID:       "co-" + token,
		Provider:        sources.Provider(provider),
		Token:           token,
		Host:            host,
		Enabled:         true,
		Priority:        tier,
		State:           sources.Active,
		NextScheduledAt: next,
	}
}

func ids(list []sources.Source) []string {
	out := make([]string, 0, len(list))
	for _, s := range list {
		out = append(out, s.SourceID)
	}
	return out
}

func near(got *float64, want float64) bool {
	return got != nil && math.Abs(*got-want) < 1e-9
}

func TestDefaultPolicy(t *testing.T) {
	p := DefaultPolicy()
	for _, c := range []struct {
		tier sources.Priority
		want time.Duration
	}{
		{sources.High, 5 * time.Minute},
		{sources.Medium, 20 * time.Minute},
		{sources.Normal, 60 * time.Minute},
		{sources.Low, 4 * time.Hour},
	} {
		if got := p.Base[c.tier]; got != c.want {
			t.Errorf("%s base: got %v want %v", c.tier, got, c.want)
		}
	}
	if p.MaxBackoff != 24*time.Hour || p.JitterFraction != 0.10 || p.BreakerThreshold != 5 || p.BreakerCooldown != 30*time.Minute {
		t.Errorf("defaults: %+v", p)
	}
	p.Base[sources.High] = time.Second
	if DefaultPolicy().Base[sources.High] != 5*time.Minute {
		t.Error("DefaultPolicy shares state between calls")
	}
}

func TestIntervalByTierAndMode(t *testing.T) {
	p := DefaultPolicy()
	for _, c := range []struct {
		mode Mode
		tier sources.Priority
		want time.Duration
		ok   bool
	}{
		{ModeNormal, sources.High, 5 * time.Minute, true},
		{ModeNormal, sources.Medium, 20 * time.Minute, true},
		{ModeNormal, sources.Normal, 60 * time.Minute, true},
		{ModeNormal, sources.Low, 4 * time.Hour, true},
		{ModeOptimized, sources.High, 5 * time.Minute, true},
		{ModeOptimized, sources.Medium, 20 * time.Minute, true},
		{ModeOptimized, sources.Normal, 120 * time.Minute, true},
		{ModeOptimized, sources.Low, 8 * time.Hour, true},
		{ModeRestricted, sources.High, 5 * time.Minute, true},
		{ModeRestricted, sources.Medium, 20 * time.Minute, true},
		{ModeRestricted, sources.Normal, 60 * time.Minute, true},
		{ModeRestricted, sources.Low, 0, false},
		{ModeCritical, sources.High, 5 * time.Minute, true},
		{ModeCritical, sources.Medium, 0, false},
		{ModeCritical, sources.Normal, 0, false},
		{ModeCritical, sources.Low, 0, false},
		{ModePaused, sources.High, 0, false},
		{ModePaused, sources.Medium, 0, false},
		{ModePaused, sources.Normal, 0, false},
		{ModePaused, sources.Low, 0, false},
		{Mode("UNKNOWN"), sources.High, 0, false},
		{Mode(""), sources.High, 0, false},
	} {
		s := board("lever:a", "host-a", c.tier, nil)
		got, ok := Interval(p, s, c.mode)
		if got != c.want || ok != c.ok {
			t.Errorf("%s/%s: got (%v, %v) want (%v, %v)", c.mode, c.tier, got, ok, c.want, c.ok)
		}
	}
}

func TestIntervalPollingFloor(t *testing.T) {
	p := DefaultPolicy()
	for _, tc := range []struct {
		name     string
		tier     sources.Priority
		failures int64
		provider sources.Provider
		want     time.Duration
	}{
		{name: "a search engine is never polled faster than its cache", tier: sources.High, provider: sources.Himalayas, want: 4 * time.Hour},
		{name: "backoff above the floor is preserved", tier: sources.Normal, failures: 3, provider: sources.Himalayas, want: 8 * time.Hour},
		{name: "a board keeps its tier interval", tier: sources.Normal, provider: sources.Greenhouse, want: time.Hour},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := board("himalayas:search", "himalayas.app", tc.tier, nil)
			s.Provider = tc.provider
			s.FailureCount = tc.failures
			got, ok := Interval(p, s, ModeNormal)
			if !ok || got != tc.want {
				t.Fatalf("Interval = (%v, %v), want (%v, true)", got, ok, tc.want)
			}
		})
	}
}

func TestIntervalBackoffGrowthAndCap(t *testing.T) {
	p := DefaultPolicy()
	for _, c := range []struct {
		tier     sources.Priority
		mode     Mode
		failures int64
		want     time.Duration
	}{
		{sources.High, ModeNormal, 0, 5 * time.Minute},
		{sources.High, ModeNormal, 1, 10 * time.Minute},
		{sources.High, ModeNormal, 2, 20 * time.Minute},
		{sources.High, ModeNormal, 3, 40 * time.Minute},
		{sources.High, ModeNormal, 4, 80 * time.Minute},
		{sources.High, ModeNormal, 5, 160 * time.Minute},
		{sources.High, ModeNormal, 8, 1280 * time.Minute},
		{sources.High, ModeNormal, 9, 24 * time.Hour},
		{sources.High, ModeNormal, 40, 24 * time.Hour},
		{sources.High, ModeNormal, math.MaxInt64, 24 * time.Hour},
		{sources.High, ModeOptimized, 40, 24 * time.Hour},
		{sources.Medium, ModeNormal, 3, 160 * time.Minute},
		{sources.Medium, ModeNormal, 40, 24 * time.Hour},
		{sources.Normal, ModeOptimized, 1, 240 * time.Minute},
		{sources.Normal, ModeOptimized, 40, 48 * time.Hour},
		{sources.Low, ModeNormal, 1, 8 * time.Hour},
		{sources.Low, ModeNormal, 2, 16 * time.Hour},
		{sources.Low, ModeNormal, 3, 24 * time.Hour},
		{sources.Low, ModeOptimized, 40, 48 * time.Hour},
	} {
		s := board("lever:a", "host-a", c.tier, nil)
		s.FailureCount = c.failures
		got, ok := Interval(p, s, c.mode)
		if !ok || got != c.want {
			t.Errorf("%s/%s failures %d: got %v %v want %v", c.tier, c.mode, c.failures, got, ok, c.want)
		}
	}
}

func TestIntervalWithoutBase(t *testing.T) {
	p := DefaultPolicy()
	s := board("lever:a", "host-a", sources.Priority("unknown"), nil)
	if got, ok := Interval(p, s, ModeNormal); ok || got != 0 {
		t.Errorf("unknown tier: got %v %v", got, ok)
	}
	delete(p.Base, sources.High)
	s.Priority = sources.High
	if got, ok := Interval(p, s, ModeNormal); ok || got != 0 {
		t.Errorf("missing base: got %v %v", got, ok)
	}
}

func TestNextJitterBounds(t *testing.T) {
	p := DefaultPolicy()
	now := epoch()
	s := board("lever:a", "host-a", sources.High, nil)
	s.FailureCount = 2
	for _, c := range []struct {
		name   string
		jitter func() float64
		want   time.Duration
	}{
		{"lower bound", func() float64 { return 0 }, 18 * time.Minute},
		{"middle", func() float64 { return 0.5 }, 20 * time.Minute},
		{"upper bound", func() float64 { return 1 }, 22 * time.Minute},
		{"below range clamped", func() float64 { return -3 }, 18 * time.Minute},
		{"above range clamped", func() float64 { return 7 }, 22 * time.Minute},
		{"not a number clamped", func() float64 { return math.NaN() }, 18 * time.Minute},
		{"no jitter source", nil, 20 * time.Minute},
	} {
		got := Next(p, s, ModeNormal, now, c.jitter)
		if want := now.Add(c.want); !got.Equal(want) {
			t.Errorf("%s: got %v want %v", c.name, got, want)
		}
	}
	for _, mode := range []Mode{ModeRestricted, ModeCritical, ModePaused} {
		low := board("lever:l", "host-a", sources.Low, nil)
		if got := Next(p, low, mode, now, nil); !got.IsZero() {
			t.Errorf("%s: forbidden tier scheduled at %v", mode, got)
		}
	}
	if got := Next(p, s, ModePaused, now, nil); !got.IsZero() {
		t.Errorf("paused scheduled at %v", got)
	}
}

func TestSpecJitterAndBackoff(t *testing.T) {
	p := DefaultPolicy()
	now := epoch()
	s := board("lever:a", "host-a", sources.High, nil)
	s.FailureCount = 2
	lower := Next(p, s, ModeNormal, now, func() float64 { return 0 })
	upper := Next(p, s, ModeNormal, now, func() float64 { return 1 })
	if lower.Sub(now) != 18*time.Minute || upper.Sub(now) != 22*time.Minute {
		t.Errorf("jitter bounds: %v %v", lower.Sub(now), upper.Sub(now))
	}
	for _, failures := range []int64{9, 20, 63, 1000, math.MaxInt64} {
		s.FailureCount = failures
		got, ok := Interval(p, s, ModeNormal)
		if !ok || got != 24*time.Hour {
			t.Errorf("failures %d: got %v %v want 24h", failures, got, ok)
		}
		if n := Next(p, s, ModeNormal, now, func() float64 { return 1 }); n.Sub(now) > 24*time.Hour+24*time.Hour/10 {
			t.Errorf("failures %d: jittered interval %v exceeds cap plus jitter", failures, n.Sub(now))
		}
	}
}

type onSuccessCase struct {
	name            string
	source          sources.Source
	jobs            int
	wantState       sources.State
	wantRate        *float64
	wantReliability float64
}

func TestOnSuccess(t *testing.T) {
	p := DefaultPolicy()
	now := epoch()
	for _, c := range []onSuccessCase{
		{
			name:            "initial inventory is not a sample",
			source:          sources.Source{BaselineComplete: false, FailureCount: 2, State: sources.Backoff},
			jobs:            40,
			wantState:       sources.Active,
			wantRate:        nil,
			wantReliability: 1,
		},
		{
			name:            "first sample initializes",
			source:          sources.Source{BaselineComplete: true},
			jobs:            4,
			wantState:       sources.Active,
			wantRate:        ptr(4.0),
			wantReliability: 1,
		},
		{
			name:            "later sample folds into the average",
			source:          sources.Source{BaselineComplete: true, RelevantJobRate: ptr(4.0), Reliability: ptr(1.0)},
			jobs:            0,
			wantState:       sources.Active,
			wantRate:        ptr(2.8),
			wantReliability: 1,
		},
		{
			name:            "measured zero stays known",
			source:          sources.Source{BaselineComplete: true, RelevantJobRate: ptr(0.0)},
			jobs:            0,
			wantState:       sources.Active,
			wantRate:        ptr(0.0),
			wantReliability: 1,
		},
		{
			name:            "half open probe closes the breaker",
			source:          sources.Source{BaselineComplete: true, State: sources.HalfOpen, FailureCount: 5},
			jobs:            2,
			wantState:       sources.Active,
			wantRate:        ptr(2.0),
			wantReliability: 1,
		},
		{
			name:            "disabled source is not reactivated",
			source:          sources.Source{BaselineComplete: true, State: sources.Disabled, Enabled: false},
			jobs:            1,
			wantState:       sources.Disabled,
			wantRate:        ptr(1.0),
			wantReliability: 1,
		},
	} {
		checkOnSuccessCase(t, p, now, c)
	}
}

func checkOnSuccessCase(t *testing.T, p Policy, now time.Time, c onSuccessCase) {
	t.Helper()
	s := c.source
	s.SourceID, s.CompanyID, s.Provider, s.Token = "lever:a", "co-a", sources.Lever, "a"
	s.Priority, s.Host = sources.High, "host-a"
	s.PublicationFrequency = ptr(3.0)
	s.LastSuccessfulAt = ptr(now.Add(-time.Hour))
	got := OnSuccess(p, s, now, c.jobs)
	if got.State != c.wantState || got.FailureCount != 0 {
		t.Errorf("%s: state %s failures %d", c.name, got.State, got.FailureCount)
	}
	if got.LastAttemptedAt == nil || !got.LastAttemptedAt.Equal(now) || got.LastSuccessfulAt == nil || !got.LastSuccessfulAt.Equal(now) {
		t.Errorf("%s: attempt %v success %v", c.name, got.LastAttemptedAt, got.LastSuccessfulAt)
	}
	if c.wantRate == nil {
		if got.RelevantJobRate != nil {
			t.Errorf("%s: rate %v want unknown", c.name, *got.RelevantJobRate)
		}
	} else if !near(got.RelevantJobRate, *c.wantRate) {
		t.Errorf("%s: rate %v want %v", c.name, got.RelevantJobRate, *c.wantRate)
	}
	if !near(got.Reliability, c.wantReliability) {
		t.Errorf("%s: reliability %v want %v", c.name, got.Reliability, c.wantReliability)
	}
	if !near(got.PublicationFrequency, 3.0) {
		t.Errorf("%s: publication frequency changed: %v", c.name, got.PublicationFrequency)
	}
	if s.FailureCount != c.source.FailureCount || s.State != c.source.State || s.RelevantJobRate != c.source.RelevantJobRate {
		t.Errorf("%s: input mutated: %+v", c.name, s)
	}
	if err := got.Validate(); err != nil {
		t.Errorf("%s: invalid source: %v", c.name, err)
	}
}

type onFailureCase struct {
	name            string
	source          sources.Source
	retryAfter      time.Duration
	wantState       sources.State
	wantFailures    int64
	wantReliability float64
	wantCooldown    *time.Time
}

func TestOnFailure(t *testing.T) {
	p := DefaultPolicy()
	now := epoch()
	for _, c := range []onFailureCase{
		{
			name:            "first failure enters backoff",
			source:          sources.Source{State: sources.Active},
			wantState:       sources.Backoff,
			wantFailures:    1,
			wantReliability: 0,
		},
		{
			name:            "fourth failure stays in backoff",
			source:          sources.Source{State: sources.Backoff, FailureCount: 3},
			wantState:       sources.Backoff,
			wantFailures:    4,
			wantReliability: 0,
		},
		{
			name:            "fifth failure opens the breaker",
			source:          sources.Source{State: sources.Backoff, FailureCount: 4},
			wantState:       sources.Open,
			wantFailures:    5,
			wantReliability: 0,
		},
		{
			name:            "failed probe reopens the breaker",
			source:          sources.Source{State: sources.HalfOpen, FailureCount: 5},
			wantState:       sources.Open,
			wantFailures:    6,
			wantReliability: 0,
		},
		{
			name:            "retry after becomes a cooldown",
			source:          sources.Source{State: sources.Active},
			retryAfter:      90 * time.Second,
			wantState:       sources.Backoff,
			wantFailures:    1,
			wantReliability: 0,
			wantCooldown:    ptr(now.Add(90 * time.Second)),
		},
		{
			name:            "reliability folds a failed attempt",
			source:          sources.Source{State: sources.Active, Reliability: ptr(1.0)},
			wantState:       sources.Backoff,
			wantFailures:    1,
			wantReliability: 0.7,
		},
		{
			name:            "disabled source stays disabled",
			source:          sources.Source{State: sources.Disabled, Enabled: false},
			wantState:       sources.Disabled,
			wantFailures:    1,
			wantReliability: 0,
		},
	} {
		checkOnFailureCase(t, p, now, c)
	}
}

func checkOnFailureCase(t *testing.T, p Policy, now time.Time, c onFailureCase) {
	t.Helper()
	s := c.source
	s.SourceID, s.CompanyID, s.Provider, s.Token = "lever:a", "co-a", sources.Lever, "a"
	s.Priority, s.Host = sources.High, "host-a"
	s.LastSuccessfulAt = ptr(now.Add(-time.Hour))
	s.RelevantJobRate = ptr(3.0)
	got := OnFailure(p, s, now, c.retryAfter)
	if got.State != c.wantState || got.FailureCount != c.wantFailures {
		t.Errorf("%s: state %s failures %d", c.name, got.State, got.FailureCount)
	}
	if got.LastAttemptedAt == nil || !got.LastAttemptedAt.Equal(now) {
		t.Errorf("%s: attempt %v", c.name, got.LastAttemptedAt)
	}
	if got.LastSuccessfulAt == nil || !got.LastSuccessfulAt.Equal(now.Add(-time.Hour)) {
		t.Errorf("%s: success advanced to %v", c.name, got.LastSuccessfulAt)
	}
	if !near(got.Reliability, c.wantReliability) {
		t.Errorf("%s: reliability %v want %v", c.name, got.Reliability, c.wantReliability)
	}
	if !near(got.RelevantJobRate, 3.0) {
		t.Errorf("%s: relevant job rate changed: %v", c.name, got.RelevantJobRate)
	}
	checkCooldown(t, c.name, got.CooldownUntil, c.wantCooldown)
	if s.FailureCount != c.source.FailureCount || s.State != c.source.State {
		t.Errorf("%s: input mutated: %+v", c.name, s)
	}
	if err := got.Validate(); err != nil {
		t.Errorf("%s: invalid source: %v", c.name, err)
	}
}

func checkCooldown(t *testing.T, name string, got, want *time.Time) {
	t.Helper()
	switch {
	case want == nil:
		if got != nil {
			t.Errorf("%s: unexpected cooldown %v", name, got)
		}
	case got == nil || !got.Equal(*want):
		t.Errorf("%s: cooldown %v want %v", name, got, *want)
	}
}

func TestSpecBreaker(t *testing.T) {
	p := DefaultPolicy()
	now := epoch()
	s := board("lever:a", "host-a", sources.High, ptr(now))
	for i := range 5 {
		s = OnFailure(p, s, now.Add(time.Duration(i)*time.Minute), 0)
	}
	if s.State != sources.Open || s.FailureCount != 5 {
		t.Fatalf("after five failures: %s %d", s.State, s.FailureCount)
	}
	opened := now.Add(4 * time.Minute)
	budget := Budget{MaxFetches: 4}
	if got := Select(p, []sources.Source{s}, ModeNormal, opened, budget); len(got) != 0 {
		t.Fatalf("open source selected before cooldown: %v", ids(got))
	}
	due := opened.Add(p.BreakerCooldown)
	got := Select(p, []sources.Source{s}, ModeNormal, due, budget)
	if len(got) != 1 || got[0].State != sources.HalfOpen {
		t.Fatalf("probe: %+v", got)
	}
	closed := OnSuccess(p, got[0], due, 0)
	if closed.State != sources.Active || closed.FailureCount != 0 || closed.LastSuccessfulAt == nil || !closed.LastSuccessfulAt.Equal(due) {
		t.Fatalf("closed: %+v", closed)
	}
	reopened := OnFailure(p, got[0], due.Add(time.Minute), 0)
	if reopened.State != sources.Open || reopened.FailureCount != 6 {
		t.Fatalf("reopened: %+v", reopened)
	}
	if list := Select(p, []sources.Source{reopened}, ModeNormal, due.Add(time.Minute), budget); len(list) != 0 {
		t.Fatalf("reopened source selected too early: %v", ids(list))
	}
	list := Select(p, []sources.Source{reopened}, ModeNormal, due.Add(time.Minute+p.BreakerCooldown), budget)
	if len(list) != 1 || list[0].State != sources.HalfOpen {
		t.Fatalf("second probe: %+v", list)
	}
	if s.State != sources.Open {
		t.Fatalf("input source mutated: %s", s.State)
	}
}

func TestSpecNoChange(t *testing.T) {
	p := DefaultPolicy()
	now := epoch()
	s := board("lever:a", "host-a", sources.High, ptr(now))
	s.BaselineComplete = true
	s.RelevantJobRate = ptr(2.0)
	s.Reliability = ptr(1.0)
	first := OnSuccess(p, s, now, 2)
	replay := OnSuccess(p, first, now, 2)
	if !replay.LastSuccessfulAt.Equal(now) || replay.FailureCount != 0 || replay.State != sources.Active {
		t.Errorf("replayed success: %+v", replay)
	}
	if !near(replay.RelevantJobRate, 2.0) || !near(replay.Reliability, 1.0) {
		t.Errorf("replayed rates: %v %v", replay.RelevantJobRate, replay.Reliability)
	}
	unchanged := OnSuccess(p, first, now.Add(time.Minute), 0)
	if !unchanged.LastSuccessfulAt.Equal(now.Add(time.Minute)) || !unchanged.LastAttemptedAt.Equal(now.Add(time.Minute)) {
		t.Errorf("unchanged sync times: %+v", unchanged)
	}
	if !near(unchanged.RelevantJobRate, 1.4) || unchanged.FailureCount != 0 || unchanged.State != sources.Active {
		t.Errorf("unchanged sync: %+v", unchanged)
	}
}

func TestSpecInterruptedSync(t *testing.T) {
	p := DefaultPolicy()
	now := epoch()
	s := board("lever:a", "host-a", sources.High, ptr(now))
	s.BaselineComplete = true
	s.SyncPending = true
	s.RelevantJobRate = ptr(3.0)
	s.LastSuccessfulAt = ptr(now.Add(-time.Hour))
	failed := OnFailure(p, s, now, 0)
	if !failed.LastSuccessfulAt.Equal(now.Add(-time.Hour)) || failed.State != sources.Backoff || failed.FailureCount != 1 {
		t.Errorf("interrupted sync recorded success: %+v", failed)
	}
	if !near(failed.RelevantJobRate, 3.0) || !failed.SyncPending {
		t.Errorf("interrupted sync changed observation state: %+v", failed)
	}
	other := board("lever:b", "host-b", sources.High, ptr(now))
	rest := []sources.Source{failed, other}
	selected := Select(p, rest, ModeNormal, now, Budget{MaxFetches: 1})
	if len(selected) != 1 {
		t.Fatalf("selection: %v", ids(selected))
	}
	untouched := rest[1]
	if untouched.NextScheduledAt == nil || !untouched.NextScheduledAt.Equal(now) || untouched.State != sources.Active {
		t.Errorf("unstarted source changed: %+v", untouched)
	}
	if got := Select(p, []sources.Source{untouched}, ModeNormal, now, Budget{MaxFetches: 1}); len(got) != 1 {
		t.Errorf("unstarted source is no longer due: %v", ids(got))
	}
}

func TestTier(t *testing.T) {
	for _, c := range []struct {
		name        string
		listed      bool
		relevant    *float64
		publication *float64
		reliability *float64
		want        sources.Priority
	}{
		{name: "candidate list wins", listed: true, want: sources.High},
		{name: "candidate list wins over poor reliability", listed: true, reliability: ptr(0.0), want: sources.High},
		{name: "no measurements", want: sources.Low},
		{name: "measured zero", relevant: ptr(0.0), publication: ptr(0.0), want: sources.Low},
		{name: "high relevant rate", relevant: ptr(HighRateThreshold), want: sources.High},
		{name: "medium relevant rate", relevant: ptr(MediumRateThreshold), want: sources.Medium},
		{name: "low relevant rate", relevant: ptr(0.01), want: sources.Normal},
		{name: "publication evidence alone", publication: ptr(3.0), want: sources.High},
		{name: "best known signal wins", relevant: ptr(0.01), publication: ptr(2.0), want: sources.High},
		{name: "unknown rate does not demote a known one", relevant: ptr(2.0), want: sources.High},
		{name: "unreliable source demotes one tier", relevant: ptr(2.0), reliability: ptr(ReliabilityFloor - 0.1), want: sources.Medium},
		{name: "unreliable medium source demotes to normal", relevant: ptr(MediumRateThreshold), reliability: ptr(0.1), want: sources.Normal},
		{name: "reliability floor is inclusive", relevant: ptr(2.0), reliability: ptr(ReliabilityFloor), want: sources.High},
		{name: "unknown reliability is not zero", relevant: ptr(2.0), want: sources.High},
		{name: "unreliable normal source becomes low", relevant: ptr(0.01), reliability: ptr(0.0), want: sources.Low},
		{name: "unreliable low source stays low", relevant: ptr(0.0), reliability: ptr(0.0), want: sources.Low},
	} {
		s := board("lever:a", "host-a", sources.Low, nil)
		s.RelevantJobRate, s.PublicationFrequency, s.Reliability = c.relevant, c.publication, c.reliability
		sig := Signals{}
		if c.listed {
			sig.CompanyIDs = []string{"co-other", s.CompanyID}
		}
		for range 2 {
			if got := Tier(s, sig); got != c.want {
				t.Errorf("%s: got %s want %s", c.name, got, c.want)
			}
		}
	}
}

func TestSpecDailyRanking(t *testing.T) {
	listed := board("lever:a", "host-a", sources.Low, nil)
	other := board("lever:b", "host-b", sources.Low, nil)
	for _, s := range []*sources.Source{&listed, &other} {
		s.RelevantJobRate = ptr(0.5)
		s.PublicationFrequency = ptr(0.5)
		s.Reliability = ptr(0.9)
	}
	sig := Signals{CompanyIDs: []string{listed.CompanyID}}
	for range 3 {
		if got := Tier(listed, sig); got != sources.High {
			t.Fatalf("listed board: %s", got)
		}
		if got := Tier(other, sig); got != sources.Medium {
			t.Fatalf("unlisted board: %s", got)
		}
	}
	if rank(Tier(listed, sig)) >= rank(Tier(other, sig)) {
		t.Error("listed board does not rank first")
	}
}
