package automation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	app "github.com/univers42/jobRadar42/internal/application"
	"github.com/univers42/jobRadar42/internal/domain/candidates"
	"github.com/univers42/jobRadar42/internal/domain/dedup"
	"github.com/univers42/jobRadar42/internal/domain/events"
	"github.com/univers42/jobRadar42/internal/domain/jobs"
	"github.com/univers42/jobRadar42/internal/domain/matching"
	"github.com/univers42/jobRadar42/internal/domain/normalize"
	"github.com/univers42/jobRadar42/internal/domain/sources"
	rg "github.com/univers42/jobRadar42/pkg/resourcegovernor"
)

type matchContext struct {
	userID  string
	profile candidates.CandidateProfile
	prefs   candidates.UserPreferences
}

func (s *Service) IngestJobs(ctx context.Context, key string, req IngestRequest) (IngestResult, error) {
	if err := validateIngest(req); err != nil {
		return IngestResult{}, err
	}
	worst := rg.ResourceCost{ResourceReads: int64(1 + len(req.Postings)), ResourceWrites: int64(len(req.Postings))}
	return idempotent(ctx, s, "ingest", key, req, worst, func(ctx context.Context) (IngestResult, rg.ResourceCost, error) {
		return s.ingest(ctx, key, req)
	})
}

func (s *Service) ingest(ctx context.Context, key string, req IngestRequest) (IngestResult, rg.ResourceCost, error) {
	actual := rg.ResourceCost{ResourceReads: 1}
	source, err := s.deps.Sources.GetSource(ctx, req.SourceID)
	if err != nil {
		if errors.Is(err, app.ErrNotFound) {
			return IngestResult{}, actual, &Error{Code: CodeSourceNotFound, Message: "source " + req.SourceID + " is not registered"}
		}
		return IngestResult{}, actual, fmt.Errorf("load source: %w", err)
	}
	users, err := s.matchContexts(ctx)
	if err != nil {
		return IngestResult{}, actual, err
	}
	now := s.now()
	result := IngestResult{Results: make([]IngestResultItem, 0, len(req.Postings))}
	for _, posting := range req.Postings {
		actual[ResourceReads]++
		item, wrote, err := s.ingestOne(ctx, users, source, posting, key, now)
		if err != nil {
			return IngestResult{}, actual, err
		}
		if wrote {
			actual[ResourceWrites]++
		}
		result.Results = append(result.Results, item)
	}
	return result, actual, nil
}

func (s *Service) ingestOne(ctx context.Context, users []matchContext, source sources.Source, posting IngestPosting, key string, now time.Time) (IngestResultItem, bool, error) {
	item := IngestResultItem{ExternalID: posting.ExternalID}
	domainPosting, err := toPosting(posting)
	if err != nil {
		return item, false, invalid(err.Error())
	}
	job, err := normalize.Job(s.cfg.Lexicon, source, domainPosting, now)
	if err != nil {
		return item, false, invalid("posting could not be normalized: " + err.Error())
	}
	known, member, err := s.knownFor(ctx, job)
	if err != nil {
		return item, false, err
	}
	outcome := dedup.Classify(job, known, now)
	switch outcome.Kind {
	case dedup.Unchanged:
		item.JobID, item.Status = new(job.JobID), "unchanged"
		return item, false, nil
	case dedup.Alias, dedup.Duplicate, dedup.Repost, dedup.Distinct:
		item.JobID, item.Status = new(job.JobID), "rejected"
		item.Reason = new(string(outcome.Kind))
		return item, false, nil
	}
	created := outcome.Kind == dedup.New
	if !created {
		old, err := s.deps.Jobs.GetJob(ctx, outcome.Of)
		if err != nil {
			return item, false, fmt.Errorf("reload job: %w", err)
		}
		job.JobID = old.JobID
		job.Version = old.Version
		job.FirstObservedAt = old.FirstObservedAt
		job.RepostOf, job.PossibleDuplicateOf = old.RepostOf, old.PossibleDuplicateOf
	}
	job.LastObservedAt, job.LastUpdatedAt = now, now
	add, remove := dedupKeys(job), []jobs.DedupKey(nil)
	if !created {
		old, err := s.deps.Jobs.GetJob(ctx, job.JobID)
		if err != nil {
			return item, false, fmt.Errorf("reload job keys: %w", err)
		}
		add, remove = diffKeys(dedupKeys(old), dedupKeys(job))
	}
	member.SourceID, member.ExternalID, member.JobID = source.SourceID, job.ExternalID, job.JobID
	member.ContentHash, member.State, member.PendingMatch = job.ContentHash, "active", true
	delta := app.JobDelta{Member: member, Job: job, Add: add, Remove: remove}
	if err := s.deps.Jobs.ApplyDelta(ctx, delta); err != nil {
		return item, false, fmt.Errorf("apply job delta: %w", err)
	}
	if err := s.storeMatches(ctx, users, job, now); err != nil {
		return item, false, err
	}
	kind := events.JobDiscovered
	if !created {
		kind = events.JobUpdated
	}
	if err := s.appendJobEvent(ctx, kind, job, key, now); err != nil {
		return item, false, err
	}
	item.JobID = new(job.JobID)
	if created {
		item.Status = "created"
	} else {
		item.Status = "updated"
	}
	return item, true, nil
}

func toPosting(p IngestPosting) (jobs.Posting, error) {
	out := jobs.Posting{
		ExternalID: p.ExternalID, Title: new(p.Title), ListingURL: p.ListingURL, ApplyURL: p.ApplyURL,
		Description: p.Excerpt, Locations: p.Locations, Remote: p.Remote, WorkplaceType: p.WorkplaceType,
		EmploymentType: p.EmploymentType, Language: p.Language,
	}
	if out.Title != nil && strings.TrimSpace(*out.Title) == "" {
		return jobs.Posting{}, errors.New("title must not be blank")
	}
	if p.PublishedAt != nil {
		at, err := time.Parse(time.RFC3339, *p.PublishedAt)
		if err != nil {
			return jobs.Posting{}, errors.New("published_at must be RFC 3339")
		}
		out.PublishedAt = new(at.UTC())
	}
	if p.ProviderUpdatedAt != nil {
		at, err := time.Parse(time.RFC3339, *p.ProviderUpdatedAt)
		if err != nil {
			return jobs.Posting{}, errors.New("provider_updated_at must be RFC 3339")
		}
		out.ProviderUpdatedAt = new(at.UTC())
	}
	if p.SalaryMin != nil || p.SalaryMax != nil || p.Currency != nil || p.SalaryPeriod != nil {
		salary := jobs.Salary{SalaryMin: p.SalaryMin, SalaryMax: p.SalaryMax, Currency: p.Currency}
		if p.SalaryPeriod != nil {
			salary.SalaryPeriod = new(jobs.SalaryPeriod(*p.SalaryPeriod))
		}
		raw, err := json.Marshal(salary)
		if err != nil {
			return jobs.Posting{}, fmt.Errorf("encode compensation: %w", err)
		}
		out.Compensation = raw
	}
	return out, nil
}

func (s *Service) knownFor(ctx context.Context, job jobs.Job) ([]dedup.Known, sources.Membership, error) {
	seen := make(map[string]bool)
	var known []dedup.Known
	var member sources.Membership
	add := func(id string) error {
		if id == "" || seen[id] {
			return nil
		}
		seen[id] = true
		stored, err := s.deps.Jobs.GetJob(ctx, id)
		if errors.Is(err, app.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		known = append(known, knownOf(stored))
		return nil
	}
	if err := add(job.JobID); err != nil {
		return nil, member, err
	}
	page, err := s.deps.Jobs.ListJobMemberships(ctx, job.JobID, 100, "")
	if err != nil && !errors.Is(err, app.ErrNotFound) {
		return nil, member, fmt.Errorf("list memberships: %w", err)
	}
	for _, m := range page.Items {
		if m.SourceID == job.SourceID && m.ExternalID == job.ExternalID {
			member = m
		}
	}
	keys := dedup.KeysOf(job)
	for _, key := range []struct{ kind, hash string }{{"U", keys.URLKey}, {"K", keys.IdentityKey}} {
		if key.hash == "" {
			continue
		}
		dedupPage, err := s.deps.Jobs.ListDedup(ctx, key.kind, key.hash, 100, "")
		if err != nil {
			return nil, member, fmt.Errorf("list dedup: %w", err)
		}
		for _, k := range dedupPage.Items {
			if err := add(k.JobID); err != nil {
				return nil, member, err
			}
		}
	}
	return known, member, nil
}

func (s *Service) storeMatches(ctx context.Context, users []matchContext, job jobs.Job, now time.Time) error {
	for _, u := range users {
		result := matching.Evaluate(s.cfg.Matching, u.profile, u.prefs, job)
		existing, err := s.deps.Matches.GetMatchByJob(ctx, u.userID, job.JobID)
		existed := err == nil
		if err != nil && !errors.Is(err, app.ErrNotFound) {
			return fmt.Errorf("load match: %w", err)
		}
		updated := candidates.JobMatch{
			UserID: u.userID, JobID: job.JobID, MatchedAt: now, JobHash: job.ContentHash,
			ProfileVersion: u.profile.Version, PreferencesVersion: u.prefs.Version,
			Verdicts: verdictsMap(result), Score: float64(result.Score), Rejected: result.Rejected,
			Explanation: joinExplanation(result.Explanation), MatchedSkills: result.MatchedSkills, MissingSkills: result.MissingSkills,
		}
		if existed {
			updated.MatchedAt = existing.MatchedAt
			updated.IntentID = existing.IntentID
			updated.Notification = existing.Notification
		}
		if err := s.deps.Matches.PutMatch(ctx, updated, existing.Version); err != nil && !errors.Is(err, app.ErrConflict) {
			return fmt.Errorf("store match: %w", err)
		}
	}
	return nil
}

func verdictsMap(result matching.Result) map[string]candidates.Verdict {
	out := make(map[string]candidates.Verdict, len(result.Dimensions))
	for _, d := range result.Dimensions {
		out[string(d.Dimension)] = candidates.Verdict{Result: d.Verdict, Score: d.Score, Evidence: new(d.Reason)}
	}
	return out
}

func (s *Service) appendJobEvent(ctx context.Context, kind events.Type, job jobs.Job, key string, now time.Time) error {
	if job.CanonicalURL == nil || *job.CanonicalURL == "" {
		return nil
	}
	payload, err := json.Marshal(jobDiscoveredPayload(job))
	if err != nil {
		return fmt.Errorf("encode job event: %w", err)
	}
	idempotencyKey := string(kind) + "/" + job.JobID + "/" + job.ContentHash
	envelope, err := events.NewEnvelope(events.Envelope{
		ID: eventID(now, idempotencyKey), Type: kind, SchemaVersion: 1, OccurredAt: now,
		CorrelationID: clip("automation/"+key, 128), IdempotencyKey: idempotencyKey, Payload: payload,
	})
	if err != nil {
		return fmt.Errorf("build %s event: %w", kind, err)
	}
	if err := s.deps.Events.AppendEvent(ctx, envelope); err != nil && !errors.Is(err, app.ErrConflict) {
		return fmt.Errorf("append %s event: %w", kind, err)
	}
	return nil
}

func jobDiscoveredPayload(job jobs.Job) map[string]any {
	var location any
	if job.Location != nil {
		location = *job.Location
	}
	var remote, employment any
	if job.RemotePolicy != nil {
		remote = string(*job.RemotePolicy)
	}
	if job.EmploymentType != nil {
		employment = string(*job.EmploymentType)
	}
	var published any
	verified := false
	if job.PublishedAt != nil {
		published = job.PublishedAt.UTC().Format(time.RFC3339Nano)
		verified = true
	}
	excerpt := ""
	if job.Excerpt != nil {
		excerpt = *job.Excerpt
	}
	title := ""
	if job.Title != nil {
		title = *job.Title
	}
	return map[string]any{
		"job_id": job.JobID, "source_id": job.SourceID, "company_id": job.CompanyID, "title": title,
		"location": location, "remote_policy": remote, "employment_type": employment,
		"canonical_url": *job.CanonicalURL, "content_hash": job.ContentHash, "excerpt": excerpt,
		"published_at": published, "published_at_verified": verified,
		"first_observed_at": job.FirstObservedAt.UTC().Format(time.RFC3339Nano),
	}
}

func knownOf(j jobs.Job) dedup.Known {
	k := dedup.Known{
		JobID: j.JobID, SourceID: j.SourceID, ExternalID: j.ExternalID, Keys: dedup.KeysOf(j),
		ContentHash: j.ContentHash, Status: j.Status, CompanyID: j.CompanyID,
		FirstObservedAt: j.FirstObservedAt, ExpiredAt: j.ExpiredAt,
	}
	if j.Title != nil {
		k.Title = *j.Title
	}
	if j.Excerpt != nil {
		k.Excerpt = *j.Excerpt
	}
	return k
}

func dedupKeys(job jobs.Job) []jobs.DedupKey {
	keys := dedup.KeysOf(job)
	var out []jobs.DedupKey
	if keys.URLKey != "" {
		out = append(out, jobs.DedupKey{Kind: "U", Hash: keys.URLKey, JobID: job.JobID})
	}
	if keys.IdentityKey != "" {
		out = append(out, jobs.DedupKey{Kind: "K", Hash: keys.IdentityKey, JobID: job.JobID})
	}
	return out
}

func diffKeys(previous, current []jobs.DedupKey) (add, remove []jobs.DedupKey) {
	inPrevious := make(map[string]bool, len(previous))
	for _, k := range previous {
		inPrevious[k.Kind+"#"+k.Hash] = true
	}
	inCurrent := make(map[string]bool, len(current))
	for _, k := range current {
		inCurrent[k.Kind+"#"+k.Hash] = true
	}
	for _, k := range current {
		if !inPrevious[k.Kind+"#"+k.Hash] {
			add = append(add, k)
		}
	}
	for _, k := range previous {
		if !inCurrent[k.Kind+"#"+k.Hash] {
			k.Version = 1
			remove = append(remove, k)
		}
	}
	return add, remove
}
