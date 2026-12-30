package memory

import (
	"context"
	"fmt"
	"reflect"
	"time"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/domain/jobs"
	"github.com/LESdylan/automate/internal/domain/sources"
)

func cloneJob(v jobs.Job) jobs.Job {
	v.OriginalApplicationURL, v.CanonicalURL, v.Title, v.Excerpt = ptr(v.OriginalApplicationURL), ptr(v.CanonicalURL), ptr(v.Title), ptr(v.Excerpt)
	v.RequiredSkills, v.PreferredSkills = listCopy(v.RequiredSkills), listCopy(v.PreferredSkills)
	v.ExperienceMinYears, v.ExperienceMaxYears = ptr(v.ExperienceMinYears), ptr(v.ExperienceMaxYears)
	v.Seniority, v.EmploymentType, v.Category = ptr(v.Seniority), ptr(v.EmploymentType), ptr(v.Category)
	v.Languages, v.Location = listCopy(v.Languages), listCopy(v.Location)
	v.RelocationSupport = ptr(v.RelocationSupport)
	v.Country, v.RemotePolicy, v.RemoteEligibilityRestrictions = ptr(v.Country), ptr(v.RemotePolicy), listCopy(v.RemoteEligibilityRestrictions)
	v.SalaryMin, v.SalaryMax, v.Currency, v.SalaryPeriod = ptr(v.SalaryMin), ptr(v.SalaryMax), ptr(v.Currency), ptr(v.SalaryPeriod)
	v.PublishedAt, v.ProviderUpdatedAt = ptr(v.PublishedAt), ptr(v.ProviderUpdatedAt)
	v.ExpiredAt, v.ExpiresAt = ptr(v.ExpiredAt), ptr(v.ExpiresAt)
	v.RepostOf, v.PossibleDuplicateOf = ptr(v.RepostOf), ptr(v.PossibleDuplicateOf)
	return v
}

func live(v jobs.Job, now time.Time) bool {
	return v.Version != 0 && (v.ExpiresAt == nil || now.Before(*v.ExpiresAt)) && (v.ExpiredAt == nil || now.Before(v.ExpiredAt.Add(90*24*time.Hour)))
}

func (s *Store) GetJob(ctx context.Context, id string) (jobs.Job, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := ctx.Err(); err != nil {
		return jobs.Job{}, err
	}
	v := s.jobs[id]
	if !live(v, s.clock.Now()) {
		return jobs.Job{}, app.ErrNotFound
	}
	return cloneJob(v), nil
}

func (s *Store) prepareJob(v jobs.Job, expected int64) (jobs.Job, error) {
	if err := v.Validate(); err != nil {
		return v, fmt.Errorf("job: %w", err)
	}
	old := s.jobs[v.JobID]
	v.Version = old.Version
	if reflect.DeepEqual(old, v) {
		return old, nil
	}
	if err := checkVersion(old.Version, expected); err != nil {
		return v, err
	}
	if old.Version != 0 && (old.ExternalID != v.ExternalID || old.SourceID != v.SourceID || !old.FirstObservedAt.Equal(v.FirstObservedAt)) {
		return v, app.ErrConflict
	}
	v.Version++
	return cloneJob(v), nil
}

func (s *Store) PutJob(ctx context.Context, v jobs.Job, expected int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.writable(ctx); err != nil {
		return err
	}
	next, err := s.prepareJob(v, expected)
	if err != nil {
		return err
	}
	s.jobs[v.JobID] = next
	return nil
}

func cloneMember(v sources.Membership) sources.Membership {
	v.AliasOf, v.EndedAt = ptr(v.AliasOf), ptr(v.EndedAt)
	return v
}
func (s *Store) ListMemberships(ctx context.Context, id string, limit int, cursor string) (app.Page[sources.Membership], error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	now := s.clock.Now()
	return page(ctx, s.members.read(id), pageQuery[sources.Membership]{
		query:  scope("members", id),
		limit:  limit,
		cursor: cursor,
		visible: func(v sources.Membership) (sources.Membership, bool) {
			return cloneMember(v), v.EndedAt == nil || now.Before(v.EndedAt.Add(90*24*time.Hour))
		},
	})
}

func (s *Store) prepareMember(v sources.Membership, expected int64) (sources.Membership, error) {
	if err := v.Validate(); err != nil {
		return v, fmt.Errorf("membership: %w", err)
	}
	old := s.members.read(v.SourceID).rows[v.ExternalID]
	v.Version = old.Version
	if reflect.DeepEqual(old, v) {
		return old, nil
	}
	if err := checkVersion(old.Version, expected); err != nil {
		return v, err
	}
	v.Version++
	return cloneMember(v), nil
}

func (s *Store) PutMembership(ctx context.Context, v sources.Membership, expected int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.writable(ctx); err != nil {
		return err
	}
	next, err := s.prepareMember(v, expected)
	if err != nil {
		return err
	}
	old := s.members.read(v.SourceID).rows[v.ExternalID]
	s.members.put(v.SourceID, v.ExternalID, next)
	s.indexMember(old, next)
	return nil
}

func memberPointerKey(m sources.Membership) string { return m.SourceID + "#" + m.ExternalID }

func (s *Store) indexMember(old, v sources.Membership) {
	if old.Version != 0 && old.JobID != v.JobID {
		s.jobMembers.read(old.JobID).remove(memberPointerKey(old))
	}
	s.jobMembers.put(v.JobID, memberPointerKey(v), sources.Membership{SourceID: v.SourceID, ExternalID: v.ExternalID, JobID: v.JobID})
}

func (s *Store) ListJobMemberships(ctx context.Context, jobID string, limit int, cursor string) (app.Page[sources.Membership], error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	now := s.clock.Now()
	return page(ctx, s.jobMembers.read(jobID), pageQuery[sources.Membership]{
		query:  scope("jobmembers", jobID),
		limit:  limit,
		cursor: cursor,
		visible: func(ref sources.Membership) (sources.Membership, bool) {
			v := s.members.read(ref.SourceID).rows[ref.ExternalID]
			return cloneMember(v), v.Version != 0 && (v.EndedAt == nil || now.Before(v.EndedAt.Add(90*24*time.Hour)))
		},
	})
}

func bucket(k jobs.DedupKey) pair { return pair{k.Kind, k.Hash} }

func (s *Store) ListDedup(ctx context.Context, kind, hash string, limit int, cursor string) (app.Page[jobs.DedupKey], error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	now := s.clock.Now()
	return page(ctx, s.dedup.read(pair{kind, hash}), pageQuery[jobs.DedupKey]{
		query:  scope("dedup", kind, hash),
		limit:  limit,
		cursor: cursor,
		visible: func(k jobs.DedupKey) (jobs.DedupKey, bool) {
			return k, live(s.jobs[k.JobID], now)
		},
	})
}

func (s *Store) checkKey(k jobs.DedupKey, expected int64, remove bool) error {
	if err := k.Validate(); err != nil {
		return fmt.Errorf("dedup key: %w", err)
	}
	old := s.dedup.read(bucket(k)).rows[k.JobID]
	if remove && old.Version == 0 {
		return app.ErrConflict
	}
	if !remove && old.Version != 0 && expected == 0 {
		return nil
	}
	return checkVersion(old.Version, expected)
}

func (s *Store) PutDedup(ctx context.Context, k jobs.DedupKey, expected int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.writable(ctx); err != nil {
		return err
	}
	if err := s.checkKey(k, expected, false); err != nil {
		return err
	}
	if !live(s.jobs[k.JobID], s.clock.Now()) {
		return app.ErrNotFound
	}
	k.Version = 1
	s.dedup.put(bucket(k), k.JobID, k)
	return nil
}

func (s *Store) DeleteDedup(ctx context.Context, k jobs.DedupKey, expected int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.writable(ctx); err != nil {
		return err
	}
	if err := s.checkKey(k, expected, true); err != nil {
		return err
	}
	s.dedup.read(bucket(k)).remove(k.JobID)
	return nil
}

func (s *Store) checkDeltaKeyGroup(jobID string, keys []jobs.DedupKey, remove bool, seen map[pair]bool) (bool, error) {
	added := false
	for _, k := range keys {
		if k.JobID != jobID || seen[bucket(k)] {
			return false, app.ErrConflict
		}
		seen[bucket(k)] = true
		if err := s.checkKey(k, k.Version, remove); err != nil {
			return false, err
		}
		if _, exists := s.dedup.read(bucket(k)).rows[k.JobID]; !exists {
			added = true
		}
	}
	return added, nil
}

func (s *Store) checkDeltaKeys(jobID string, d app.JobDelta) (bool, error) {
	changed := len(d.Remove) > 0
	seen := make(map[pair]bool)
	for _, group := range []struct {
		keys   []jobs.DedupKey
		remove bool
	}{{d.Remove, true}, {d.Add, false}} {
		added, err := s.checkDeltaKeyGroup(jobID, group.keys, group.remove, seen)
		if err != nil {
			return false, err
		}
		if added {
			changed = true
		}
	}
	return changed, nil
}

func (s *Store) ApplyDelta(ctx context.Context, d app.JobDelta) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.writable(ctx); err != nil {
		return err
	}
	j, m := d.Job, d.Member
	if j.JobID != m.JobID || j.SourceID != m.SourceID || j.ExternalID != m.ExternalID {
		return app.ErrConflict
	}
	job, err := s.prepareJob(j, j.Version)
	if err != nil {
		return err
	}
	member, err := s.prepareMember(m, m.Version)
	if err != nil {
		return err
	}
	oldMember := s.members.read(m.SourceID).rows[m.ExternalID]
	oldJob := s.jobs[j.JobID]
	keysChanged, err := s.checkDeltaKeys(j.JobID, d)
	if err != nil {
		return err
	}
	if job.Version == oldJob.Version && member.Version == oldMember.Version && !keysChanged {
		return nil
	}
	if oldMember.Version != m.Version || oldJob.Version != j.Version {
		return app.ErrConflict
	}
	s.jobs[j.JobID] = job
	s.members.put(m.SourceID, m.ExternalID, member)
	s.indexMember(oldMember, member)
	for _, k := range d.Remove {
		s.dedup.read(bucket(k)).remove(k.JobID)
	}
	for _, k := range d.Add {
		k.Version = 1
		s.dedup.put(bucket(k), k.JobID, k)
	}
	return nil
}
