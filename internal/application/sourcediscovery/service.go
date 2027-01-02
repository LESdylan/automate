package sourcediscovery

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/domain/events"
	"github.com/LESdylan/automate/internal/domain/jobs"
	"github.com/LESdylan/automate/internal/domain/sources"
)

const (
	ResourceValidation = "source_validation_requests"

	OutcomePending   = "pending"
	OutcomeDuplicate = "duplicate"
	OutcomeRefused   = "refused"
	OutcomeInvalid   = "invalid"
	OutcomeActivated = "activated"
	OutcomeRejected  = "rejected"

	pageSize      = 100
	maxProposer   = 128
	maxJobPairs   = 100
	defaultIntake = 5
)

type Proposal struct {
	SourceID string
	Provider sources.Provider
	Token    string
	State    sources.State
	Outcome  string
	Reason   string
}

type Deps struct {
	Sources   app.SourceStore
	Events    app.EventStore
	Providers map[sources.Provider]app.Provider
	Governor  app.Governor
	Clock     app.Clock
}

type Config struct {
	AutoActivate          bool
	MaxValidationsPerTick int
	MaxIntakePerTick      int
	MaxPending            int
	MaxSources            int
}

func (c Config) withDefaults() Config {
	if c.MaxValidationsPerTick <= 0 {
		c.MaxValidationsPerTick = 1
	}
	if c.MaxIntakePerTick <= 0 {
		c.MaxIntakePerTick = defaultIntake
	}
	if c.MaxPending <= 0 {
		c.MaxPending = 200
	}
	if c.MaxSources <= 0 {
		c.MaxSources = 20
	}
	return c
}

type jobPair struct {
	provider sources.Provider
	token    string
}

type Service struct {
	deps      Deps
	cfg       Config
	mu        sync.Mutex
	fileLines []string
	jobPairs  []jobPair
	skipped   atomic.Bool
	validated atomic.Int64
	activated atomic.Int64
	rejected  atomic.Int64
	deferred  atomic.Int64
}

func New(deps Deps, cfg Config) (*Service, error) {
	if deps.Sources == nil || deps.Events == nil || deps.Governor == nil || deps.Clock == nil || deps.Providers == nil {
		return nil, errors.New("sourcediscovery: missing dependency")
	}
	return &Service{deps: deps, cfg: cfg.withDefaults()}, nil
}

func (s *Service) Propose(ctx context.Context, raw string) (Proposal, error) {
	provider, token, host, err := RecognizeWithHost(raw)
	if err != nil {
		return Proposal{Outcome: OutcomeInvalid, Reason: err.Error()}, nil
	}
	return storeCandidate(ctx, s.deps.Sources, provider, token, "", host, s.cfg.MaxPending)
}

func (s *Service) ProposeIdentity(ctx context.Context, provider sources.Provider, token, name string) (Proposal, error) {
	return StoreCandidate(ctx, s.deps.Sources, provider, token, name, s.cfg.MaxPending)
}

func StoreCandidate(ctx context.Context, store app.SourceStore, provider sources.Provider, token, name string, maxPending int) (Proposal, error) {
	return storeCandidate(ctx, store, provider, token, name, "", maxPending)
}

func storeCandidate(ctx context.Context, store app.SourceStore, provider sources.Provider, token, name, host string, maxPending int) (Proposal, error) {
	id, err := sources.NewID(provider, token)
	if err != nil {
		return Proposal{Outcome: OutcomeInvalid, Reason: err.Error()}, nil
	}
	token = strings.ToLower(token)
	existing, err := store.GetSource(ctx, id)
	if err == nil {
		return Proposal{SourceID: id, Provider: provider, Token: token, State: existing.State, Outcome: OutcomeDuplicate}, nil
	}
	if !errors.Is(err, app.ErrNotFound) {
		return Proposal{}, fmt.Errorf("load source: %w", err)
	}
	if maxPending > 0 {
		count, err := countPending(ctx, store, maxPending)
		if err != nil {
			return Proposal{}, err
		}
		if count >= maxPending {
			return Proposal{SourceID: id, Provider: provider, Token: token, Outcome: OutcomeRefused, Reason: "the pending candidate limit is reached"}, nil
		}
	}
	return storeNewCandidate(ctx, store, id, provider, token, name, host)
}

func storeNewCandidate(ctx context.Context, store app.SourceStore, id string, provider sources.Provider, token, name, host string) (Proposal, error) {
	if name == "" {
		name = token
	}
	if host == "" {
		host = apiHost(provider)
	}
	companyID := companyIDFor(id)
	if err := ensureCompany(ctx, store, companyID, name); err != nil {
		return Proposal{}, err
	}
	source := sources.Source{
		SourceID: id, Provider: provider, Token: token, CompanyID: companyID, CompanyName: name,
		Host: host, Enabled: false, State: sources.Pending, Priority: sources.Normal,
	}
	if err := store.PutSource(ctx, source, 0); err != nil {
		if errors.Is(err, app.ErrConflict) {
			if existing, getErr := store.GetSource(ctx, id); getErr == nil {
				return Proposal{SourceID: id, Provider: provider, Token: token, State: existing.State, Outcome: OutcomeDuplicate}, nil
			}
		}
		return Proposal{}, fmt.Errorf("store candidate: %w", err)
	}
	return Proposal{SourceID: id, Provider: provider, Token: token, State: sources.Pending, Outcome: OutcomePending}, nil
}

func (s *Service) Approve(ctx context.Context, sourceID, actor string) (Proposal, error) {
	src, err := s.deps.Sources.GetSource(ctx, sourceID)
	if errors.Is(err, app.ErrNotFound) {
		return Proposal{SourceID: sourceID, Outcome: OutcomeInvalid, Reason: "unknown source"}, nil
	}
	if err != nil {
		return Proposal{}, fmt.Errorf("load source: %w", err)
	}
	if src.State == sources.Active {
		return Proposal{SourceID: sourceID, Provider: src.Provider, Token: src.Token, State: src.State, Outcome: OutcomeDuplicate, Reason: "already active"}, nil
	}
	if src.State != sources.Validated {
		return Proposal{SourceID: sourceID, Provider: src.Provider, Token: src.Token, State: src.State, Outcome: OutcomeInvalid, Reason: "not a validated candidate"}, nil
	}
	active, err := s.countMatching(ctx, func(x sources.Source) bool { return x.Enabled }, s.cfg.MaxSources)
	if err != nil {
		return Proposal{}, err
	}
	if active >= s.cfg.MaxSources {
		return Proposal{SourceID: sourceID, Provider: src.Provider, Token: src.Token, State: src.State, Outcome: OutcomeRefused, Reason: "the active source limit is reached"}, nil
	}
	activated := activate(src)
	if err := s.deps.Sources.PutSource(ctx, activated, src.Version); err != nil {
		return Proposal{}, fmt.Errorf("activate source: %w", err)
	}
	if err := s.emitDiscovered(ctx, activated, actor); err != nil {
		return Proposal{}, err
	}
	return Proposal{SourceID: sourceID, Provider: src.Provider, Token: src.Token, State: sources.Active, Outcome: OutcomeActivated}, nil
}

func (s *Service) Reject(ctx context.Context, sourceID, _, _ string) (Proposal, error) {
	src, err := s.deps.Sources.GetSource(ctx, sourceID)
	if errors.Is(err, app.ErrNotFound) {
		return Proposal{SourceID: sourceID, Outcome: OutcomeInvalid, Reason: "unknown source"}, nil
	}
	if err != nil {
		return Proposal{}, fmt.Errorf("load source: %w", err)
	}
	if src.State == sources.Rejected {
		return Proposal{SourceID: sourceID, Provider: src.Provider, Token: src.Token, State: src.State, Outcome: OutcomeDuplicate}, nil
	}
	if src.State != sources.Pending && src.State != sources.Validated {
		return Proposal{SourceID: sourceID, Provider: src.Provider, Token: src.Token, State: src.State, Outcome: OutcomeInvalid, Reason: "not a candidate"}, nil
	}
	rejected := src
	rejected.State, rejected.Enabled, rejected.NextScheduledAt = sources.Rejected, false, nil
	if err := s.deps.Sources.PutSource(ctx, rejected, src.Version); err != nil {
		return Proposal{}, fmt.Errorf("reject candidate: %w", err)
	}
	if err := s.emitFailed(ctx, rejected, failureAdmin, 0); err != nil {
		return Proposal{}, err
	}
	return Proposal{SourceID: sourceID, Provider: src.Provider, Token: src.Token, State: sources.Rejected, Outcome: OutcomeRejected}, nil
}

func (s *Service) QueueFileLines(lines []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fileLines = append(s.fileLines, lines...)
}

func (s *Service) RecordJobURLs(sourceID string, job jobs.Job) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, raw := range []*string{job.OriginalApplicationURL, job.CanonicalURL} {
		if raw == nil {
			continue
		}
		provider, token, err := Recognize(*raw)
		if err != nil || string(provider)+":"+token == sourceID {
			continue
		}
		if !s.recordJobPair(provider, token) {
			return
		}
	}
}

func (s *Service) recordJobPair(provider sources.Provider, token string) bool {
	if len(s.jobPairs) >= maxJobPairs {
		return false
	}
	for _, p := range s.jobPairs {
		if p.provider == provider && p.token == token {
			return true
		}
	}
	s.jobPairs = append(s.jobPairs, jobPair{provider: provider, token: token})
	return true
}

func (s *Service) nextIntake() (string, jobPair, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.fileLines) > 0 {
		return s.fileLines[0], jobPair{}, true
	}
	if len(s.jobPairs) > 0 {
		return "", s.jobPairs[0], true
	}
	return "", jobPair{}, false
}

func (s *Service) dropIntake(pair jobPair) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if pair.provider != "" {
		s.jobPairs = s.jobPairs[1:]
		return
	}
	s.fileLines = s.fileLines[1:]
}

func (s *Service) intake(ctx context.Context) error {
	for range s.cfg.MaxIntakePerTick {
		line, pair, ok := s.nextIntake()
		if !ok {
			return nil
		}
		var err error
		if pair.provider != "" {
			_, err = s.ProposeIdentity(ctx, pair.provider, pair.token, pair.token)
		} else {
			_, err = s.Propose(ctx, line)
		}
		if err != nil {
			return err
		}
		s.dropIntake(pair)
	}
	return nil
}

func activate(src sources.Source) sources.Source {
	src.State, src.Enabled, src.Priority = sources.Active, true, sources.Normal
	src.FailureCount, src.NextScheduledAt, src.CooldownUntil = 0, nil, nil
	src.BaselineComplete, src.SyncPending = false, false
	src.Cache = sources.CacheState{}
	return src
}

func (s *Service) listSources(ctx context.Context) ([]sources.Source, error) {
	var out []sources.Source
	cursor := ""
	for {
		page, err := s.deps.Sources.ListSources(ctx, pageSize, cursor)
		if err != nil {
			return nil, fmt.Errorf("list sources: %w", err)
		}
		out = append(out, page.Items...)
		if page.Cursor == "" {
			return out, nil
		}
		cursor = page.Cursor
	}
}

func (s *Service) countMatching(ctx context.Context, match func(sources.Source) bool, limit int) (int, error) {
	count := 0
	cursor := ""
	for {
		page, err := s.deps.Sources.ListSources(ctx, pageSize, cursor)
		if err != nil {
			return 0, fmt.Errorf("list sources: %w", err)
		}
		for _, src := range page.Items {
			if match(src) {
				count++
			}
			if limit > 0 && count >= limit {
				return count, nil
			}
		}
		if page.Cursor == "" {
			return count, nil
		}
		cursor = page.Cursor
	}
}

func countPending(ctx context.Context, store app.SourceStore, limit int) (int, error) {
	count := 0
	cursor := ""
	for {
		page, err := store.ListSources(ctx, pageSize, cursor)
		if err != nil {
			return 0, fmt.Errorf("list sources: %w", err)
		}
		for _, src := range page.Items {
			if src.State == sources.Pending {
				count++
			}
			if limit > 0 && count >= limit {
				return count, nil
			}
		}
		if page.Cursor == "" {
			return count, nil
		}
		cursor = page.Cursor
	}
}

func ensureCompany(ctx context.Context, store app.SourceStore, companyID, name string) error {
	_, err := store.GetCompany(ctx, companyID)
	if err == nil {
		return nil
	}
	if !errors.Is(err, app.ErrNotFound) {
		return fmt.Errorf("load company: %w", err)
	}
	if err := store.PutCompany(ctx, sources.Company{CompanyID: companyID, Name: name}, 0); err != nil && !errors.Is(err, app.ErrConflict) {
		return fmt.Errorf("store company: %w", err)
	}
	return nil
}

func companyIDFor(sourceID string) string {
	sum := sha256.Sum256([]byte(sourceID))
	return "co_" + hex.EncodeToString(sum[:8])
}

func apiHost(provider sources.Provider) string {
	switch provider {
	case sources.Greenhouse:
		return "boards-api.greenhouse.io"
	case sources.Lever:
		return "api.lever.co"
	case sources.Ashby:
		return "api.ashbyhq.com"
	case sources.Workable:
		return "apply.workable.com"
	case sources.Himalayas:
		return "himalayas.app"
	default:
		return ""
	}
}

func (s *Service) emitDiscovered(ctx context.Context, src sources.Source, actor string) error {
	payload, err := json.Marshal(map[string]any{
		"source_id": src.SourceID, "provider": string(src.Provider), "token": src.Token,
		"origin": stepName, "validation_result": "valid", "state": string(src.State), "proposed_by": events.Clip(actor, maxProposer),
	})
	if err != nil {
		return fmt.Errorf("encode source event: %w", err)
	}
	return s.appendEvent(ctx, events.SourceDiscovered, "source.discovered/"+src.SourceID+"/"+string(src.State), src, payload)
}

func (s *Service) emitFailed(ctx context.Context, src sources.Source, kind string, status int) error {
	var response any
	if status != 0 {
		response = status
	}
	payload, err := json.Marshal(map[string]any{
		"source_id": src.SourceID, "provider": string(src.Provider), "failure_kind": kind, "http_status": response,
		"failure_count": src.FailureCount, "state": string(src.State), "polling_interval_seconds": int64(src.PollingInterval / time.Second),
	})
	if err != nil {
		return fmt.Errorf("encode source event: %w", err)
	}
	return s.appendEvent(ctx, events.SourceFailed, "source.failed/"+src.SourceID, src, payload)
}

func (s *Service) appendEvent(ctx context.Context, kind events.Type, idempotencyKey string, src sources.Source, payload []byte) error {
	now := s.deps.Clock.Now().UTC()
	envelope, err := events.NewEnvelope(events.Envelope{
		ID: events.NewID(now, idempotencyKey), Type: kind, SchemaVersion: 1, OccurredAt: now,
		CorrelationID: "source-discovery/" + src.SourceID, IdempotencyKey: idempotencyKey, Payload: payload,
	})
	if err != nil {
		return fmt.Errorf("build source event: %w", err)
	}
	if err := s.deps.Events.AppendEvent(ctx, envelope); err != nil && !errors.Is(err, app.ErrConflict) {
		return fmt.Errorf("append source event: %w", err)
	}
	return nil
}
