package scheduling

import (
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/LESdylan/automate/internal/domain/sources"
)

func dueFixture(now time.Time) []sources.Source {
	return []sources.Source{
		board("ashby:a", "host-c", sources.High, ptr(now.Add(-time.Minute))),
		board("greenhouse:a", "host-b", sources.High, ptr(now.Add(-2*time.Minute))),
		board("lever:a", "host-a", sources.High, ptr(now.Add(-3*time.Minute))),
		board("lever:b", "host-a", sources.High, ptr(now.Add(-4*time.Minute))),
		board("greenhouse:b", "host-b", sources.Medium, ptr(now.Add(-5*time.Minute))),
	}
}

func TestSpecDueOrder(t *testing.T) {
	now := epoch()
	all := []sources.Source{
		board("lever:high-a", "host-a", sources.High, ptr(now.Add(-10*time.Minute))),
		board("lever:high-b", "host-a", sources.High, ptr(now.Add(-30*time.Minute))),
		board("lever:high-c", "host-a", sources.High, ptr(now.Add(-30*time.Minute))),
		board("lever:medium", "host-a", sources.Medium, ptr(now.Add(-60*time.Minute))),
		board("lever:exact", "host-a", sources.High, ptr(now)),
		board("lever:future", "host-a", sources.High, ptr(now.Add(5*time.Minute))),
		board("lever:next", "host-a", sources.High, ptr(now.Add(time.Nanosecond))),
	}
	got := Select(DefaultPolicy(), all, ModeNormal, now, Budget{MaxFetches: 10})
	want := []string{"lever:high-b", "lever:high-c", "lever:high-a", "lever:exact", "lever:medium"}
	if !slices.Equal(ids(got), want) {
		t.Errorf("order: got %v want %v", ids(got), want)
	}
}

func TestSelectBudgets(t *testing.T) {
	now := epoch()
	for _, c := range []struct {
		name   string
		budget Budget
		want   []string
	}{
		{
			name:   "total cap",
			budget: Budget{MaxFetches: 2},
			want:   []string{"lever:b", "lever:a"},
		},
		{
			name:   "per host cap leaves other hosts their turn",
			budget: Budget{MaxFetches: 3, PerHost: map[string]int{"host-a": 1}},
			want:   []string{"lever:b", "greenhouse:a", "ashby:a"},
		},
		{
			name:   "exhausted host is skipped",
			budget: Budget{MaxFetches: 5, PerHost: map[string]int{"host-a": 0}},
			want:   []string{"greenhouse:a", "ashby:a", "greenhouse:b"},
		},
		{
			name:   "hosts without a limit are unconstrained",
			budget: Budget{MaxFetches: 5},
			want:   []string{"lever:b", "lever:a", "greenhouse:a", "ashby:a", "greenhouse:b"},
		},
		{
			name:   "no fetch budget",
			budget: Budget{MaxFetches: 0},
			want:   nil,
		},
		{
			name:   "negative fetch budget",
			budget: Budget{MaxFetches: -2},
			want:   nil,
		},
		{
			name:   "negative host limit",
			budget: Budget{MaxFetches: 5, PerHost: map[string]int{"host-a": -1}},
			want:   []string{"greenhouse:a", "ashby:a", "greenhouse:b"},
		},
	} {
		all := dueFixture(now)
		got := Select(DefaultPolicy(), all, ModeNormal, now, c.budget)
		if !slices.Equal(ids(got), c.want) {
			t.Errorf("%s: got %v want %v", c.name, ids(got), c.want)
		}
		for _, s := range all {
			if s.NextScheduledAt == nil || !s.NextScheduledAt.Before(now) {
				t.Errorf("%s: deferred source %s is no longer due", c.name, s.SourceID)
			}
		}
	}
}

func TestSelectOrderingTies(t *testing.T) {
	now := epoch()
	all := []sources.Source{
		board("lever:c", "host-a", sources.High, ptr(now.Add(-time.Minute))),
		board("lever:a", "host-a", sources.High, ptr(now.Add(-time.Minute))),
		board("lever:b", "host-a", sources.High, ptr(now.Add(-time.Minute))),
	}
	got := Select(DefaultPolicy(), all, ModeNormal, now, Budget{MaxFetches: 3})
	if want := []string{"lever:a", "lever:b", "lever:c"}; !slices.Equal(ids(got), want) {
		t.Errorf("tie order: got %v want %v", ids(got), want)
	}
	fresh := board("lever:new", "host-a", sources.High, nil)
	got = Select(DefaultPolicy(), append(slices.Clone(all), fresh), ModeNormal, now, Budget{MaxFetches: 4})
	if want := []string{"lever:new", "lever:a", "lever:b", "lever:c"}; !slices.Equal(ids(got), want) {
		t.Errorf("unscheduled source order: got %v want %v", ids(got), want)
	}
	mixed := []sources.Source{
		board("lever:low", "host-a", sources.Low, ptr(now.Add(-24*time.Hour))),
		board("lever:high", "host-a", sources.High, ptr(now.Add(-time.Second))),
	}
	got = Select(DefaultPolicy(), mixed, ModeNormal, now, Budget{MaxFetches: 2})
	if want := []string{"lever:high", "lever:low"}; !slices.Equal(ids(got), want) {
		t.Errorf("tier precedence: got %v want %v", ids(got), want)
	}
}

func TestSpecModeGates(t *testing.T) {
	now := epoch()
	all := []sources.Source{
		board("lever:l", "host-a", sources.Low, ptr(now.Add(-time.Minute))),
		board("lever:n", "host-a", sources.Normal, ptr(now.Add(-time.Minute))),
		board("lever:m", "host-a", sources.Medium, ptr(now.Add(-time.Minute))),
		board("lever:h", "host-a", sources.High, ptr(now.Add(-time.Minute))),
	}
	for _, c := range []struct {
		mode Mode
		want []string
	}{
		{ModeNormal, []string{"lever:h", "lever:m", "lever:n", "lever:l"}},
		{ModeOptimized, []string{"lever:h", "lever:m", "lever:n", "lever:l"}},
		{ModeRestricted, []string{"lever:h", "lever:m", "lever:n"}},
		{ModeCritical, []string{"lever:h"}},
		{ModePaused, nil},
		{Mode("UNKNOWN"), nil},
	} {
		got := Select(DefaultPolicy(), all, c.mode, now, Budget{MaxFetches: 10})
		if !slices.Equal(ids(got), c.want) {
			t.Errorf("%s: got %v want %v", c.mode, ids(got), c.want)
		}
	}
}

func TestSpecSharedHost(t *testing.T) {
	p := DefaultPolicy()
	now := epoch()
	first := board("lever:a", "host-a", sources.High, ptr(now.Add(-time.Minute)))
	second := board("lever:b", "host-a", sources.High, ptr(now.Add(-time.Minute)))
	other := board("ashby:a", "host-c", sources.High, ptr(now.Add(-time.Minute)))
	failed := OnFailure(p, first, now, 5*time.Minute)
	if failed.CooldownUntil == nil {
		t.Fatal("retry after did not set a cooldown")
	}
	second.CooldownUntil = failed.CooldownUntil
	all := []sources.Source{failed, second, other}
	got := Select(p, all, ModeNormal, now, Budget{MaxFetches: 5})
	if want := []string{"ashby:a"}; !slices.Equal(ids(got), want) {
		t.Errorf("during cooldown: got %v want %v", ids(got), want)
	}
	got = Select(p, all, ModeNormal, now.Add(5*time.Minute), Budget{MaxFetches: 5})
	if want := []string{"ashby:a", "lever:a", "lever:b"}; !slices.Equal(ids(got), want) {
		t.Errorf("after cooldown: got %v want %v", ids(got), want)
	}
}

func TestSelectSkipsDisabled(t *testing.T) {
	now := epoch()
	disabled := board("lever:off", "host-a", sources.High, ptr(now.Add(-time.Minute)))
	disabled.Enabled = false
	unreviewed := board("lever:state", "host-a", sources.High, ptr(now.Add(-time.Minute)))
	unreviewed.State = sources.Disabled
	enabled := board("lever:on", "host-a", sources.High, ptr(now.Add(-time.Minute)))
	got := Select(DefaultPolicy(), []sources.Source{disabled, unreviewed, enabled}, ModeNormal, now, Budget{MaxFetches: 5})
	if want := []string{"lever:on"}; !slices.Equal(ids(got), want) {
		t.Errorf("got %v want %v", ids(got), want)
	}
}

func TestSpecCompetingTriggers(t *testing.T) {
	p := DefaultPolicy()
	now := epoch()
	all := dueFixture(now)
	budget := Budget{MaxFetches: 3, PerHost: map[string]int{"host-a": 1}}
	want := []string{"lever:b", "greenhouse:a", "ashby:a"}
	if got := ids(Select(p, all, ModeNormal, now, budget)); !slices.Equal(got, want) {
		t.Fatalf("selection: got %v want %v", got, want)
	}
	results := make([][]string, 8)
	var wg sync.WaitGroup
	for i := range results {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 20 {
				got := Select(p, all, ModeNormal, now, budget)
				if !slices.Equal(ids(got), want) {
					t.Errorf("concurrent selection: got %v want %v", ids(got), want)
					return
				}
			}
			results[i] = ids(Select(p, all, ModeNormal, now, budget))
		}()
	}
	wg.Wait()
	for i, got := range results {
		if !slices.Equal(got, want) {
			t.Errorf("run %d: got %v want %v", i, got, want)
		}
	}
	seen := map[string]bool{}
	for _, id := range want {
		if seen[id] {
			t.Errorf("source selected twice: %s", id)
		}
		seen[id] = true
	}
}

func TestSelectLeavesInputUntouched(t *testing.T) {
	p := DefaultPolicy()
	now := epoch()
	all := dueFixture(now)
	open := board("lever:broken", "host-a", sources.High, ptr(now.Add(-time.Hour)))
	open.State = sources.Open
	open.FailureCount = 5
	open.LastAttemptedAt = ptr(now.Add(-p.BreakerCooldown))
	all = append(all, open)
	before := make([]string, len(all))
	for i, s := range all {
		before[i] = fmt.Sprintf("%+v", s)
	}
	got := Select(p, all, ModeNormal, now, Budget{MaxFetches: 2, PerHost: map[string]int{"host-a": 1}})
	for i, s := range all {
		if fmt.Sprintf("%+v", s) != before[i] {
			t.Errorf("input %d changed: %s", i, s.SourceID)
		}
	}
	if len(got) != 2 {
		t.Fatalf("selection: %v", ids(got))
	}
	checkProbeState(t, got, "lever:broken")
	probes := Select(p, all, ModeNormal, now, Budget{MaxFetches: 10})
	count := checkProbeState(t, probes, "lever:broken")
	if count != 1 {
		t.Errorf("half open probes: got %d want 1", count)
	}
	if all[len(all)-1].State != sources.Open {
		t.Errorf("input breaker state changed: %s", all[len(all)-1].State)
	}
}

func checkProbeState(t *testing.T, selected []sources.Source, id string) int {
	t.Helper()
	count := 0
	for _, s := range selected {
		if s.SourceID == id {
			count++
			if s.State != sources.HalfOpen {
				t.Errorf("probe state: %s", s.State)
			}
		}
	}
	return count
}
