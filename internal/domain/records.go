package domain

import (
	"errors"
	"strings"
	"time"
)

type SchedulerLease struct {
	Name                   string
	Owner                  *string
	Fence                  int64
	AcquiredAt, ValidUntil time.Time
	Version                int64
}

type SystemState struct {
	Paused, ManualPause bool
	Reason, Actor       *string
	ChangedAt           *time.Time
	Mode                string
	MarginSince         *time.Time
	NoticeVersion       *int64
	EventCount          int64
	HostCooldowns       map[string]time.Time
	Version             int64
}

type Cursor struct {
	Consumer string
	After    *string
	Version  int64
}

type TelegramOffset struct {
	NextUpdateID *int64
	Version      int64
}

type ResourceQuota struct {
	Name, Unit, Period, Class                     string
	Limit, Cutoff, EmergencyCutoff, Claimed, Used int64
	ProviderActual, ProviderForecast              *int64
	SampledAt                                     *time.Time
	Version                                       int64
}

func ResourceUnit(name string) string {
	switch name {
	case "scheduler_invocations":
		return "invocations"
	case "http_requests", "lambda_requests":
		return "requests"
	case "dynamodb_read_units":
		return "read_units"
	case "dynamodb_write_units":
		return "write_units"
	case "lambda_gb_seconds":
		return "gb_seconds"
	default:
		return "units"
	}
}

type Cost map[string]int64
type ResourceReservation struct {
	ReservationID                   string
	PeriodKeys                      []string
	Reserved                        Cost
	Actual                          *Cost
	State                           string
	Emergency                       bool
	CreatedAt, ValidUntil           time.Time
	StartedAt, SettledAt, ExpiresAt *time.Time
	Version                         int64
}

type ResourceUsageLedger struct {
	Month, Day  string
	Totals      Cost
	TimeBuckets map[time.Time]Cost
	ExpiresAt   *time.Time
	Version     int64
}

func blank(s *string) bool { return s != nil && strings.TrimSpace(*s) == "" }

func (l SchedulerLease) Validate() error {
	if blank(&l.Name) || blank(l.Owner) || l.AcquiredAt.IsZero() || l.ValidUntil.Before(l.AcquiredAt) {
		return errors.New("invalid scheduler lease")
	}
	return nil
}

func (s SystemState) Validate() error {
	switch s.Mode {
	case "NORMAL", "OPTIMIZED", "RESTRICTED", "CRITICAL", "PAUSED":
	default:
		return errors.New("invalid mode")
	}
	if blank(s.Actor) || s.EventCount < 0 {
		return errors.New("invalid actor or event count")
	}
	if (s.Paused || s.ManualPause) && (s.Reason == nil || blank(s.Reason) || s.Actor == nil || s.ChangedAt == nil || s.ChangedAt.IsZero()) {
		return errors.New("missing pause details")
	}
	return nil
}

func (c Cursor) Validate() error {
	if blank(&c.Consumer) || blank(c.After) {
		return errors.New("invalid cursor")
	}
	return nil
}

func (q ResourceQuota) Validate() error {
	if blank(&q.Name) || blank(&q.Unit) || q.Period != "month" && q.Period != "day" {
		return errors.New("invalid quota identity or period")
	}
	switch q.Class {
	case "billing_quota", "service_limit", "local_limit", "application_limit", "external_api_limit":
	default:
		return errors.New("invalid quota class")
	}
	if q.Limit <= 0 || q.Cutoff < 0 || q.Cutoff > q.EmergencyCutoff || q.EmergencyCutoff > q.Limit || q.Used < 0 || q.Claimed < q.Used {
		return errors.New("invalid quota counters")
	}
	return nil
}

func (c Cost) Validate() error {
	for name, n := range c {
		if blank(&name) || n < 0 {
			return errors.New("invalid cost")
		}
	}
	return nil
}

func (r ResourceReservation) Validate() error {
	if blank(&r.ReservationID) || r.CreatedAt.IsZero() || r.ValidUntil.Before(r.CreatedAt) {
		return errors.New("invalid reservation identity or time")
	}
	switch r.State {
	case "open":
		if r.ExpiresAt != nil {
			return errors.New("open reservation cannot expire by TTL")
		}
	case "committed", "released":
	default:
		return errors.New("invalid reservation state")
	}
	for _, key := range r.PeriodKeys {
		if blank(&key) {
			return errors.New("empty period key")
		}
	}
	if r.Actual != nil {
		if err := r.Actual.Validate(); err != nil {
			return err
		}
	}
	return r.Reserved.Validate()
}

func (l ResourceUsageLedger) Validate() error {
	if blank(&l.Month) || blank(&l.Day) {
		return errors.New("missing ledger period")
	}
	for _, cost := range l.TimeBuckets {
		if err := cost.Validate(); err != nil {
			return err
		}
	}
	return l.Totals.Validate()
}
