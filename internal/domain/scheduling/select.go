package scheduling

import (
	"cmp"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/LESdylan/automate/internal/domain/sources"
)

type Budget struct {
	MaxFetches int
	PerHost    map[string]int
}

func Select(p Policy, all []sources.Source, mode Mode, now time.Time, budget Budget) []sources.Source {
	if budget.MaxFetches <= 0 {
		return nil
	}
	due := dueSources(p, all, mode, now)
	slices.SortFunc(due, func(a, b sources.Source) int {
		if c := cmp.Compare(rank(a.Priority), rank(b.Priority)); c != 0 {
			return c
		}
		if c := cmp.Compare(overdue(b, now), overdue(a, now)); c != 0 {
			return c
		}
		return strings.Compare(a.SourceID, b.SourceID)
	})
	return applyBudget(due, budget)
}

func dueSources(p Policy, all []sources.Source, mode Mode, now time.Time) []sources.Source {
	due := make([]sources.Source, 0, len(all))
	for _, s := range all {
		if !s.Enabled || s.State == sources.Disabled || !allowed(mode, s.Priority) {
			continue
		}
		if s.CooldownUntil != nil && now.Before(*s.CooldownUntil) {
			continue
		}
		if s.State == sources.Open || s.State == sources.HalfOpen {
			if !probeDue(p, s, now) {
				continue
			}
			s.State = sources.HalfOpen
		} else if s.NextScheduledAt != nil && now.Before(*s.NextScheduledAt) {
			continue
		}
		due = append(due, s)
	}
	return due
}

func applyBudget(due []sources.Source, budget Budget) []sources.Source {
	selected := make([]sources.Source, 0, min(len(due), budget.MaxFetches))
	hosts := make(map[string]int)
	for _, s := range due {
		if len(selected) >= budget.MaxFetches {
			break
		}
		if limit, ok := budget.PerHost[s.Host]; ok && hosts[s.Host] >= limit {
			continue
		}
		hosts[s.Host]++
		selected = append(selected, s)
	}
	return selected
}

func rank(t sources.Priority) int {
	switch t {
	case sources.High:
		return 0
	case sources.Medium:
		return 1
	case sources.Normal:
		return 2
	case sources.Low:
		return 3
	default:
		return 4
	}
}

func overdue(s sources.Source, now time.Time) time.Duration {
	if s.NextScheduledAt == nil {
		return time.Duration(math.MaxInt64)
	}
	return now.Sub(*s.NextScheduledAt)
}

func probeDue(p Policy, s sources.Source, now time.Time) bool {
	return s.LastAttemptedAt == nil || !now.Before(s.LastAttemptedAt.Add(p.BreakerCooldown))
}
