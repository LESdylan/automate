package scheduling

import (
	"math"
	"time"

	"github.com/LESdylan/automate/internal/domain/sources"
)

type Mode string

const (
	ModeNormal     Mode = "NORMAL"
	ModeOptimized  Mode = "OPTIMIZED"
	ModeRestricted Mode = "RESTRICTED"
	ModeCritical   Mode = "CRITICAL"
	ModePaused     Mode = "PAUSED"
)

type Policy struct {
	Base             map[sources.Priority]time.Duration
	MaxBackoff       time.Duration
	JitterFraction   float64
	BreakerThreshold int
	BreakerCooldown  time.Duration
}

func DefaultPolicy() Policy {
	return Policy{
		Base: map[sources.Priority]time.Duration{
			sources.High:   5 * time.Minute,
			sources.Medium: 20 * time.Minute,
			sources.Normal: 60 * time.Minute,
			sources.Low:    4 * time.Hour,
		},
		MaxBackoff:       24 * time.Hour,
		JitterFraction:   0.10,
		BreakerThreshold: 5,
		BreakerCooldown:  30 * time.Minute,
	}
}

func Interval(p Policy, s sources.Source, mode Mode) (time.Duration, bool) {
	base, ok := p.Base[s.Priority]
	if !ok || base <= 0 || !allowed(mode, s.Priority) {
		return 0, false
	}
	d := scale(backoff(base, s.FailureCount, p.MaxBackoff), modeFactor(mode, s.Priority))
	return max(d, sources.MinInterval(s.Provider)), true
}

func Next(p Policy, s sources.Source, mode Mode, now time.Time, jitter func() float64) time.Time {
	interval, ok := Interval(p, s, mode)
	if !ok {
		return time.Time{}
	}
	return now.Add(jittered(interval, p.JitterFraction, jitter))
}

func allowed(mode Mode, tier sources.Priority) bool {
	switch mode {
	case ModeNormal, ModeOptimized:
		return true
	case ModeRestricted:
		return tier != sources.Low
	case ModeCritical:
		return tier == sources.High
	default:
		return false
	}
}

func modeFactor(mode Mode, tier sources.Priority) int64 {
	if mode == ModeOptimized && (tier == sources.Normal || tier == sources.Low) {
		return 2
	}
	return 1
}

func backoff(base time.Duration, failures int64, limit time.Duration) time.Duration {
	d := base
	if failures > 0 {
		d = time.Duration(math.MaxInt64)
		if failures < 63 && int64(base) <= math.MaxInt64>>failures {
			d = base << failures
		}
	}
	if limit > 0 && d > limit {
		d = limit
	}
	return d
}

func scale(d time.Duration, factor int64) time.Duration {
	if factor <= 1 {
		return d
	}
	if int64(d) > math.MaxInt64/factor {
		return time.Duration(math.MaxInt64)
	}
	return d * time.Duration(factor)
}

func jittered(d time.Duration, fraction float64, jitter func() float64) time.Duration {
	if jitter == nil || fraction <= 0 {
		return d
	}
	u := jitter()
	if math.IsNaN(u) || u < 0 {
		u = 0
	}
	if u > 1 {
		u = 1
	}
	return time.Duration(math.Round(float64(d) * (1 + fraction*(2*u-1))))
}
