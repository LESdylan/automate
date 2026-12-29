package automation

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	app "github.com/univers42/jobRadar42/internal/application"
	"github.com/univers42/jobRadar42/internal/domain/matching"
	"github.com/univers42/jobRadar42/internal/domain/normalize"
	rg "github.com/univers42/jobRadar42/pkg/resourcegovernor"
)

const (
	ResourceRequests = "http_requests"
	ResourceReads    = "dynamodb_read_units"
	ResourceWrites   = "dynamodb_write_units"

	ReadUnitBytes = 4096

	CodeInvalidRequest      = "invalid_request"
	CodeUnauthorized        = "unauthorized"
	CodeForbidden           = "forbidden"
	CodeNotFound            = "not_found"
	CodeSourceNotFound      = "source_not_found"
	CodeCursorGap           = "cursor_gap"
	CodeCursorRegression    = "cursor_regression"
	CodeForbiddenTransition = "forbidden_transition"
	CodeLeaseBusy           = "lease_busy"
	CodeIdempotencyConflict = "idempotency_conflict"
	CodeAlreadyEnriched     = "already_enriched"
	CodePayloadTooLarge     = "payload_too_large"
	CodeQuotaExceeded       = "quota_exceeded"
	CodeRateLimited         = "rate_limited"
	CodePaused              = "paused"
	CodeUnavailable         = "unavailable"
)

type Error struct {
	Code    string
	Message string
	Details map[string]any
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

func invalid(message string) error {
	return &Error{Code: CodeInvalidRequest, Message: message}
}

func invalidFields(fields []FieldError) error {
	errors := make([]map[string]any, 0, len(fields))
	for _, f := range fields {
		errors = append(errors, map[string]any{"path": f.Path, "reason": f.Reason})
	}
	return &Error{Code: CodeInvalidRequest, Message: "the request body or query is invalid", Details: map[string]any{"errors": errors}}
}

type FieldError struct {
	Path   string
	Reason string
}

type Runner interface {
	RequestRun(ctx context.Context, reason string) (string, error)
	WorstCase() rg.ResourceCost
}

type Governor interface {
	app.Governor
	GetUsage(ctx context.Context) (rg.UsageReport, error)
}

type Deps struct {
	State        app.StateStore
	Sources      app.SourceStore
	Jobs         app.JobStore
	Matches      app.MatchStore
	Applications app.ApplicationStore
	Events       app.EventStore
	Governor     Governor
	Clock        app.Clock
	Runner       Runner
}

type Config struct {
	UserID        string
	UserIDs       []string
	Lexicon       normalize.Lexicon
	Matching      matching.Config
	Limits        []rg.Limit
	ReplayWindow  time.Duration
	ReplayCap     int
	FollowUpAfter time.Duration
	MaxPending    int
}

func (c Config) withDefaults() Config {
	if c.ReplayWindow <= 0 {
		c.ReplayWindow = 24 * time.Hour
	}
	if c.ReplayCap <= 0 {
		c.ReplayCap = 1024
	}
	if c.FollowUpAfter <= 0 {
		c.FollowUpAfter = 7 * 24 * time.Hour
	}
	if c.MaxPending <= 0 {
		c.MaxPending = 200
	}
	w := c.Matching.Weights
	if w.Skills+w.Seniority+w.Geography+w.Experience+w.Languages == 0 {
		c.Matching = matching.DefaultConfig()
	}
	return c
}

type replayEntry struct {
	fingerprint string
	value       any
	storedAt    time.Time
}

type Service struct {
	deps     Deps
	cfg      Config
	mu       sync.Mutex
	replay   map[string]replayEntry
	order    []string
	enriched map[string]string
}

func New(deps Deps, cfg Config) (*Service, error) {
	if deps.State == nil || deps.Sources == nil || deps.Jobs == nil || deps.Matches == nil ||
		deps.Applications == nil || deps.Events == nil || deps.Governor == nil || deps.Clock == nil || deps.Runner == nil {
		return nil, errors.New("automation: missing dependency")
	}
	cfg = cfg.withDefaults()
	if err := cfg.Matching.Validate(); err != nil {
		return nil, fmt.Errorf("automation: matching config: %w", err)
	}
	return &Service{deps: deps, cfg: cfg, replay: make(map[string]replayEntry), enriched: make(map[string]string)}, nil
}

func (s *Service) now() time.Time { return s.deps.Clock.Now().UTC() }

func governorError(err error) error {
	switch {
	case errors.Is(err, rg.ErrPaused):
		return &Error{Code: CodePaused, Message: "the system is paused"}
	case errors.Is(err, rg.ErrQuotaExceeded):
		return &Error{Code: CodeQuotaExceeded, Message: "the governor refused the reservation"}
	default:
		return &Error{Code: CodeUnavailable, Message: "accounting is unreliable"}
	}
}

func readUnits(bytes int) int64 {
	if bytes <= 0 {
		return 1
	}
	return int64((bytes + ReadUnitBytes - 1) / ReadUnitBytes)
}

func (s *Service) reserve(ctx context.Context, worst rg.ResourceCost, reads bool) (rg.Reservation, error) {
	id := "api/" + rand.Text()
	reservation, err := s.deps.Governor.Reserve(ctx, id, worst)
	if err != nil && reads && errors.Is(err, rg.ErrPaused) {
		return s.deps.Governor.ReserveEmergency(ctx, id, worst)
	}
	return reservation, err
}

func (s *Service) counted(ctx context.Context, worst rg.ResourceCost, reads bool, fn func(context.Context) (any, rg.ResourceCost, error)) (any, error) {
	if worst == nil {
		worst = rg.ResourceCost{}
	}
	worst[ResourceRequests] = 1
	reservation, err := s.reserve(ctx, worst, reads)
	if err != nil {
		return nil, governorError(err)
	}
	if err := s.deps.Governor.MarkStarted(ctx, reservation.ID); err != nil {
		return nil, governorError(err)
	}
	value, actual, workErr := fn(ctx)
	if actual == nil {
		actual = rg.ResourceCost{}
	}
	actual[ResourceRequests] = 1
	for name, amount := range actual {
		if amount > worst[name] {
			actual[name] = worst[name]
		}
	}
	if err := s.deps.Governor.Commit(ctx, reservation.ID, actual); err != nil && workErr == nil {
		return nil, governorError(err)
	}
	return value, workErr
}

func fingerprint(req any) string {
	raw, err := json.Marshal(req)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func (s *Service) lookupReplay(op, key string) (replayEntry, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.replay[op+"\x00"+key]
	if !ok {
		return replayEntry{}, false
	}
	if s.now().Sub(entry.storedAt) > s.cfg.ReplayWindow {
		delete(s.replay, op+"\x00"+key)
		return replayEntry{}, false
	}
	return entry, true
}

func (s *Service) storeReplay(op, key, fp string, value any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := op + "\x00" + key
	if _, exists := s.replay[id]; !exists {
		s.order = append(s.order, id)
	}
	s.replay[id] = replayEntry{fingerprint: fp, value: value, storedAt: s.now()}
	for len(s.order) > s.cfg.ReplayCap {
		oldest := s.order[0]
		s.order = s.order[1:]
		delete(s.replay, oldest)
	}
}

func idempotent[T any](ctx context.Context, s *Service, op, key string, req any, worst rg.ResourceCost, fn func(context.Context) (T, rg.ResourceCost, error)) (T, error) {
	var zero T
	if key == "" {
		return zero, invalid("the Idempotency-Key header is required")
	}
	fp := fingerprint(req)
	if entry, ok := s.lookupReplay(op, key); ok {
		if entry.fingerprint != fp {
			return zero, &Error{Code: CodeIdempotencyConflict, Message: "the idempotency key was reused with a different payload"}
		}
		value, err := s.counted(ctx, rg.ResourceCost{}, false, func(context.Context) (any, rg.ResourceCost, error) {
			return entry.value, rg.ResourceCost{}, nil
		})
		if err != nil {
			return zero, err
		}
		typed, ok := value.(T)
		if !ok {
			return zero, &Error{Code: CodeUnavailable, Message: "replay type mismatch"}
		}
		return typed, nil
	}
	value, err := s.counted(ctx, worst, false, func(ctx context.Context) (any, rg.ResourceCost, error) {
		result, actual, err := fn(ctx)
		if err != nil {
			return result, actual, err
		}
		s.storeReplay(op, key, fp, result)
		return result, actual, nil
	})
	if err != nil {
		return zero, err
	}
	typed, ok := value.(T)
	if !ok {
		return zero, &Error{Code: CodeUnavailable, Message: "result type mismatch"}
	}
	return typed, nil
}

func (s *Service) scope(userID string) (string, error) {
	if s.cfg.UserID == "" {
		return "", &Error{Code: CodeForbidden, Message: "no candidate is configured for this token"}
	}
	if userID == "" {
		return s.cfg.UserID, nil
	}
	if userID != s.cfg.UserID {
		return "", &Error{Code: CodeForbidden, Message: "the token may not act on another candidate's data"}
	}
	return userID, nil
}

func (s *Service) matchContexts(ctx context.Context) ([]matchContext, error) {
	var out []matchContext
	for _, id := range s.cfg.UserIDs {
		profile, err := s.deps.Matches.GetProfile(ctx, id)
		if err != nil {
			if errors.Is(err, app.ErrNotFound) {
				continue
			}
			return nil, fmt.Errorf("profile %s: %w", id, err)
		}
		prefs, err := s.deps.Matches.GetPreferences(ctx, id)
		if err != nil {
			if errors.Is(err, app.ErrNotFound) {
				continue
			}
			return nil, fmt.Errorf("preferences %s: %w", id, err)
		}
		out = append(out, matchContext{userID: id, profile: profile, prefs: prefs})
	}
	return out, nil
}
