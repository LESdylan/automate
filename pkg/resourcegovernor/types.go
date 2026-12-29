package resourcegovernor

import (
	"context"
	"fmt"
	"time"
)

type ResourceCost map[string]int64
type OperatingMode string

const (
	Normal     OperatingMode = "NORMAL"
	Optimized  OperatingMode = "OPTIMIZED"
	Restricted OperatingMode = "RESTRICTED"
	Critical   OperatingMode = "CRITICAL"
	Paused     OperatingMode = "PAUSED"
)

const (
	Open      = "OPEN"
	Committed = "COMMITTED"
	Released  = "RELEASED"
	Settled   = "SETTLED"
)

type Decision struct {
	Allowed bool
	Mode    OperatingMode
	Reason  string
}

type Reservation struct {
	ID           string
	Periods      []string
	Reserved     ResourceCost
	Actual       ResourceCost
	State        string
	ValidUntil   time.Time
	StartedAt    *time.Time
	SettledAt    *time.Time
	Emergency    bool
	StartBlocked bool
}

func (r Reservation) RetentionExpired(now time.Time) bool {
	return r.SettledAt != nil && !now.Before(r.SettledAt.Add(7*24*time.Hour))
}

type UsageSnapshot struct {
	Period                   string
	SampledAt                time.Time
	Actual, Forecast, Limits ResourceCost
}

type UsageReport struct {
	Used, Claimed, Effective, Projected, Limits ResourceCost
	Mode                                        OperatingMode
	Reason                                      string
}

type ResourceGovernor interface {
	Evaluate(ctx context.Context, cost ResourceCost) (Decision, error)
	Reserve(ctx context.Context, id string, cost ResourceCost) (Reservation, error)
	MarkStarted(ctx context.Context, id string) error
	Commit(ctx context.Context, id string, actual ResourceCost) error
	Release(ctx context.Context, id string) error
	SettleExpired(ctx context.Context, now time.Time) error
	Reconcile(ctx context.Context, snapshot UsageSnapshot) error
	ResetClock(ctx context.Context, now time.Time, actor, reason string) error
	GetUsage(ctx context.Context) (UsageReport, error)
	GetOperatingMode(ctx context.Context) (OperatingMode, error)
}

type PauseState struct {
	Paused, Manual bool
	Reason, Actor  string
	ChangedAt      time.Time
}

type Recovery struct {
	At   time.Time
	From OperatingMode
}

type State struct {
	resetClock      bool
	skipMaintenance bool
	LastRecovery    Recovery
	LatestLedgerDay time.Time
	OpenedPeriods   map[string]bool
	LastActedAt     time.Time
	Version         int64
	Mode            OperatingMode
	Reason          string
	MarginSince     time.Time
	Pause           PauseState
	Snapshot        UsageSnapshot
}

type Counters struct {
	Version       int64
	Claimed, Used ResourceCost
}

type Ledger struct {
	start, now time.Time
	Overlap    ResourceCost
	Periods    map[string]Counters
	Recent     ResourceCost
	Observed   time.Duration
}

type Claim struct {
	Period     string
	Version    int64
	MaxClaimed ResourceCost
}

type Store interface {
	LoadState(ctx context.Context) (State, error)
	SaveState(ctx context.Context, state State) error
	LoadCounters(ctx context.Context, periods []string, now, start time.Time) (Ledger, error)
	Create(ctx context.Context, r Reservation, claims []Claim, state State) (Reservation, error)
	Transition(ctx context.Context, before, after Reservation, state State) error
	Get(ctx context.Context, id string) (Reservation, error)
	ListExpired(ctx context.Context, now time.Time) ([]Reservation, error)
}

type failure string

func (e failure) Error() string { return string(e) }

const (
	ErrQuotaExceeded failure = "quota exceeded"
	ErrPaused        failure = "paused"
	ErrConflict      failure = "conflict"
	ErrNotFound      failure = "not found"
	ErrUnreliable    failure = "unreliable accounting"
	ErrClock         failure = "clock reading refused"
	ErrInvalid       failure = "invalid input"
)

type QuotaError struct{ Resource string }

func (e *QuotaError) Error() string { return fmt.Sprintf("%s: %s", ErrQuotaExceeded, e.Resource) }
func (e *QuotaError) Unwrap() error { return ErrQuotaExceeded }
