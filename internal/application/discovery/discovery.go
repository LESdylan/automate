package discovery

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	app "github.com/univers42/jobRadar42/internal/application"
	"github.com/univers42/jobRadar42/internal/application/tick"
	"github.com/univers42/jobRadar42/internal/domain/candidates"
	"github.com/univers42/jobRadar42/internal/domain/dedup"
	"github.com/univers42/jobRadar42/internal/domain/events"
	"github.com/univers42/jobRadar42/internal/domain/jobs"
	"github.com/univers42/jobRadar42/internal/domain/matching"
	"github.com/univers42/jobRadar42/internal/domain/normalize"
	"github.com/univers42/jobRadar42/internal/domain/scheduling"
	"github.com/univers42/jobRadar42/internal/domain/sources"
	"github.com/univers42/jobRadar42/internal/infrastructure/httpfetch"
	"github.com/univers42/jobRadar42/internal/infrastructure/providers/fetcherr"
)

const pageSize = 100

const (
	reasonAbsent   = "absent from a complete source listing"
	reasonReplaced = "source posting now belongs to another job"
)

const failureMargin = time.Second

const defaultFetchBudget = 5 * time.Second

var errSkipJob = errors.New("job delta conflicted twice")
var errPersistSource = errors.New("persist source")

type storageError struct{ cause error }

func (e storageError) Error() string { return e.cause.Error() }
func (e storageError) Unwrap() error { return e.cause }

type fetchError struct{ cause error }

func (e fetchError) Error() string { return e.cause.Error() }
func (e fetchError) Unwrap() error { return e.cause }

type unreportedError struct{ cause error }

func (e unreportedError) Error() string { return e.cause.Error() }
func (e unreportedError) Unwrap() error { return e.cause }

func endsStep(err error) bool {
	if errors.Is(err, errPersistSource) {
		return true
	}
	var fetch fetchError
	if errors.As(err, &fetch) {
		return false
	}
	var unreported unreportedError
	if errors.As(err, &unreported) {
		return false
	}
	var store storageError
	if errors.As(err, &store) {
		return errors.Is(err, context.Canceled)
	}
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

func skippableStoreError(err error) bool {
	return errors.Is(err, app.ErrConflict) || errors.Is(err, app.ErrNotFound)
}

type Deps struct {
	Sources       app.SourceStore
	Jobs          app.JobStore
	Matches       app.MatchStore
	Outbox        app.OutboxStore
	Events        app.EventStore
	Providers     map[sources.Provider]app.Provider
	Clock         app.Clock
	Jitter        func() float64
	ReportJobURLs func(sourceID string, job jobs.Job)
}

type Config struct {
	Policy          scheduling.Policy
	Lexicon         normalize.Lexicon
	Matching        matching.Config
	NotifyThreshold int
	UserIDs         []string
	SourceBudget    time.Duration
	FetchBudget     time.Duration
	MaxSources      int
}

type Result struct {
	Skipped            int64
	UnreportedFailures int64
}

type Step struct {
	deps       Deps
	cfg        Config
	skipped    atomic.Int64
	unreported atomic.Int64
}

func New(deps Deps, cfg Config) *Step {
	if cfg.FetchBudget == 0 {
		cfg.FetchBudget = defaultFetchBudget
	}
	deps.Providers = maps.Clone(deps.Providers)
	cfg.UserIDs = slices.Clone(cfg.UserIDs)
	cfg.Policy.Base = maps.Clone(cfg.Policy.Base)
	cfg.Matching.HardDimensions = slices.Clone(cfg.Matching.HardDimensions)
	return &Step{deps: deps, cfg: cfg}
}

func (s *Step) Name() string { return "discovery" }

func (s *Step) Control() bool { return false }

func (s *Step) Result() Result {
	return Result{Skipped: s.skipped.Load(), UnreportedFailures: s.unreported.Load()}
}

func (s *Step) Run(ctx context.Context, run *tick.Run) error {
	s.skipped.Store(0)
	s.unreported.Store(0)
	mode := scheduling.Mode(run.Mode)
	all, err := s.listSources(ctx)
	if err != nil {
		return err
	}
	now := s.deps.Clock.Now()
	selected := scheduling.Select(s.cfg.Policy, all, mode, now, scheduling.Budget{MaxFetches: s.cfg.MaxSources})
	for _, src := range selected {
		if err := ctx.Err(); err != nil {
			return err
		}
		if run.Remaining() < s.cfg.SourceBudget {
			break
		}
		if err := s.process(ctx, run, src, mode); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if endsStep(err) {
				return err
			}
			if failErr := s.fail(ctx, src, mode, s.deps.Clock.Now(), err); failErr != nil {
				if endsStep(failErr) {
					return failErr
				}
				s.unreported.Add(1)
			}
		}
	}
	return nil
}

func (s *Step) process(ctx context.Context, run *tick.Run, src sources.Source, mode scheduling.Mode) error {
	now := s.deps.Clock.Now()
	provider, ok := s.deps.Providers[src.Provider]
	if !ok {
		return fmt.Errorf("provider %q is not registered", src.Provider)
	}
	cache := src.Cache
	if src.SyncPending {
		cache = sources.CacheState{}
	}
	fetchCtx, cancel := s.fetchContext(ctx, run)
	postings, next, notModified, stats, err := provider.Fetch(fetchCtx, src, cache)
	cancel()
	run.Counters.Add(tick.Counters{Requests: stats.Requests, BytesIn: stats.BytesIn, BytesOut: stats.BytesOut})
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fetchError{cause: err}
	}
	if notModified {
		updated := scheduling.OnSuccess(s.cfg.Policy, src, now, -1)
		updated = s.schedule(updated, mode, now)
		_, err := s.persistSource(ctx, updated, src.Version)
		return err
	}
	if err := s.sync(ctx, run, src, mode, now, postings, next); err != nil {
		return storageError{cause: err}
	}
	return nil
}

func (s *Step) fetchContext(ctx context.Context, run *tick.Run) (context.Context, context.CancelFunc) {
	budget := s.cfg.FetchBudget
	if remaining := run.Remaining(); remaining > 0 {
		available := remaining - failureMargin
		if available <= 0 {
			available = remaining
		}
		if budget <= 0 || available < budget {
			budget = available
		}
	}
	if budget <= 0 {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, budget)
}

type syncState struct {
	src             sources.Source
	members         map[string]sources.Membership
	present         map[string]bool
	skippedMembers  map[string]bool
	previous        map[string]jobs.Job
	loadedPending   bool
	started         bool
	users           []matchContext
	loaded          bool
	processed       int64
	skipped         int64
	conflictSkipped bool
	notifyWorthy    int
}

func (st *syncState) skipConflict(externalID string) {
	st.skipped++
	st.conflictSkipped = true
	st.skippedMembers[externalID] = true
}

func (st *syncState) loadUsers(ctx context.Context, s *Step) ([]matchContext, error) {
	if st.loaded {
		return st.users, nil
	}
	users, err := s.matchContexts(ctx)
	if err != nil {
		return nil, err
	}
	st.users, st.loaded = users, true
	return users, nil
}

func (s *Step) sync(ctx context.Context, run *tick.Run, src sources.Source, mode scheduling.Mode, now time.Time, postings []jobs.Posting, next sources.CacheState) error {
	members, err := s.listMemberships(ctx, src.SourceID)
	if err != nil {
		return err
	}
	st := &syncState{
		src:            src,
		members:        make(map[string]sources.Membership, len(members)),
		present:        make(map[string]bool, len(postings)),
		skippedMembers: make(map[string]bool),
		previous:       make(map[string]jobs.Job),
		loadedPending:  src.SyncPending,
	}
	for _, m := range members {
		st.members[m.ExternalID] = m
	}
	for _, posting := range postings {
		st.present[posting.ExternalID] = true
	}
	for _, m := range members {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !m.PendingMatch || st.present[m.ExternalID] {
			continue
		}
		if err := s.resume(ctx, st, m, now); err != nil {
			if !errors.Is(err, errSkipJob) {
				return err
			}
			st.conflictSkipped = true
			st.skippedMembers[m.ExternalID] = true
		}
	}
	for _, posting := range postings {
		if err := ctx.Err(); err != nil {
			return err
		}
		job, err := normalize.Job(s.cfg.Lexicon, src, posting, now)
		if err != nil {
			st.skipped++
			if member, ok := st.members[posting.ExternalID]; ok && member.PendingMatch {
				if err := s.resume(ctx, st, member, now); err != nil {
					if !errors.Is(err, errSkipJob) {
						return err
					}
					st.conflictSkipped = true
					st.skippedMembers[posting.ExternalID] = true
				}
			}
			continue
		}
		st.processed++
		if err := s.applyPosting(ctx, st, job, now); err != nil {
			return err
		}
	}
	run.Counters.Add(tick.Counters{Items: st.processed})
	s.skipped.Add(st.skipped)
	if err := s.closeAbsent(ctx, st, members, now); err != nil {
		return err
	}
	pending := st.conflictSkipped
	for _, m := range st.members {
		if m.PendingMatch {
			pending = true
			break
		}
	}
	if pending {
		updated := scheduling.OnFailure(s.cfg.Policy, st.src, now, 0)
		updated.SyncPending = true
		updated = s.schedule(updated, mode, now)
		_, err := s.persistSource(ctx, updated, st.src.Version)
		return err
	}
	updated := scheduling.OnSuccess(s.cfg.Policy, st.src, now, st.notifyWorthy)
	updated.BaselineComplete = true
	updated.SyncPending = false
	updated.Cache = next
	updated = s.schedule(updated, mode, now)
	_, err = s.persistSource(ctx, updated, st.src.Version)
	return err
}

func (s *Step) beginSync(ctx context.Context, st *syncState) error {
	if st.started {
		return nil
	}
	pending := st.src
	pending.SyncPending = true
	version, err := s.persistSource(ctx, pending, st.src.Version)
	if err != nil {
		return err
	}
	st.src.Version = version
	st.started = true
	return nil
}

func (s *Step) applyPosting(ctx context.Context, st *syncState, job jobs.Job, now time.Time) error {
	member, known := st.members[job.ExternalID]
	if known && member.State == "active" && member.ContentHash == job.ContentHash {
		if !member.PendingMatch {
			if st.loadedPending {
				return s.reactivateUnchanged(ctx, st, member, now)
			}
			return nil
		}
		if err := s.resume(ctx, st, member, now); err != nil {
			if errors.Is(err, errSkipJob) {
				st.skipConflict(job.ExternalID)
				return nil
			}
			return err
		}
		return nil
	}
	kind, stored, err := s.applyJob(ctx, st, job, now)
	if err != nil {
		if errors.Is(err, errSkipJob) {
			st.skipConflict(job.ExternalID)
			return nil
		}
		return err
	}
	member = st.members[job.ExternalID]
	switch kind {
	case dedup.Unchanged, dedup.Alias, dedup.Duplicate:
		return s.clearPending(ctx, st, member)
	}
	event := events.JobDiscovered
	if kind == dedup.Updated {
		event = events.JobUpdated
	}
	if err := s.decide(ctx, st, stored, member, member.Silent, event, now); err != nil {
		if errors.Is(err, errSkipJob) {
			st.skipConflict(job.ExternalID)
			return nil
		}
		return err
	}
	return nil
}

func (s *Step) reactivateUnchanged(ctx context.Context, st *syncState, member sources.Membership, now time.Time) error {
	job, changed, err := s.reactivateJob(ctx, member.JobID, now)
	if err != nil || !changed {
		return err
	}
	return s.appendReactivation(ctx, st, job, now)
}

func (s *Step) appendReactivation(ctx context.Context, st *syncState, job jobs.Job, now time.Time) error {
	previous := job
	previous.Status = jobs.Expired
	payload, ok := events.JobUpdatedPayload(previous, job, st.src.SourceID)
	return s.appendJobEvent(ctx, events.JobUpdated, job, st.src, now, payload, ok)
}

func (s *Step) appendChange(ctx context.Context, st *syncState, kind events.Type, job jobs.Job, now time.Time) error {
	if kind != events.JobUpdated {
		payload, ok := events.JobDiscoveredPayload(job, st.src.SourceID)
		return s.appendJobEvent(ctx, kind, job, st.src, now, payload, ok)
	}
	var payload map[string]any
	previous, ok := st.previous[job.JobID]
	if ok {
		payload, ok = events.JobUpdatedPayload(previous, job, st.src.SourceID)
	}
	return s.appendJobEvent(ctx, kind, job, st.src, now, payload, ok)
}

func (s *Step) resume(ctx context.Context, st *syncState, member sources.Membership, now time.Time) error {
	job, err := s.deps.Jobs.GetJob(ctx, member.JobID)
	if errors.Is(err, app.ErrNotFound) {
		st.skippedMembers[member.ExternalID] = true
		return s.clearPending(ctx, st, member)
	}
	if err != nil {
		return fmt.Errorf("reload pending job: %w", err)
	}
	event := events.JobDiscovered
	if job.Version > 1 {
		event = events.JobUpdated
	}
	return s.decide(ctx, st, job, member, member.Silent, event, now)
}

func (s *Step) decide(ctx context.Context, st *syncState, job jobs.Job, member sources.Membership, silent bool, event events.Type, now time.Time) error {
	users, err := st.loadUsers(ctx, s)
	if err != nil {
		return err
	}
	worthy, err := s.matchJob(ctx, users, job, now, silent)
	if err != nil {
		return err
	}
	if worthy {
		st.notifyWorthy++
	}
	if event != "" && (!silent || event == events.JobUpdated) {
		if err := s.appendChange(ctx, st, event, job, now); err != nil {
			return err
		}
	}
	return s.clearPending(ctx, st, member)
}

func (s *Step) clearPending(ctx context.Context, st *syncState, member sources.Membership) error {
	if !member.PendingMatch {
		return nil
	}
	cleared := member
	cleared.PendingMatch = false
	if err := s.deps.Jobs.PutMembership(ctx, cleared, member.Version); err != nil {
		return fmt.Errorf("clear pending match: %w", err)
	}
	cleared.Version = member.Version + 1
	st.members[member.ExternalID] = cleared
	return nil
}

func (s *Step) applyJob(ctx context.Context, st *syncState, job jobs.Job, now time.Time) (dedup.Kind, jobs.Job, error) {
	member, known := st.members[job.ExternalID]
	if known && member.State != "active" {
		return s.reopen(ctx, st, member, job, now)
	}
	knownList, err := s.knownJobs(ctx, job, st.members)
	if err != nil {
		return "", job, err
	}
	outcome := dedup.Classify(job, knownList, now)
	switch outcome.Kind {
	case dedup.Unchanged:
		return dedup.Unchanged, job, nil
	case dedup.Alias, dedup.Duplicate:
		if err := s.beginSync(ctx, st); err != nil {
			return "", job, err
		}
		if known && member.JobID != outcome.Of {
			if err := s.expireJob(ctx, st, member.JobID, member, reasonReplaced, now); err != nil {
				return "", job, err
			}
		}
		m := sources.Membership{
			SourceID:     st.src.SourceID,
			ExternalID:   job.ExternalID,
			JobID:        outcome.Of,
			ContentHash:  job.ContentHash,
			State:        "active",
			AliasOf:      &outcome.Of,
			PendingMatch: false,
			Silent:       !st.src.BaselineComplete,
			Version:      member.Version,
		}
		if err := s.deps.Jobs.PutMembership(ctx, m, member.Version); err != nil {
			return "", job, fmt.Errorf("alias membership: %w", err)
		}
		m.Version = member.Version + 1
		st.members[job.ExternalID] = m
		return outcome.Kind, job, nil
	case dedup.Updated:
		return s.updateJob(ctx, st, member, outcome.Of, job, now)
	default:
		if outcome.Kind == dedup.Repost {
			job.RepostOf = &outcome.Of
		}
		if outcome.PossibleDuplicateOf != "" {
			job.PossibleDuplicateOf = &outcome.PossibleDuplicateOf
		}
		if err := s.beginSync(ctx, st); err != nil {
			return "", job, err
		}
		if known && member.JobID != job.JobID {
			if err := s.expireJob(ctx, st, member.JobID, member, reasonReplaced, now); err != nil {
				return "", job, err
			}
		}
		m := sources.Membership{
			SourceID:     st.src.SourceID,
			ExternalID:   job.ExternalID,
			JobID:        job.JobID,
			ContentHash:  job.ContentHash,
			State:        "active",
			PendingMatch: true,
			Silent:       !st.src.BaselineComplete,
			Version:      member.Version,
		}
		if err := s.applyDelta(ctx, st, app.JobDelta{Member: m, Job: job, Add: dedupKeys(job)}); err != nil {
			return "", job, err
		}
		if s.deps.ReportJobURLs != nil {
			s.deps.ReportJobURLs(st.src.SourceID, job)
		}
		m.Version = member.Version + 1
		st.members[job.ExternalID] = m
		return outcome.Kind, job, nil
	}
}

func (s *Step) updateJob(ctx context.Context, st *syncState, member sources.Membership, jobID string, job jobs.Job, now time.Time) (dedup.Kind, jobs.Job, error) {
	if err := s.beginSync(ctx, st); err != nil {
		return "", job, err
	}
	oldJob, err := s.deps.Jobs.GetJob(ctx, jobID)
	if err != nil {
		return "", job, fmt.Errorf("reload changed job: %w", err)
	}
	job.Version = oldJob.Version
	job.FirstObservedAt = oldJob.FirstObservedAt
	job.LastObservedAt = now
	job.LastUpdatedAt = now
	if member.JobID != job.JobID {
		if err := s.expireJob(ctx, st, member.JobID, member, reasonReplaced, now); err != nil {
			return "", job, err
		}
	}
	add, remove := diffKeys(dedupKeys(oldJob), dedupKeys(job))
	st.previous[job.JobID] = oldJob
	m := sources.Membership{
		SourceID:     st.src.SourceID,
		ExternalID:   job.ExternalID,
		JobID:        job.JobID,
		ContentHash:  job.ContentHash,
		State:        "active",
		PendingMatch: true,
		Silent:       !st.src.BaselineComplete,
		Version:      member.Version,
	}
	if err := s.applyDelta(ctx, st, app.JobDelta{Member: m, Job: job, Add: add, Remove: remove}); err != nil {
		return "", job, err
	}
	m.Version = member.Version + 1
	st.members[job.ExternalID] = m
	return dedup.Updated, job, nil
}

func (s *Step) reopen(ctx context.Context, st *syncState, member sources.Membership, job jobs.Job, now time.Time) (dedup.Kind, jobs.Job, error) {
	if err := s.beginSync(ctx, st); err != nil {
		return "", job, err
	}
	silent := member.Silent
	if member.JobID != job.JobID {
		reactivated, _, err := s.reactivateJob(ctx, member.JobID, now)
		if err != nil {
			return "", job, err
		}
		if reactivated.JobID != "" {
			if err := s.appendReactivation(ctx, st, reactivated, now); err != nil {
				return "", job, err
			}
		}
		m := sources.Membership{
			SourceID:     st.src.SourceID,
			ExternalID:   job.ExternalID,
			JobID:        member.JobID,
			ContentHash:  job.ContentHash,
			State:        "active",
			AliasOf:      member.AliasOf,
			PendingMatch: false,
			Silent:       silent,
			Version:      member.Version,
		}
		if err := s.deps.Jobs.PutMembership(ctx, m, member.Version); err != nil {
			return "", job, fmt.Errorf("reopen alias membership: %w", err)
		}
		m.Version = member.Version + 1
		st.members[job.ExternalID] = m
		return dedup.Alias, job, nil
	}
	oldJob, err := s.deps.Jobs.GetJob(ctx, member.JobID)
	if err != nil && !errors.Is(err, app.ErrNotFound) {
		return "", job, fmt.Errorf("reload reopened job: %w", err)
	}
	add, remove := dedupKeys(job), []jobs.DedupKey(nil)
	if err == nil {
		job.Version = oldJob.Version
		job.FirstObservedAt = oldJob.FirstObservedAt
		job.RepostOf, job.PossibleDuplicateOf = oldJob.RepostOf, oldJob.PossibleDuplicateOf
		add, remove = diffKeys(dedupKeys(oldJob), dedupKeys(job))
		st.previous[job.JobID] = oldJob
	}
	job.LastObservedAt, job.LastUpdatedAt = now, now
	job.Status, job.ExpiredAt = jobs.Active, nil
	m := sources.Membership{
		SourceID:     st.src.SourceID,
		ExternalID:   job.ExternalID,
		JobID:        job.JobID,
		ContentHash:  job.ContentHash,
		State:        "active",
		PendingMatch: true,
		Silent:       silent,
		Version:      member.Version,
	}
	if err := s.applyDelta(ctx, st, app.JobDelta{Member: m, Job: job, Add: add, Remove: remove}); err != nil {
		return "", job, err
	}
	m.Version = member.Version + 1
	st.members[job.ExternalID] = m
	return dedup.Updated, job, nil
}

func (s *Step) reactivateJob(ctx context.Context, jobID string, now time.Time) (jobs.Job, bool, error) {
	job, err := s.deps.Jobs.GetJob(ctx, jobID)
	if errors.Is(err, app.ErrNotFound) {
		return jobs.Job{}, false, nil
	}
	if err != nil {
		return jobs.Job{}, false, fmt.Errorf("reload reopened job: %w", err)
	}
	if job.Status == jobs.Active {
		return job, false, nil
	}
	job.Status, job.ExpiredAt, job.LastObservedAt, job.LastUpdatedAt = jobs.Active, nil, now, now
	if err := s.deps.Jobs.PutJob(ctx, job, job.Version); err != nil {
		return jobs.Job{}, false, fmt.Errorf("reopen job: %w", err)
	}
	return job, true, nil
}

func (s *Step) knownJobs(ctx context.Context, job jobs.Job, memberByExternal map[string]sources.Membership) ([]dedup.Known, error) {
	seen := make(map[string]bool)
	var known []dedup.Known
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
	if m, ok := memberByExternal[job.ExternalID]; ok {
		if err := add(m.JobID); err != nil {
			return nil, err
		}
	}
	keys := dedup.KeysOf(job)
	for _, key := range []struct{ kind, hash string }{{"U", keys.URLKey}, {"K", keys.IdentityKey}} {
		if key.hash == "" {
			continue
		}
		page, err := s.deps.Jobs.ListDedup(ctx, key.kind, key.hash, pageSize, "")
		if err != nil {
			return nil, fmt.Errorf("list dedup: %w", err)
		}
		for _, k := range page.Items {
			if err := add(k.JobID); err != nil {
				return nil, err
			}
		}
	}
	return known, nil
}

type matchContext struct {
	userID  string
	chatID  string
	enabled bool
	profile candidates.CandidateProfile
	prefs   candidates.UserPreferences
}

func (s *Step) matchContexts(ctx context.Context) ([]matchContext, error) {
	var out []matchContext
	for _, id := range s.cfg.UserIDs {
		user, err := s.deps.Matches.GetUser(ctx, id)
		if errors.Is(err, app.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("load user: %w", err)
		}
		profile, err := s.deps.Matches.GetProfile(ctx, id)
		if errors.Is(err, app.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("load profile: %w", err)
		}
		prefs, err := s.deps.Matches.GetPreferences(ctx, id)
		if errors.Is(err, app.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("load preferences: %w", err)
		}
		chatID := user.TelegramUserID
		if user.ChatID != nil {
			chatID = *user.ChatID
		}
		out = append(out, matchContext{userID: id, chatID: chatID, enabled: user.Enabled, profile: profile, prefs: prefs})
	}
	return out, nil
}

func (s *Step) matchJob(ctx context.Context, users []matchContext, job jobs.Job, now time.Time, silent bool) (bool, error) {
	worthy := false
	for _, u := range users {
		result := matching.Evaluate(s.cfg.Matching, u.profile, u.prefs, job)
		notify := !result.Rejected && result.Score >= s.cfg.NotifyThreshold
		if notify {
			worthy = true
		}
		match, err := s.deps.Matches.GetMatchByJob(ctx, u.userID, job.JobID)
		existed := err == nil
		if err != nil && !errors.Is(err, app.ErrNotFound) {
			return false, fmt.Errorf("load match: %w", err)
		}
		updated := candidates.JobMatch{
			UserID:             u.userID,
			JobID:              job.JobID,
			MatchedAt:          now,
			JobHash:            job.ContentHash,
			ProfileVersion:     u.profile.Version,
			PreferencesVersion: u.prefs.Version,
			Verdicts:           verdictsOf(result),
			Score:              float64(result.Score),
			Rejected:           result.Rejected,
			Explanation:        strings.Join(result.Explanation, "\n"),
			MatchedSkills:      result.MatchedSkills,
			MissingSkills:      result.MissingSkills,
		}
		if existed {
			updated.MatchedAt = match.MatchedAt
			updated.IntentID = match.IntentID
			updated.Notification = match.Notification
		}
		if err := s.deps.Matches.PutMatch(ctx, updated, match.Version); err != nil {
			return false, fmt.Errorf("store match: %w", err)
		}
		version := match.Version + 1
		if !existed {
			version = 1
		}
		intended := HasIntent(updated)
		if notify && !silent && u.enabled && u.prefs.AlertsEnabled && updated.IntentID == nil {
			if err := s.enqueue(ctx, u, job, updated, version, now); err != nil {
				return false, err
			}
			intended = true
		}
		if !silent && (!existed || match.JobHash == job.ContentHash || ResultChanged(match, updated)) {
			if err := s.appendMatched(ctx, updated, job.SourceID, intended, now); err != nil {
				return false, err
			}
		}
	}
	return worthy, nil
}

func Intent(userID, chatID string, job jobs.Job, match candidates.JobMatch, now time.Time) (candidates.NotificationOutbox, candidates.Notification, error) {
	id := outboxID(userID, job.JobID)
	payload, err := json.Marshal(map[string]any{
		"job_id":  job.JobID,
		"title":   deref(job.Title),
		"company": job.CompanyName,
		"url":     deref(job.CanonicalURL),
		"score":   match.Score,
	})
	if err != nil {
		return candidates.NotificationOutbox{}, candidates.Notification{}, fmt.Errorf("encode notification: %w", err)
	}
	expires := now.Add(30 * 24 * time.Hour)
	notice := candidates.Notification{
		ID: id, UserID: userID, JobID: job.JobID, ChatID: chatID,
		CreatedAt: now, Status: "pending", ExpiresAt: expires,
	}
	item := candidates.NotificationOutbox{
		ID: id, UserID: userID, JobID: job.JobID, MatchKey: app.MatchKey(match),
		DueAt: now, DispatchState: "pending", Payload: string(payload), ExpiresAt: expires,
	}
	return item, notice, nil
}

func (s *Step) enqueue(ctx context.Context, u matchContext, job jobs.Job, match candidates.JobMatch, matchVersion int64, now time.Time) error {
	item, notice, err := Intent(u.userID, u.chatID, job, match, now)
	if err != nil {
		return err
	}
	err = s.deps.Outbox.Enqueue(ctx, item, notice, matchVersion)
	if errors.Is(err, app.ErrConflict) {
		current, reloadErr := s.deps.Matches.GetMatchByJob(ctx, u.userID, job.JobID)
		if reloadErr != nil {
			return fmt.Errorf("reload match for intent: %w", reloadErr)
		}
		if current.IntentID != nil {
			return nil
		}
		err = s.deps.Outbox.Enqueue(ctx, item, notice, current.Version)
		if errors.Is(err, app.ErrConflict) {
			current, reloadErr = s.deps.Matches.GetMatchByJob(ctx, u.userID, job.JobID)
			if reloadErr != nil {
				return fmt.Errorf("reload match for intent: %w", reloadErr)
			}
			if current.IntentID != nil {
				return nil
			}
			return errSkipJob
		}
	}
	if err != nil && !errors.Is(err, app.ErrConflict) {
		return fmt.Errorf("enqueue notification: %w", err)
	}
	return nil
}

func (s *Step) closeAbsent(ctx context.Context, st *syncState, members []sources.Membership, now time.Time) error {
	for _, original := range members {
		m := st.members[original.ExternalID]
		if st.present[m.ExternalID] || st.skippedMembers[m.ExternalID] || m.State != "active" {
			continue
		}
		if err := s.beginSync(ctx, st); err != nil {
			return err
		}
		if err := s.expireJob(ctx, st, m.JobID, m, reasonAbsent, now); err != nil {
			return err
		}
		closed := m
		closed.State = "expired"
		closed.EndedAt = &now
		if err := s.deps.Jobs.PutMembership(ctx, closed, m.Version); err != nil {
			return fmt.Errorf("close membership: %w", err)
		}
		closed.Version = m.Version + 1
		st.members[m.ExternalID] = closed
	}
	return nil
}

func (s *Step) expireJob(ctx context.Context, st *syncState, jobID string, exclude sources.Membership, reason string, now time.Time) error {
	open, err := s.otherActiveMemberExists(ctx, jobID, exclude)
	if err != nil {
		return err
	}
	if open {
		return nil
	}
	job, err := s.deps.Jobs.GetJob(ctx, jobID)
	if errors.Is(err, app.ErrNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("load closing job: %w", err)
	}
	if job.Status == jobs.Active {
		job.Status = jobs.Expired
		job.ExpiredAt = &now
		if err := s.deps.Jobs.PutJob(ctx, job, job.Version); err != nil {
			return fmt.Errorf("close job: %w", err)
		}
	}
	if st.src.BaselineComplete {
		payload, ok := events.JobExpiredPayload(job, st.src.SourceID, reason)
		return s.appendJobEvent(ctx, events.JobExpired, job, st.src, now, payload, ok)
	}
	return nil
}

func (s *Step) otherActiveMemberExists(ctx context.Context, jobID string, exclude sources.Membership) (bool, error) {
	cursor := ""
	for {
		page, err := s.deps.Jobs.ListJobMemberships(ctx, jobID, pageSize, cursor)
		if err != nil {
			return false, fmt.Errorf("list job memberships: %w", err)
		}
		for _, m := range page.Items {
			if m.SourceID == exclude.SourceID && m.ExternalID == exclude.ExternalID {
				continue
			}
			if m.State == "active" {
				return true, nil
			}
		}
		if page.Cursor == "" {
			return false, nil
		}
		cursor = page.Cursor
	}
}

func (s *Step) fail(ctx context.Context, src sources.Source, mode scheduling.Mode, now time.Time, cause error) error {
	if current, err := s.deps.Sources.GetSource(ctx, src.SourceID); err == nil {
		src = current
	}
	updated := scheduling.OnFailure(s.cfg.Policy, src, now, fetcherr.RetryAfter(cause))
	updated = s.schedule(updated, mode, now)
	if _, err := s.persistSource(ctx, updated, src.Version); err != nil {
		return err
	}
	payload, err := json.Marshal(s.failurePayload(updated, mode, cause))
	if err != nil {
		return unreportedError{cause: fmt.Errorf("encode source failure: %w", err)}
	}
	key := "source.failed/" + src.SourceID + "/" + now.UTC().Format("20060102150405.000000000")
	if err := s.appendEvent(ctx, events.SourceFailed, key, src.SourceID, now, payload); err != nil {
		return unreportedError{cause: err}
	}
	return nil
}

func (s *Step) failurePayload(src sources.Source, mode scheduling.Mode, cause error) map[string]any {
	kind := string(fetcherr.KindOf(cause))
	var store storageError
	switch {
	case errors.As(cause, &store):
		kind = "storage"
	case kind == "":
		kind = "unknown"
	}
	var status any
	var response httpfetch.Error
	if errors.As(cause, &response) && response.Status != 0 {
		status = response.Status
	}
	interval, _ := scheduling.Interval(s.cfg.Policy, src, mode)
	return map[string]any{
		"source_id": src.SourceID, "provider": string(src.Provider), "failure_kind": kind, "http_status": status,
		"failure_count": src.FailureCount, "state": string(src.State), "polling_interval_seconds": int64(interval / time.Second),
	}
}

func (s *Step) schedule(src sources.Source, mode scheduling.Mode, now time.Time) sources.Source {
	next := scheduling.Next(s.cfg.Policy, src, mode, now, s.deps.Jitter)
	if src.CooldownUntil != nil && src.CooldownUntil.After(next) {
		next = *src.CooldownUntil
	}
	if !next.IsZero() {
		src.NextScheduledAt = &next
	}
	return src
}

func (s *Step) persistSource(ctx context.Context, src sources.Source, expected int64) (int64, error) {
	err := s.deps.Sources.PutSource(ctx, src, expected)
	if errors.Is(err, app.ErrConflict) {
		current, reloadErr := s.deps.Sources.GetSource(ctx, src.SourceID)
		if reloadErr != nil {
			return 0, fmt.Errorf("%w %s: %w", errPersistSource, src.SourceID, reloadErr)
		}
		expected = current.Version
		err = s.deps.Sources.PutSource(ctx, src, expected)
	}
	if err != nil {
		return 0, fmt.Errorf("%w %s: %w", errPersistSource, src.SourceID, err)
	}
	return expected + 1, nil
}

func (s *Step) applyDelta(ctx context.Context, st *syncState, delta app.JobDelta) error {
	err := s.deps.Jobs.ApplyDelta(ctx, delta)
	if !errors.Is(err, app.ErrConflict) {
		return err
	}
	job, jobErr := s.deps.Jobs.GetJob(ctx, delta.Job.JobID)
	member, known := st.members[delta.Member.ExternalID]
	if jobErr != nil {
		if !skippableStoreError(jobErr) {
			return fmt.Errorf("reload conflicted job: %w", jobErr)
		}
		return fmt.Errorf("%w: %w", errSkipJob, jobErr)
	}
	if !known {
		return fmt.Errorf("%w: %w", errSkipJob, err)
	}
	delta.Job.Version = job.Version
	delta.Member.Version = member.Version
	if err := s.deps.Jobs.ApplyDelta(ctx, delta); err != nil {
		if !skippableStoreError(err) {
			return err
		}
		return fmt.Errorf("%w: %w", errSkipJob, err)
	}
	return nil
}

func (s *Step) appendJobEvent(ctx context.Context, kind events.Type, job jobs.Job, src sources.Source, now time.Time, body map[string]any, complete bool) error {
	if !complete {
		return nil
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("encode job event: %w", err)
	}
	key := string(kind) + "/" + job.JobID + "/" + job.ContentHash
	return s.appendEvent(ctx, kind, key, src.SourceID, now, payload)
}

func (s *Step) appendEvent(ctx context.Context, kind events.Type, key, correlation string, now time.Time, payload json.RawMessage) error {
	id := events.NewID(now, key)
	envelope, err := events.NewEnvelope(events.Envelope{
		ID: id, Type: kind, SchemaVersion: 1, OccurredAt: now,
		CorrelationID: correlation, IdempotencyKey: key, Payload: payload,
	})
	if err != nil {
		return fmt.Errorf("build %s event: %w", kind, err)
	}
	if err := s.deps.Events.AppendEvent(ctx, envelope); err != nil && !errors.Is(err, app.ErrConflict) {
		return fmt.Errorf("append %s event: %w", kind, err)
	}
	return nil
}

func (s *Step) listSources(ctx context.Context) ([]sources.Source, error) {
	var all []sources.Source
	cursor := ""
	for {
		page, err := s.deps.Sources.ListSources(ctx, pageSize, cursor)
		if err != nil {
			return nil, fmt.Errorf("list sources: %w", err)
		}
		all = append(all, page.Items...)
		if page.Cursor == "" {
			return all, nil
		}
		cursor = page.Cursor
	}
}

func (s *Step) listMemberships(ctx context.Context, sourceID string) ([]sources.Membership, error) {
	var all []sources.Membership
	cursor := ""
	for {
		page, err := s.deps.Jobs.ListMemberships(ctx, sourceID, pageSize, cursor)
		if err != nil {
			return nil, fmt.Errorf("list memberships: %w", err)
		}
		all = append(all, page.Items...)
		if page.Cursor == "" {
			return all, nil
		}
		cursor = page.Cursor
	}
}

func knownOf(j jobs.Job) dedup.Known {
	k := dedup.Known{
		JobID:           j.JobID,
		SourceID:        j.SourceID,
		ExternalID:      j.ExternalID,
		Keys:            dedup.KeysOf(j),
		ContentHash:     j.ContentHash,
		Status:          j.Status,
		CompanyID:       j.CompanyID,
		FirstObservedAt: j.FirstObservedAt,
		ExpiredAt:       j.ExpiredAt,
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

func verdictsOf(result matching.Result) map[string]candidates.Verdict {
	out := make(map[string]candidates.Verdict, len(result.Dimensions))
	for _, d := range result.Dimensions {
		out[string(d.Dimension)] = candidates.Verdict{Result: d.Verdict, Score: d.Score, Evidence: &d.Reason}
	}
	return out
}

func outboxID(userID, jobID string) string {
	sum := sha256.Sum256([]byte(userID + "\x00" + jobID))
	return hex.EncodeToString(sum[:16])
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
