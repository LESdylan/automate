package resourcegovernor

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

const (
	defaultHardAge     = 72 * time.Hour
	defaultProviderLag = 24 * time.Hour
	HourlyRetention    = 2 * (defaultHardAge + defaultProviderLag)
)

type Limit struct {
	Resource, Period, Class                 string
	Limit                                   int64
	CutoffBasisPoints, EmergencyBasisPoints int
}

type Policy struct {
	Limits                                                                      []Limit
	RequireSnapshot                                                             bool
	SnapshotSoftAge, SnapshotHardAge, ProviderLag, RecoveryHold, ReservationTTL time.Duration
	MaxClockAdvance                                                             time.Duration
}

func (p Policy) normalized() Policy {
	p.Limits = slices.Clone(p.Limits)
	for i := range p.Limits {
		l := &p.Limits[i]
		if l.CutoffBasisPoints == 0 {
			l.CutoffBasisPoints = 9000
		}
		if l.EmergencyBasisPoints == 0 {
			l.EmergencyBasisPoints = 9500
		}
	}
	if p.SnapshotSoftAge == 0 {
		p.SnapshotSoftAge = 36 * time.Hour
	}
	if p.SnapshotHardAge == 0 {
		p.SnapshotHardAge = defaultHardAge
	}
	if p.ProviderLag == 0 {
		p.ProviderLag = defaultProviderLag
	}
	if p.RecoveryHold == 0 {
		p.RecoveryHold = 30 * time.Minute
	}
	if p.ReservationTTL == 0 {
		p.ReservationTTL = 5 * time.Minute
	}
	return p
}

func (p Policy) Validate() error {
	p = p.normalized()
	if len(p.Limits) == 0 || p.ProviderLag < 0 || p.SnapshotSoftAge < 0 || p.SnapshotHardAge < p.SnapshotSoftAge || p.RecoveryHold < 0 || p.ReservationTTL < 0 || p.MaxClockAdvance < 0 {
		return fmt.Errorf("%w: limits or durations", ErrInvalid)
	}
	seen := make(map[string]bool)
	for _, l := range p.Limits {
		if strings.TrimSpace(l.Resource) == "" || seen[l.Resource] || l.Limit <= 0 || (l.Period != "day" && l.Period != "month") ||
			l.CutoffBasisPoints < 0 || l.CutoffBasisPoints > 9000 || l.EmergencyBasisPoints < l.CutoffBasisPoints || l.EmergencyBasisPoints > 9500 {
			return fmt.Errorf("%w: limit for %q", ErrInvalid, l.Resource)
		}
		seen[l.Resource] = true
	}
	return nil
}

type Governor struct {
	store  Store
	clock  func() time.Time
	policy Policy
	limits map[string]Limit
}

func New(store Store, clock func() time.Time, policy Policy) (*Governor, error) {
	if store == nil || clock == nil {
		return nil, fmt.Errorf("%w: missing store or clock", ErrInvalid)
	}
	if err := policy.Validate(); err != nil {
		return nil, fmt.Errorf("policy: %w", err)
	}
	policy = policy.normalized()
	g := &Governor{store: store, clock: clock, policy: policy, limits: make(map[string]Limit)}
	for _, l := range policy.Limits {
		g.limits[l.Resource] = l
	}
	return g, nil
}

func (g *Governor) validate(cost ResourceCost) error {
	for name, n := range cost {
		if _, ok := g.limits[name]; !ok || n < 0 {
			return fmt.Errorf("%w: amount for %q", ErrInvalid, name)
		}
	}
	return nil
}

func (s UsageSnapshot) covers(last UsageSnapshot) bool {
	for name := range last.Actual {
		_, actual := s.Actual[name]
		_, forecast := s.Forecast[name]
		_, limit := s.Limits[name]
		_, hadForecast := last.Forecast[name]
		_, hadLimit := last.Limits[name]
		if !actual || hadForecast && !forecast || hadLimit && !limit {
			return false
		}
	}
	return true
}

func (g *Governor) validateSnapshotLimit(l Limit, s UsageSnapshot) error {
	_, actual := s.Actual[l.Resource]
	_, forecast := s.Forecast[l.Resource]
	limit, provided := s.Limits[l.Resource]
	required := g.policy.RequireSnapshot && l.Period == "month" && (l.Class == "" || strings.HasPrefix(strings.ToLower(l.Class), "billing"))
	if required && (!actual || !forecast || !provided) {
		return fmt.Errorf("%w: incomplete snapshot for %q", ErrInvalid, l.Resource)
	}
	if (actual || forecast || provided) && (!actual || l.Period != "month" || provided && limit != l.Limit) {
		return fmt.Errorf("%w: snapshot for %q", ErrInvalid, l.Resource)
	}
	return nil
}

func (g *Governor) validateSnapshot(s UsageSnapshot, now time.Time) error {
	if s.Period != now.Format(monthKeyLayout) || s.SampledAt.IsZero() || s.SampledAt.After(now) || len(s.Actual) == 0 {
		return fmt.Errorf("%w: missing or misdated snapshot", ErrInvalid)
	}
	for _, values := range []ResourceCost{s.Actual, s.Forecast, s.Limits} {
		if err := g.validate(values); err != nil {
			return err
		}
	}
	for _, l := range g.policy.Limits {
		if err := g.validateSnapshotLimit(l, s); err != nil {
			return err
		}
	}
	return nil
}
