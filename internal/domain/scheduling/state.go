package scheduling

import (
	"slices"
	"time"

	"github.com/univers42/jobRadar42/internal/domain/sources"
)

const (
	EWMAAlpha           = 0.3
	HighRateThreshold   = 1.0
	MediumRateThreshold = 0.25
	ReliabilityFloor    = 0.5
)

type Signals struct {
	CompanyIDs []string
}

func Tier(s sources.Source, sig Signals) sources.Priority {
	if slices.Contains(sig.CompanyIDs, s.CompanyID) {
		return sources.High
	}
	best := sources.Low
	for _, rate := range []*float64{s.RelevantJobRate, s.PublicationFrequency} {
		if rate == nil {
			continue
		}
		if t := rateTier(*rate); rank(t) < rank(best) {
			best = t
		}
	}
	if s.Reliability != nil && *s.Reliability < ReliabilityFloor {
		best = demote(best)
	}
	return best
}

func OnSuccess(p Policy, s sources.Source, now time.Time, relevantJobs int) sources.Source {
	attempted, succeeded := now, now
	s.LastAttemptedAt, s.LastSuccessfulAt = &attempted, &succeeded
	s.FailureCount = 0
	if s.State != sources.Disabled {
		s.State = sources.Active
	}
	s.Reliability = ewma(s.Reliability, 1)
	if s.BaselineComplete && relevantJobs >= 0 {
		s.RelevantJobRate = ewma(s.RelevantJobRate, float64(relevantJobs))
	}
	return s
}

func OnFailure(p Policy, s sources.Source, now time.Time, retryAfter time.Duration) sources.Source {
	attempted := now
	s.LastAttemptedAt = &attempted
	s.FailureCount++
	s.Reliability = ewma(s.Reliability, 0)
	if s.State != sources.Disabled {
		if s.FailureCount >= int64(p.BreakerThreshold) {
			s.State = sources.Open
		} else {
			s.State = sources.Backoff
		}
	}
	if retryAfter > 0 {
		until := now.Add(retryAfter)
		s.CooldownUntil = &until
	}
	return s
}

func ewma(previous *float64, sample float64) *float64 {
	value := sample
	if previous != nil {
		value = EWMAAlpha*sample + (1-EWMAAlpha)**previous
	}
	return &value
}

func rateTier(rate float64) sources.Priority {
	switch {
	case rate >= HighRateThreshold:
		return sources.High
	case rate >= MediumRateThreshold:
		return sources.Medium
	case rate > 0:
		return sources.Normal
	default:
		return sources.Low
	}
}

func demote(t sources.Priority) sources.Priority {
	switch t {
	case sources.High:
		return sources.Medium
	case sources.Medium:
		return sources.Normal
	default:
		return sources.Low
	}
}
