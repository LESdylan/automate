package automation

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	app "github.com/univers42/jobRadar42/internal/application"
	"github.com/univers42/jobRadar42/internal/domain/applications"
	"github.com/univers42/jobRadar42/internal/domain/events"
	"github.com/univers42/jobRadar42/internal/domain/jobs"
	"github.com/univers42/jobRadar42/internal/domain/sources"
	rg "github.com/univers42/jobRadar42/pkg/resourcegovernor"
)

func hostOf(provider sources.Provider) string {
	switch provider {
	case sources.Greenhouse:
		return "boards-api.greenhouse.io"
	case sources.Lever:
		return "api.lever.co"
	case sources.Ashby:
		return "api.ashbyhq.com"
	default:
		return ""
	}
}

func (s *Service) ProposeSourceCandidates(ctx context.Context, key string, req SourceCandidatesRequest) (SourceCandidatesResult, error) {
	if err := validateCandidates(req); err != nil {
		return SourceCandidatesResult{}, err
	}
	worst := rg.ResourceCost{ResourceReads: int64(len(req.Candidates)), ResourceWrites: int64(len(req.Candidates)), ResourceRequests: int64(1 + len(req.Candidates))}
	return idempotent(ctx, s, "candidates", key, req, worst, func(ctx context.Context) (SourceCandidatesResult, rg.ResourceCost, error) {
		actual := rg.ResourceCost{}
		result := SourceCandidatesResult{Candidates: make([]SourceCandidateResult, 0, len(req.Candidates))}
		now := s.now()
		for _, candidate := range req.Candidates {
			actual[ResourceReads]++
			sourceID, err := sources.NewID(sources.Provider(candidate.Provider), candidate.Token)
			if err != nil {
				return SourceCandidatesResult{}, actual, invalid(err.Error())
			}
			token := strings.ToLower(candidate.Token)
			existing, err := s.deps.Sources.GetSource(ctx, sourceID)
			if err == nil {
				result.Candidates = append(result.Candidates, SourceCandidateResult{
					SourceID: sourceID, Provider: candidate.Provider, Token: token,
					ValidationResult: "pending", State: string(existing.State),
				})
				continue
			}
			if !errors.Is(err, app.ErrNotFound) {
				return SourceCandidatesResult{}, actual, fmt.Errorf("load source: %w", err)
			}
			companyName := candidate.CompanyName
			if companyName == "" {
				companyName = token
			}
			sum := sha256.Sum256([]byte(sourceID))
			source := sources.Source{
				SourceID: sourceID, Provider: sources.Provider(candidate.Provider), Token: token,
				CompanyID: "co_" + hex.EncodeToString(sum[:8]), CompanyName: companyName,
				Host: hostOf(sources.Provider(candidate.Provider)), Enabled: false, State: sources.Disabled, Priority: sources.Normal,
			}
			if err := s.deps.Sources.PutSource(ctx, source, 0); err != nil && !errors.Is(err, app.ErrConflict) {
				return SourceCandidatesResult{}, actual, fmt.Errorf("store candidate: %w", err)
			}
			actual[ResourceWrites]++
			if err := s.appendSourceEvent(ctx, source, key, now); err != nil {
				return SourceCandidatesResult{}, actual, err
			}
			result.Candidates = append(result.Candidates, SourceCandidateResult{
				SourceID: sourceID, Provider: candidate.Provider, Token: token, ValidationResult: "pending", State: string(sources.Disabled),
			})
		}
		return result, actual, nil
	})
}

func (s *Service) appendSourceEvent(ctx context.Context, source sources.Source, key string, now time.Time) error {
	proposedBy := s.cfg.UserID
	if proposedBy == "" {
		proposedBy = "automation"
	}
	payload, err := json.Marshal(map[string]any{
		"source_id": source.SourceID, "provider": string(source.Provider), "token": source.Token,
		"origin": "import", "validation_result": "pending", "state": string(source.State), "proposed_by": proposedBy,
	})
	if err != nil {
		return fmt.Errorf("encode source event: %w", err)
	}
	idempotencyKey := "source.discovered/" + source.SourceID
	envelope, err := events.NewEnvelope(events.Envelope{
		ID: eventID(now, idempotencyKey), Type: events.SourceDiscovered, SchemaVersion: 1, OccurredAt: now,
		CorrelationID: clip("automation/"+key, 128), IdempotencyKey: idempotencyKey, Payload: payload,
	})
	if err != nil {
		return fmt.Errorf("build source event: %w", err)
	}
	if err := s.deps.Events.AppendEvent(ctx, envelope); err != nil && !errors.Is(err, app.ErrConflict) {
		return fmt.Errorf("append source event: %w", err)
	}
	return nil
}

func (s *Service) RecordApplicationStatus(ctx context.Context, key string, req ApplicationStatusRequest) (ApplicationStatusResult, error) {
	if err := validateApplicationStatus(req); err != nil {
		return ApplicationStatusResult{}, err
	}
	userID, err := s.scope(req.UserID)
	if err != nil {
		return ApplicationStatusResult{}, err
	}
	return idempotent(ctx, s, "application", key, req, rg.ResourceCost{ResourceReads: 2, ResourceWrites: 2}, func(ctx context.Context) (ApplicationStatusResult, rg.ResourceCost, error) {
		actual := rg.ResourceCost{ResourceReads: 1}
		if _, err := s.deps.Jobs.GetJob(ctx, req.JobID); err != nil {
			if errors.Is(err, app.ErrNotFound) {
				return ApplicationStatusResult{}, actual, &Error{Code: CodeNotFound, Message: "job not found"}
			}
			return ApplicationStatusResult{}, actual, fmt.Errorf("load job: %w", err)
		}
		current, err := s.deps.Applications.GetApplication(ctx, userID, req.JobID)
		existed := err == nil
		if err != nil && !errors.Is(err, app.ErrNotFound) {
			return ApplicationStatusResult{}, actual, fmt.Errorf("load application: %w", err)
		}
		now := s.now()
		actionID := clip("automation/"+key, 256)
		if !existed {
			initial, err := applications.NewApplication(userID, req.JobID, now, req.Actor, clip(actionID+"/discovered", 256))
			if err != nil {
				return ApplicationStatusResult{}, actual, fmt.Errorf("new application: %w", err)
			}
			if err := s.deps.Applications.PutApplication(ctx, initial, 0); err != nil && !errors.Is(err, app.ErrConflict) {
				return ApplicationStatusResult{}, actual, fmt.Errorf("create application: %w", err)
			}
			actual[ResourceWrites]++
			current, err = s.deps.Applications.GetApplication(ctx, userID, req.JobID)
			if err != nil {
				return ApplicationStatusResult{}, actual, fmt.Errorf("reload application: %w", err)
			}
			if err := s.appendApplicationEvent(ctx, events.ApplicationCreated, userID, req.JobID, nil, applications.Discovered, req.Actor, actionID, now, nil); err != nil {
				return ApplicationStatusResult{}, actual, err
			}
		}
		from := current.State
		updated, err := applications.TransitionBy(current, applications.State(req.To), now, req.Actor, actionID)
		if err != nil {
			if strings.Contains(err.Error(), "forbidden transition") {
				return ApplicationStatusResult{}, actual, &Error{Code: CodeForbiddenTransition, Message: err.Error()}
			}
			return ApplicationStatusResult{}, actual, fmt.Errorf("transition: %w", err)
		}
		if updated.State == current.State {
			return applicationResult(updated), actual, nil
		}
		if err := s.deps.Applications.PutApplication(ctx, updated, current.Version); err != nil {
			return ApplicationStatusResult{}, actual, fmt.Errorf("store application: %w", err)
		}
		actual[ResourceWrites]++
		if err := s.appendApplicationEvent(ctx, events.ApplicationStatusChanged, userID, req.JobID, &from, updated.State, req.Actor, actionID, now, req.Note); err != nil {
			return ApplicationStatusResult{}, actual, err
		}
		return applicationResult(updated), actual, nil
	})
}

func applicationResult(a applications.Application) ApplicationStatusResult {
	return ApplicationStatusResult{UserID: a.UserID, JobID: a.JobID, State: string(a.State), ChangedAt: a.ChangedAt.UTC()}
}

func (s *Service) appendApplicationEvent(ctx context.Context, kind events.Type, userID, jobID string, from *applications.State, to applications.State, actor, actionID string, now time.Time, note *string) error {
	var payload map[string]any
	if kind == events.ApplicationCreated {
		payload = map[string]any{
			"job_id": jobID, "state": string(to), "origin": "automation",
			"changed_at": now.UTC().Format(time.RFC3339Nano), "external_ref": nil,
		}
	} else {
		payload = map[string]any{
			"job_id": jobID, "from": string(*from), "to": string(to), "actor": actor,
			"changed_at": now.UTC().Format(time.RFC3339Nano), "note": note,
		}
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encode application event: %w", err)
	}
	idempotencyKey := string(kind) + "/" + userID + "/" + jobID + "/" + actionID
	envelope, err := events.NewEnvelope(events.Envelope{
		ID: eventID(now, idempotencyKey), Type: kind, SchemaVersion: 1, OccurredAt: now,
		CorrelationID: clip("automation/"+actionID, 128), UserID: new(userID), IdempotencyKey: clip(idempotencyKey, 256), Payload: raw,
	})
	if err != nil {
		return fmt.Errorf("build application event: %w", err)
	}
	if err := s.deps.Events.AppendEvent(ctx, envelope); err != nil && !errors.Is(err, app.ErrConflict) {
		return fmt.Errorf("append application event: %w", err)
	}
	return nil
}

func (s *Service) SubmitEnrichment(ctx context.Context, key string, req EnrichmentRequest) (EnrichmentResult, error) {
	if err := validateEnrichment(req); err != nil {
		return EnrichmentResult{}, err
	}
	return idempotent(ctx, s, "enrichment", key, req, rg.ResourceCost{ResourceReads: 1, ResourceWrites: 1}, func(ctx context.Context) (EnrichmentResult, rg.ResourceCost, error) {
		actual := rg.ResourceCost{ResourceReads: 1}
		job, err := s.deps.Jobs.GetJob(ctx, req.JobID)
		if err != nil {
			if errors.Is(err, app.ErrNotFound) {
				return EnrichmentResult{}, actual, &Error{Code: CodeNotFound, Message: "job not found"}
			}
			return EnrichmentResult{}, actual, fmt.Errorf("load job: %w", err)
		}
		enrichmentKey := req.JobID + "/" + req.Model + "/" + strconv.Itoa(req.SchemaVersion)
		fp := fingerprint(req.Fields)
		s.mu.Lock()
		previous, seen := s.enriched[enrichmentKey]
		s.mu.Unlock()
		if seen {
			if previous == fp {
				return EnrichmentResult{JobID: req.JobID, Status: "skipped", Reason: new("already enriched for this model and schema version")}, actual, nil
			}
			return EnrichmentResult{}, actual, &Error{Code: CodeAlreadyEnriched, Message: "job already enriched for this model and schema version"}
		}
		updated := applyFields(job, req.Fields)
		updated.ContentHash = jobs.ContentHash(updated)
		updated.LastUpdatedAt = s.now()
		if err := s.deps.Jobs.PutJob(ctx, updated, job.Version); err != nil {
			return EnrichmentResult{}, actual, fmt.Errorf("store enriched job: %w", err)
		}
		actual[ResourceWrites]++
		users, err := s.matchContexts(ctx)
		if err != nil {
			return EnrichmentResult{}, actual, err
		}
		if err := s.storeMatches(ctx, users, updated, s.now()); err != nil {
			return EnrichmentResult{}, actual, err
		}
		s.mu.Lock()
		s.enriched[enrichmentKey] = fp
		s.mu.Unlock()
		return EnrichmentResult{JobID: req.JobID, Status: "applied"}, actual, nil
	})
}

func applyFields(job jobs.Job, f EnrichmentFields) jobs.Job {
	if f.Title != nil {
		job.Title = new(*f.Title)
	}
	if f.Seniority != nil {
		job.Seniority = new(jobs.Seniority(*f.Seniority))
	}
	if f.EmploymentType != nil {
		job.EmploymentType = new(jobs.EmploymentType(*f.EmploymentType))
	}
	if f.RemotePolicy != nil {
		job.RemotePolicy = new(jobs.RemotePolicy(*f.RemotePolicy))
	}
	if f.RequiredSkills != nil {
		job.RequiredSkills = new(*f.RequiredSkills)
	}
	if f.PreferredSkills != nil {
		job.PreferredSkills = new(*f.PreferredSkills)
	}
	if f.ExperienceMinYears != nil {
		job.ExperienceMinYears = new(*f.ExperienceMinYears)
	}
	if f.ExperienceMaxYears != nil {
		job.ExperienceMaxYears = new(*f.ExperienceMaxYears)
	}
	if f.Languages != nil {
		job.Languages = new(*f.Languages)
	}
	if f.Location != nil {
		job.Location = new(*f.Location)
	}
	return job
}

func (s *Service) RequestRun(ctx context.Context, key string, req RunRequest) (RunResult, error) {
	if err := validateRun(req); err != nil {
		return RunResult{}, err
	}
	return idempotent(ctx, s, "run", key, req, rg.ResourceCost{}, func(ctx context.Context) (RunResult, rg.ResourceCost, error) {
		runID, err := s.deps.Runner.RequestRun(ctx, req.Reason)
		if err != nil {
			return RunResult{}, rg.ResourceCost{}, runnerError(err)
		}
		return RunResult{Status: "accepted", RunID: runID}, rg.ResourceCost{}, nil
	})
}

func runnerError(err error) error {
	switch {
	case errors.Is(err, rg.ErrPaused):
		return &Error{Code: CodePaused, Message: "the system is paused"}
	case errors.Is(err, rg.ErrQuotaExceeded):
		return &Error{Code: CodeQuotaExceeded, Message: "the governor refused the reservation"}
	case errors.Is(err, app.ErrConflict):
		return &Error{Code: CodeLeaseBusy, Message: "scheduler lease is held"}
	default:
		return &Error{Code: CodeUnavailable, Message: "the run could not be accepted"}
	}
}
