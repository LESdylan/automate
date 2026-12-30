package sourcediscovery

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/LESdylan/automate/internal/application/tick"
	"github.com/LESdylan/automate/internal/domain/sources"
	"github.com/LESdylan/automate/internal/infrastructure/httpfetch"
	"github.com/LESdylan/automate/internal/infrastructure/providers/fetcherr"
	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
)

const (
	maxAttempts       = 3
	validationBackoff = time.Hour
	validationBudget  = 5 * time.Second
	failureMargin     = time.Second
)

const (
	failureNotFound    = "not_found"
	failureMalformed   = "malformed"
	failureForbidden   = "forbidden"
	failureBlocked     = "blocked"
	failureTooLarge    = "too_large"
	failureExhausted   = "attempts_exhausted"
	failureUnavailable = "provider_unavailable"
	failureAdmin       = "rejected_by_admin"
)

type Result struct {
	Skipped   bool
	Validated int64
	Activated int64
	Rejected  int64
	Deferred  int64
}

const stepName = "source-discovery"

func (s *Service) Name() string { return stepName }

func (s *Service) Control() bool { return false }

func (s *Service) Result() Result {
	return Result{
		Skipped:   s.skipped.Load(),
		Validated: s.validated.Load(),
		Activated: s.activated.Load(),
		Rejected:  s.rejected.Load(),
		Deferred:  s.deferred.Load(),
	}
}

func (s *Service) Run(ctx context.Context, run *tick.Run) error {
	s.skipped.Store(false)
	s.validated.Store(0)
	s.activated.Store(0)
	s.rejected.Store(0)
	s.deferred.Store(0)
	if run.Mode != rg.Normal {
		s.skipped.Store(true)
		return nil
	}
	if err := s.intake(ctx); err != nil {
		return err
	}
	now := s.deps.Clock.Now()
	due, err := s.dueCandidates(ctx, now)
	if err != nil {
		return err
	}
	return s.validateDue(ctx, run, due, now)
}

func (s *Service) validateDue(ctx context.Context, run *tick.Run, due []sources.Source, now time.Time) error {
	done := 0
	for _, candidate := range due {
		if done >= s.cfg.MaxValidationsPerTick {
			break
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if remaining := run.Remaining(); remaining > 0 && remaining < failureMargin {
			break
		}
		if err := s.validate(ctx, run, candidate, now); err != nil {
			if errors.Is(err, rg.ErrQuotaExceeded) {
				break
			}
			return err
		}
		done++
	}
	return nil
}

func (s *Service) dueCandidates(ctx context.Context, now time.Time) ([]sources.Source, error) {
	all, err := s.listSources(ctx)
	if err != nil {
		return nil, err
	}
	var due []sources.Source
	for _, src := range all {
		if src.State != sources.Pending {
			continue
		}
		if src.NextScheduledAt != nil && now.Before(*src.NextScheduledAt) {
			continue
		}
		due = append(due, src)
	}
	slices.SortFunc(due, func(a, b sources.Source) int { return strings.Compare(a.SourceID, b.SourceID) })
	return due, nil
}

func (s *Service) validate(ctx context.Context, run *tick.Run, candidate sources.Source, now time.Time) error {
	provider, ok := s.deps.Providers[candidate.Provider]
	if !ok {
		return s.rejectCandidate(ctx, candidate, failureUnavailable, 0, now)
	}
	id := "source-validation/" + rand.Text()
	cost := rg.ResourceCost{ResourceValidation: 1}
	if _, err := s.deps.Governor.Reserve(ctx, id, cost); err != nil {
		return err
	}
	if err := s.deps.Governor.MarkStarted(ctx, id); err != nil {
		return fmt.Errorf("start validation: %w", err)
	}
	fetchCtx, cancel := s.fetchContext(ctx, run)
	_, _, _, _, fetchErr := provider.Fetch(fetchCtx, candidate, sources.CacheState{})
	cancel()
	if err := s.deps.Governor.Commit(ctx, id, cost); err != nil {
		return fmt.Errorf("commit validation: %w", err)
	}
	if fetchErr != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var response httpfetch.Error
		errors.As(fetchErr, &response)
		status := response.Status
		switch fetcherr.KindOf(fetchErr) {
		case httpfetch.NotFound:
			return s.rejectCandidate(ctx, candidate, failureNotFound, status, now)
		case httpfetch.Malformed:
			return s.rejectCandidate(ctx, candidate, failureMalformed, status, now)
		case httpfetch.Forbidden:
			return s.rejectCandidate(ctx, candidate, failureForbidden, status, now)
		case httpfetch.Blocked:
			return s.rejectCandidate(ctx, candidate, failureBlocked, status, now)
		case httpfetch.TooLarge:
			return s.rejectCandidate(ctx, candidate, failureTooLarge, status, now)
		default:
			return s.deferCandidate(ctx, candidate, status, now)
		}
	}
	return s.acceptCandidate(ctx, candidate, now)
}

func (s *Service) fetchContext(ctx context.Context, run *tick.Run) (context.Context, context.CancelFunc) {
	budget := validationBudget
	if remaining := run.Remaining(); remaining > 0 {
		available := remaining - failureMargin
		if available <= 0 {
			available = remaining
		}
		if available < budget {
			budget = available
		}
	}
	if budget <= 0 {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, budget)
}

func (s *Service) acceptCandidate(ctx context.Context, candidate sources.Source, now time.Time) error {
	if s.cfg.AutoActivate {
		active, err := s.countMatching(ctx, func(x sources.Source) bool { return x.Enabled }, s.cfg.MaxSources)
		if err != nil {
			return err
		}
		if active < s.cfg.MaxSources {
			activated := activate(candidate)
			if err := s.deps.Sources.PutSource(ctx, activated, candidate.Version); err != nil {
				return fmt.Errorf("activate candidate: %w", err)
			}
			if err := s.emitDiscovered(ctx, activated, stepName); err != nil {
				return err
			}
			s.activated.Add(1)
			return nil
		}
	}
	validated := candidate
	validated.State, validated.Enabled, validated.NextScheduledAt = sources.Validated, false, nil
	validated.FailureCount = 0
	if err := s.deps.Sources.PutSource(ctx, validated, candidate.Version); err != nil {
		return fmt.Errorf("validate candidate: %w", err)
	}
	if err := s.emitDiscovered(ctx, validated, stepName); err != nil {
		return err
	}
	s.validated.Add(1)
	return nil
}

func (s *Service) deferCandidate(ctx context.Context, candidate sources.Source, status int, now time.Time) error {
	attempts := candidate.FailureCount + 1
	if attempts >= maxAttempts {
		exhausted := candidate
		exhausted.FailureCount = attempts
		return s.rejectCandidate(ctx, exhausted, failureExhausted, status, now)
	}
	deferred := candidate
	deferred.State, deferred.FailureCount = sources.Pending, attempts
	next := now.Add(validationBackoff << (attempts - 1))
	deferred.NextScheduledAt = &next
	if err := s.deps.Sources.PutSource(ctx, deferred, candidate.Version); err != nil {
		return fmt.Errorf("defer candidate: %w", err)
	}
	s.deferred.Add(1)
	return nil
}

func (s *Service) rejectCandidate(ctx context.Context, candidate sources.Source, kind string, status int, now time.Time) error {
	rejected := candidate
	rejected.State, rejected.Enabled, rejected.NextScheduledAt = sources.Rejected, false, nil
	if err := s.deps.Sources.PutSource(ctx, rejected, candidate.Version); err != nil {
		return fmt.Errorf("reject candidate: %w", err)
	}
	if err := s.emitFailed(ctx, rejected, kind, status); err != nil {
		return err
	}
	s.rejected.Add(1)
	return nil
}
