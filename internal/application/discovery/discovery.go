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
	"github.com/univers42/jobRadar42/internal/infrastructure/providers/fetcherr"
)

const pageSize = 100

type Deps struct {
	Sources   app.SourceStore
	Jobs      app.JobStore
	Matches   app.MatchStore
	Outbox    app.OutboxStore
	Events    app.EventStore
	Providers map[sources.Provider]app.Provider
	Clock     app.Clock
	Jitter    func() float64
}

type Config struct {
	Policy          scheduling.Policy
	Lexicon         normalize.Lexicon
	Matching        matching.Config
	NotifyThreshold int
	UserIDs         []string
	SourceBudget    time.Duration
	MaxSources      int
}

type Step struct {
	deps Deps
	cfg  Config
}

func New(deps Deps, cfg Config) *Step {
	deps.Providers = maps.Clone(deps.Providers)
	cfg.UserIDs = slices.Clone(cfg.UserIDs)
	cfg.Policy.Base = maps.Clone(cfg.Policy.Base)
	cfg.Matching.HardDimensions = slices.Clone(cfg.Matching.HardDimensions)
	return &Step{deps: deps, cfg: cfg}
}

func (s *Step) Name() string { return "discovery" }

func (s *Step) Control() bool { return false }

func (s *Step) Run(ctx context.Context, run *tick.Run) error {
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
			return err
		}
	}
	return nil
}

func (s *Step) process(ctx context.Context, run *tick.Run, src sources.Source, mode scheduling.Mode) error {
	now := s.deps.Clock.Now()
	provider, ok := s.deps.Providers[src.Provider]
	if !ok {
		return s.fail(ctx, src, mode, now, fmt.Errorf("provider %q is not registered", src.Provider))
	}
	postings, next, notModified, stats, err := provider.Fetch(ctx, src, src.Cache)
	run.Counters.Add(tick.Counters{Requests: stats.Requests, BytesIn: stats.BytesIn, BytesOut: stats.BytesOut})
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return s.fail(ctx, src, mode, now, err)
	}
	if notModified {
		updated := scheduling.OnSuccess(s.cfg.Policy, src, now, -1)
		updated = s.schedule(updated, mode, now)
		return s.persistSource(ctx, updated, src.Version)
	}
	return s.sync(ctx, run, src, mode, now, postings, next)
}

func (s *Step) sync(ctx context.Context, run *tick.Run, src sources.Source, mode scheduling.Mode, now time.Time, postings []jobs.Posting, next sources.CacheState) error {
	members, err := s.listMemberships(ctx, src.SourceID)
	if err != nil {
		return err
	}
	memberByExternal := make(map[string]sources.Membership, len(members))
	for _, m := range members {
		memberByExternal[m.ExternalID] = m
	}
	users, err := s.matchContexts(ctx)
	if err != nil {
		return err
	}
	silent := !src.BaselineComplete
	present := make(map[string]bool, len(postings))
	notifyWorthy, processed := 0, 0
	for _, posting := range postings {
		if err := ctx.Err(); err != nil {
			return err
		}
		present[posting.ExternalID] = true
		job, err := normalize.Job(s.cfg.Lexicon, src, posting, now)
		if err != nil {
			continue
		}
		processed++
		kind, err := s.applyJob(ctx, src, job, memberByExternal, now)
		if err != nil {
			return err
		}
		switch kind {
		case dedup.Unchanged, dedup.Alias, dedup.Duplicate:
			continue
		}
		worthy, err := s.matchJob(ctx, users, job, now, silent)
		if err != nil {
			return err
		}
		if worthy {
			notifyWorthy++
		}
		if silent {
			continue
		}
		event := events.JobDiscovered
		if kind == dedup.Updated {
			event = events.JobUpdated
		}
		if err := s.appendJobEvent(ctx, event, job, src, now); err != nil {
			return err
		}
	}
	run.Counters.Add(tick.Counters{Items: int64(processed)})
	if err := s.closeAbsent(ctx, src, members, present, now); err != nil {
		return err
	}
	updated := scheduling.OnSuccess(s.cfg.Policy, src, now, notifyWorthy)
	if !src.BaselineComplete {
		updated.BaselineComplete = true
	}
	updated.Cache = next
	updated = s.schedule(updated, mode, now)
	return s.persistSource(ctx, updated, src.Version)
}

func (s *Step) applyJob(ctx context.Context, src sources.Source, job jobs.Job, memberByExternal map[string]sources.Membership, now time.Time) (dedup.Kind, error) {
	known, err := s.knownJobs(ctx, job, memberByExternal)
	if err != nil {
		return "", err
	}
	outcome := dedup.Classify(job, known, now)
	switch outcome.Kind {
	case dedup.Unchanged:
		return dedup.Unchanged, nil
	case dedup.Alias, dedup.Duplicate:
		member := sources.Membership{
			SourceID:    src.SourceID,
			ExternalID:  job.ExternalID,
			JobID:       outcome.Of,
			ContentHash: job.ContentHash,
			State:       "active",
			AliasOf:     &outcome.Of,
		}
		if existing, ok := memberByExternal[job.ExternalID]; ok {
			member.Version = existing.Version
		}
		if err := s.deps.Jobs.PutMembership(ctx, member, member.Version); err != nil {
			return "", fmt.Errorf("alias membership: %w", err)
		}
		return outcome.Kind, nil
	case dedup.Updated:
		existing := memberByExternal[job.ExternalID]
		oldJob, err := s.deps.Jobs.GetJob(ctx, existing.JobID)
		if err != nil {
			return "", fmt.Errorf("reload changed job: %w", err)
		}
		job.FirstObservedAt = oldJob.FirstObservedAt
		job.LastObservedAt = now
		job.LastUpdatedAt = now
		add, remove := diffKeys(dedupKeys(oldJob), dedupKeys(job))
		member := sources.Membership{
			SourceID:    src.SourceID,
			ExternalID:  job.ExternalID,
			JobID:       job.JobID,
			ContentHash: job.ContentHash,
			State:       "active",
			Version:     existing.Version,
		}
		delta := app.JobDelta{Member: member, Job: job, Add: add, Remove: remove}
		if err := s.applyDelta(ctx, delta); err != nil {
			return "", err
		}
		return dedup.Updated, nil
	default:
		if outcome.Kind == dedup.Repost {
			job.RepostOf = &outcome.Of
		}
		if outcome.PossibleDuplicateOf != "" {
			job.PossibleDuplicateOf = &outcome.PossibleDuplicateOf
		}
		member := sources.Membership{
			SourceID:    src.SourceID,
			ExternalID:  job.ExternalID,
			JobID:       job.JobID,
			ContentHash: job.ContentHash,
			State:       "active",
		}
		delta := app.JobDelta{Member: member, Job: job, Add: dedupKeys(job)}
		if err := s.applyDelta(ctx, delta); err != nil {
			return "", err
		}
		return outcome.Kind, nil
	}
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
	matches map[string]candidates.JobMatch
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
		matches, err := s.matchesByJob(ctx, id)
		if err != nil {
			return nil, err
		}
		chatID := user.TelegramUserID
		if user.ChatID != nil {
			chatID = *user.ChatID
		}
		out = append(out, matchContext{userID: id, chatID: chatID, enabled: user.Enabled, profile: profile, prefs: prefs, matches: matches})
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
		match, existed := u.matches[job.JobID]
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
		if notify && !silent && u.enabled && u.prefs.AlertsEnabled && updated.IntentID == nil {
			if err := s.enqueue(ctx, u, job, updated, version, now); err != nil {
				return false, err
			}
		}
	}
	return worthy, nil
}

func (s *Step) enqueue(ctx context.Context, u matchContext, job jobs.Job, match candidates.JobMatch, matchVersion int64, now time.Time) error {
	id := outboxID(u.userID, job.JobID)
	payload, err := json.Marshal(map[string]any{
		"job_id":  job.JobID,
		"title":   deref(job.Title),
		"company": job.CompanyName,
		"url":     deref(job.CanonicalURL),
		"score":   match.Score,
	})
	if err != nil {
		return fmt.Errorf("encode notification: %w", err)
	}
	expires := now.Add(30 * 24 * time.Hour)
	notice := candidates.Notification{
		ID: id, UserID: u.userID, JobID: job.JobID, ChatID: u.chatID,
		CreatedAt: now, Status: "pending", ExpiresAt: expires,
	}
	item := candidates.NotificationOutbox{
		ID: id, UserID: u.userID, JobID: job.JobID, MatchKey: app.MatchKey(match),
		DueAt: now, DispatchState: "pending", Payload: string(payload), ExpiresAt: expires,
	}
	if err := s.deps.Outbox.Enqueue(ctx, item, notice, matchVersion); err != nil && !errors.Is(err, app.ErrConflict) {
		return fmt.Errorf("enqueue notification: %w", err)
	}
	return nil
}

func (s *Step) closeAbsent(ctx context.Context, src sources.Source, members []sources.Membership, present map[string]bool, now time.Time) error {
	for _, m := range members {
		if present[m.ExternalID] || m.State != "active" {
			continue
		}
		closed := m
		closed.State = "expired"
		closed.EndedAt = &now
		if err := s.deps.Jobs.PutMembership(ctx, closed, m.Version); err != nil {
			return fmt.Errorf("close membership: %w", err)
		}
		open, err := s.openMembershipExists(ctx, m.JobID)
		if err != nil {
			return err
		}
		if open {
			continue
		}
		job, err := s.deps.Jobs.GetJob(ctx, m.JobID)
		if errors.Is(err, app.ErrNotFound) {
			continue
		}
		if err != nil {
			return fmt.Errorf("load closing job: %w", err)
		}
		if job.Status != jobs.Active {
			continue
		}
		job.Status = jobs.Expired
		job.ExpiredAt = &now
		if err := s.deps.Jobs.PutJob(ctx, job, job.Version); err != nil {
			return fmt.Errorf("close job: %w", err)
		}
		if !src.BaselineComplete {
			continue
		}
		if err := s.appendJobEvent(ctx, events.JobExpired, job, src, now); err != nil {
			return err
		}
	}
	return nil
}

func (s *Step) openMembershipExists(ctx context.Context, jobID string) (bool, error) {
	all, err := s.listSources(ctx)
	if err != nil {
		return false, err
	}
	for _, src := range all {
		members, err := s.listMemberships(ctx, src.SourceID)
		if err != nil {
			return false, err
		}
		for _, m := range members {
			if m.JobID == jobID && m.State == "active" {
				return true, nil
			}
		}
	}
	return false, nil
}

func (s *Step) fail(ctx context.Context, src sources.Source, mode scheduling.Mode, now time.Time, cause error) error {
	updated := scheduling.OnFailure(s.cfg.Policy, src, now, fetcherr.RetryAfter(cause))
	updated = s.schedule(updated, mode, now)
	if err := s.persistSource(ctx, updated, src.Version); err != nil {
		return err
	}
	payload, err := json.Marshal(map[string]string{
		"source_id": src.SourceID,
		"kind":      string(fetcherr.KindOf(cause)),
	})
	if err != nil {
		return fmt.Errorf("encode source failure: %w", err)
	}
	key := "source.failed/" + src.SourceID + "/" + now.UTC().Format("20060102150405.000000000")
	return s.appendEvent(ctx, events.SourceFailed, key, src.SourceID, now, payload)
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

func (s *Step) persistSource(ctx context.Context, src sources.Source, expected int64) error {
	err := s.deps.Sources.PutSource(ctx, src, expected)
	if errors.Is(err, app.ErrConflict) {
		current, reloadErr := s.deps.Sources.GetSource(ctx, src.SourceID)
		if reloadErr != nil {
			return fmt.Errorf("reload source: %w", reloadErr)
		}
		err = s.deps.Sources.PutSource(ctx, src, current.Version)
	}
	if err != nil {
		return fmt.Errorf("persist source %s: %w", src.SourceID, err)
	}
	return nil
}

func (s *Step) applyDelta(ctx context.Context, delta app.JobDelta) error {
	err := s.deps.Jobs.ApplyDelta(ctx, delta)
	if !errors.Is(err, app.ErrConflict) {
		return err
	}
	job, jobErr := s.deps.Jobs.GetJob(ctx, delta.Job.JobID)
	member, memberErr := s.findMember(ctx, delta.Member.SourceID, delta.Member.ExternalID)
	if jobErr != nil || memberErr != nil {
		return nil
	}
	delta.Job.Version = job.Version
	delta.Member.Version = member.Version
	if err := s.deps.Jobs.ApplyDelta(ctx, delta); err != nil && !errors.Is(err, app.ErrConflict) {
		return err
	}
	return nil
}

func (s *Step) appendJobEvent(ctx context.Context, kind events.Type, job jobs.Job, src sources.Source, now time.Time) error {
	payload, err := json.Marshal(map[string]string{
		"job_id":       job.JobID,
		"source_id":    src.SourceID,
		"content_hash": job.ContentHash,
	})
	if err != nil {
		return fmt.Errorf("encode job event: %w", err)
	}
	key := string(kind) + "/" + job.JobID + "/" + job.ContentHash
	return s.appendEvent(ctx, kind, key, src.SourceID, now, payload)
}

func (s *Step) appendEvent(ctx context.Context, kind events.Type, key, correlation string, now time.Time, payload json.RawMessage) error {
	id := now.UTC().Format("20060102150405.000000000") + "#" + key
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

func (s *Step) matchesByJob(ctx context.Context, userID string) (map[string]candidates.JobMatch, error) {
	out := make(map[string]candidates.JobMatch)
	cursor := ""
	for {
		page, err := s.deps.Matches.ListMatches(ctx, userID, pageSize, cursor)
		if err != nil {
			return nil, fmt.Errorf("list matches: %w", err)
		}
		for _, m := range page.Items {
			out[m.JobID] = m
		}
		if page.Cursor == "" {
			return out, nil
		}
		cursor = page.Cursor
	}
}

func (s *Step) findMember(ctx context.Context, sourceID, externalID string) (sources.Membership, error) {
	cursor := ""
	for {
		page, err := s.deps.Jobs.ListMemberships(ctx, sourceID, pageSize, cursor)
		if err != nil {
			return sources.Membership{}, err
		}
		for _, m := range page.Items {
			if m.ExternalID == externalID {
				return m, nil
			}
		}
		if page.Cursor == "" {
			return sources.Membership{}, app.ErrNotFound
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
