package application

import (
	"context"
	"time"

	"github.com/LESdylan/automate/internal/domain"
	"github.com/LESdylan/automate/internal/domain/applications"
	"github.com/LESdylan/automate/internal/domain/candidates"
	"github.com/LESdylan/automate/internal/domain/events"
	"github.com/LESdylan/automate/internal/domain/jobs"
	"github.com/LESdylan/automate/internal/domain/sources"
	"github.com/LESdylan/automate/internal/domain/tasks"
	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
)

type failure string

func (e failure) Error() string { return string(e) }

const (
	ErrConflict      failure = "conditional write conflict"
	ErrNotFound      failure = "item not found"
	ErrInvalidCursor failure = "invalid page limit or cursor"
	ErrCursorGap     failure = "event history lost"
	ErrThrottled     failure = "storage capacity exceeded"
)

type Page[T any] struct {
	Items  []T
	Cursor string
}

type SourceStore interface {
	GetSource(ctx context.Context, id string) (sources.Source, error)
	PutSource(ctx context.Context, source sources.Source, expected int64) error
	ListSources(ctx context.Context, limit int, cursor string) (Page[sources.Source], error)
	GetCompany(ctx context.Context, id string) (sources.Company, error)
	PutCompany(ctx context.Context, company sources.Company, expected int64) error
}

type JobDelta struct {
	Member      sources.Membership
	Job         jobs.Job
	Add, Remove []jobs.DedupKey
}

type JobStore interface {
	ListMemberships(ctx context.Context, sourceID string, limit int, cursor string) (Page[sources.Membership], error)
	ListJobMemberships(ctx context.Context, jobID string, limit int, cursor string) (Page[sources.Membership], error)
	PutMembership(ctx context.Context, member sources.Membership, expected int64) error
	GetJob(ctx context.Context, id string) (jobs.Job, error)
	PutJob(ctx context.Context, job jobs.Job, expected int64) error
	ListDedup(ctx context.Context, kind, hash string, limit int, cursor string) (Page[jobs.DedupKey], error)
	PutDedup(ctx context.Context, key jobs.DedupKey, expected int64) error
	DeleteDedup(ctx context.Context, key jobs.DedupKey, expected int64) error
	ApplyDelta(ctx context.Context, delta JobDelta) error
}

func MatchKey(m candidates.JobMatch) string {
	stamp := []byte(m.MatchedAt.UTC().Format("20060102150405.000000000"))
	for i, d := range stamp {
		if d >= '0' && d <= '9' {
			stamp[i] = '9' - (d - '0')
		}
	}
	return "MATCH#" + string(stamp) + "#" + m.JobID
}

type MatchRecords interface {
	GetMatch(ctx context.Context, userID, key string) (candidates.JobMatch, error)
	GetMatchByJob(ctx context.Context, userID, jobID string) (candidates.JobMatch, error)
	PutMatch(ctx context.Context, match candidates.JobMatch, expected int64) error
}

type MatchStore interface {
	MatchRecords
	ListMatches(ctx context.Context, userID string, limit int, cursor string) (Page[candidates.JobMatch], error)
	GetUser(ctx context.Context, id string) (candidates.User, error)
	PutUser(ctx context.Context, user candidates.User, expected int64) error
	GetProfile(ctx context.Context, id string) (candidates.CandidateProfile, error)
	PutProfile(ctx context.Context, profile candidates.CandidateProfile, expected int64) error
	GetPreferences(ctx context.Context, id string) (candidates.UserPreferences, error)
	PutPreferences(ctx context.Context, prefs candidates.UserPreferences, expected int64) error
}

type ApplicationStore interface {
	GetApplication(ctx context.Context, userID, jobID string) (applications.Application, error)
	PutApplication(ctx context.Context, a applications.Application, expected int64) error
	ListApplications(ctx context.Context, userID string, limit int, cursor string) (Page[applications.Application], error)
	GetFeedback(ctx context.Context, userID, jobID string) (candidates.UserFeedback, error)
	PutFeedback(ctx context.Context, feedback candidates.UserFeedback, expected int64) error
	ListFeedback(ctx context.Context, userID string, limit int, cursor string) (Page[candidates.UserFeedback], error)
}

type OutboxStore interface {
	MatchRecords
	Enqueue(ctx context.Context, item candidates.NotificationOutbox, notice candidates.Notification, expectedMatch int64) error
	ListDue(ctx context.Context, through time.Time, limit int, cursor string) (Page[candidates.NotificationOutbox], error)
	Claim(ctx context.Context, due time.Time, id string, expected int64) (candidates.NotificationOutbox, error)
	Deliver(ctx context.Context, due time.Time, id string, expected int64, at time.Time) error
	Retry(ctx context.Context, due time.Time, id string, expected int64, next time.Time) error
	MarkUncertain(ctx context.Context, due time.Time, id string, expected int64) error
	Fail(ctx context.Context, due time.Time, id string, expected int64, at time.Time) error
}

type EventStore interface {
	AppendEvent(ctx context.Context, event events.Envelope) error
	ListEvents(ctx context.Context, after string, limit int, cursor string) (Page[events.Envelope], error)
}

type StateStore interface {
	GetState(ctx context.Context) (domain.SystemState, error)
	PutState(ctx context.Context, state domain.SystemState, expected int64) error
	AppendTransition(ctx context.Context, state domain.SystemState, expected int64, event events.Envelope) error
	GetLease(ctx context.Context, name string) (domain.SchedulerLease, error)
	AcquireLease(ctx context.Context, name, owner string, ttl time.Duration, now time.Time) (domain.SchedulerLease, error)
	RenewLease(ctx context.Context, lease domain.SchedulerLease, ttl time.Duration, now time.Time) (domain.SchedulerLease, error)
	ReleaseLease(ctx context.Context, lease domain.SchedulerLease) error
	GetCursor(ctx context.Context, consumer string) (domain.Cursor, error)
	AdvanceCursor(ctx context.Context, consumer, after string, expected int64) error
	GetTelegramOffset(ctx context.Context) (domain.TelegramOffset, error)
	AdvanceTelegramOffset(ctx context.Context, next int64, expected *int64) error
}

type TaskStore interface {
	AddTask(ctx context.Context, task tasks.Task) error
	ListTasks(ctx context.Context, state tasks.State, limit int) ([]tasks.Task, error)
	SaveTask(ctx context.Context, task tasks.Task, expected int64) error
	FinishTask(ctx context.Context, task tasks.Task, expected int64) error
	DeleteTask(ctx context.Context, task tasks.Task, expected int64) error
}

type leaseKey struct{}

func WithLease(ctx context.Context, l domain.SchedulerLease) context.Context {
	if l.Owner != nil {
		l.Owner = new(*l.Owner)
	}
	return context.WithValue(ctx, leaseKey{}, l)
}
func LeaseFromContext(ctx context.Context) (domain.SchedulerLease, bool) {
	l, ok := ctx.Value(leaseKey{}).(domain.SchedulerLease)
	if l.Owner != nil {
		l.Owner = new(*l.Owner)
	}
	return l, ok
}

type FetchStats struct{ Requests, BytesIn, BytesOut int64 }
type Provider interface {
	Fetch(ctx context.Context, source sources.Source, cache sources.CacheState) (postings []jobs.Posting, next sources.CacheState, notModified bool, stats FetchStats, err error)
}
type PlacePhoto struct {
	URL     string
	PageURL string
	Credit  string
}
type PlacePhotos interface {
	Photo(ctx context.Context, place string) (PlacePhoto, bool)
}
type Button struct{ Text, URL, Data string }
type Message struct {
	ChatID     int64
	Text       string
	PreviewURL string
	Buttons    [][]Button
}
type Notifier interface {
	Send(ctx context.Context, m Message) error
}
type Update struct {
	ID         int64
	UserID     int64
	ChatID     int64
	Text       string
	Callback   string
	CallbackID string
	MessageID  int64
}
type Messenger interface {
	Notifier
	Poll(ctx context.Context, offset int64, limit int) ([]Update, error)
	Acknowledge(ctx context.Context, callbackID, text string) error
}
type Clock interface{ Now() time.Time }
type UsageProvider interface {
	Usage(ctx context.Context) (rg.UsageSnapshot, error)
}
type Governor interface {
	PauseState(ctx context.Context) (rg.PauseState, error)
	GetOperatingMode(ctx context.Context) (rg.OperatingMode, error)
	Pause(ctx context.Context, reason, actor string) error
	Resume(ctx context.Context, actor string) error
	SettleExpired(ctx context.Context, now time.Time) error
	ReserveEmergency(ctx context.Context, id string, cost rg.ResourceCost) (rg.Reservation, error)
	Reserve(ctx context.Context, id string, cost rg.ResourceCost) (rg.Reservation, error)
	MarkStarted(ctx context.Context, id string) error
	Commit(ctx context.Context, id string, actual rg.ResourceCost) error
}
