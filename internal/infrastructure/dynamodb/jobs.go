package dynamodb

import (
	"context"
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"time"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/domain/dedup"
	"github.com/LESdylan/automate/internal/domain/jobs"
	"github.com/LESdylan/automate/internal/domain/sources"
)

func (s *Store) GetSource(ctx context.Context, id string) (sources.Source, error) {
	return lookup[sources.Source](ctx, s, key{"SRC", id})
}

func (s *Store) PutSource(ctx context.Context, v sources.Source, expected int64) error {
	if err := v.Validate(); err != nil {
		return fmt.Errorf("source: %w", err)
	}
	return s.save(ctx, key{"SRC", v.SourceID}, &v, expected)
}

func (s *Store) ListSources(ctx context.Context, limit int, cursor string) (app.Page[sources.Source], error) {
	return list[sources.Source](ctx, s, query{pk: "SRC"}, limit, cursor)
}

func (s *Store) GetCompany(ctx context.Context, id string) (sources.Company, error) {
	return lookup[sources.Company](ctx, s, key{"CO#" + id, "META"})
}

func (s *Store) PutCompany(ctx context.Context, v sources.Company, expected int64) error {
	if err := v.Validate(); err != nil {
		return fmt.Errorf("company: %w", err)
	}
	return s.save(ctx, key{"CO#" + v.CompanyID, "META"}, &v, expected)
}

func (s *Store) ListMemberships(ctx context.Context, sourceID string, limit int, cursor string) (app.Page[sources.Membership], error) {
	return list[sources.Membership](ctx, s, query{pk: "SRC#" + sourceID, prefix: "J#"}, limit, cursor)
}

func (s *Store) ListJobMemberships(ctx context.Context, jobID string, limit int, cursor string) (app.Page[sources.Membership], error) {
	return list[sources.Membership](ctx, s, query{pk: "JOB#" + jobID, prefix: "M#"}, limit, cursor)
}

func (s *Store) PutMembership(ctx context.Context, v sources.Membership, expected int64) error {
	if err := v.Validate(); err != nil {
		return fmt.Errorf("membership: %w", err)
	}
	k := memberKey(v)
	old, err := optional[sources.Membership](ctx, s, k)
	if err != nil {
		return err
	}
	v.Version = old.Version
	if reflect.DeepEqual(v, old) {
		return nil
	}
	b := s.batch()
	b.put(k, &v, expected)
	memberPointer(b, old, v, expected)
	return s.commit(ctx, b)
}

func memberPointer(b *batch, old, v sources.Membership, expected int64) {
	if old.Version != 0 && old.JobID != v.JobID {
		b.remove(jobMemberKey(old), expected)
		row, err := encode(jobMemberKey(v), &v, expected+1)
		if err != nil {
			b.err = err
			return
		}
		b.putItem(row, 0)
		return
	}
	b.put(jobMemberKey(v), &v, expected)
}

func (s *Store) GetJob(ctx context.Context, id string) (jobs.Job, error) {
	v, err := lookup[jobs.Job](ctx, s, jobKey(id))
	if err != nil {
		return jobs.Job{}, err
	}
	if expiry := expires(&v); expiry != nil && !s.now().Before(*expiry) {
		return jobs.Job{}, app.ErrNotFound
	}
	return v, nil
}

func (s *Store) jobChange(ctx context.Context, j jobs.Job) (jobs.Job, bool, error) {
	if err := j.Validate(); err != nil {
		return jobs.Job{}, false, fmt.Errorf("job: %w", err)
	}
	old, err := optional[jobs.Job](ctx, s, jobKey(j.JobID))
	if err != nil {
		return jobs.Job{}, false, err
	}
	if old.Version != 0 && (old.SourceID != j.SourceID || old.ExternalID != j.ExternalID || !old.FirstObservedAt.Equal(j.FirstObservedAt)) {
		return jobs.Job{}, false, app.ErrConflict
	}
	j.Version = old.Version
	return old, !reflect.DeepEqual(old, j), nil
}

func (s *Store) PutJob(ctx context.Context, v jobs.Job, expected int64) error {
	old, changed, err := s.jobChange(ctx, v)
	if err != nil || !changed {
		return err
	}
	if old.Version != expected {
		return app.ErrConflict
	}
	b := s.batch()
	if err := s.refreshPointers(ctx, b, old, v, nil); err != nil {
		return err
	}
	if len(b.ops) == 0 {
		return s.save(ctx, jobKey(v.JobID), &v, expected)
	}
	b.put(jobKey(v.JobID), &v, expected)
	return s.commit(ctx, b)
}

func (s *Store) ListDedup(ctx context.Context, kind, hash string, limit int, cursor string) (app.Page[jobs.DedupKey], error) {
	if kind != "U" && kind != "K" {
		return app.Page[jobs.DedupKey]{}, app.ErrInvalidCursor
	}
	q := query{pk: dedupKey(jobs.DedupKey{Kind: kind, Hash: hash}).pk}
	p, err := list[jobs.DedupKey](ctx, s, q, limit, cursor)
	if err != nil {
		return p, err
	}
	live := p.Items[:0]
	for _, k := range p.Items {
		_, err := s.GetJob(ctx, k.JobID)
		if errors.Is(err, app.ErrNotFound) {
			continue
		}
		if err != nil {
			return app.Page[jobs.DedupKey]{}, err
		}
		live = append(live, k)
	}
	p.Items = live
	return p, nil
}

func (s *Store) readPointerVersion(ctx context.Context, id key) (item, int64, error) {
	row, err := s.get(ctx, id)
	if err != nil || len(row) == 0 {
		return row, 0, err
	}
	version, err := integer(row["v"])
	if err != nil {
		return nil, 0, err
	}
	if version <= 0 || version == math.MaxInt64 {
		return nil, 0, app.ErrConflict
	}
	return row, version, nil
}

func (s *Store) pointer(ctx context.Context, b *batch, k jobs.DedupKey, expiry *time.Time, create bool) (bool, error) {
	id := dedupKey(k)
	row, version, err := s.readPointerVersion(ctx, id)
	if err != nil {
		return false, err
	}
	if k.Version != 0 && k.Version != version {
		return false, app.ErrConflict
	}
	if version == 0 && !create {
		return false, nil
	}
	next := id.item()
	next["v"] = num(version + 1)
	if expiry != nil {
		next["ttl"] = num(expiry.Unix())
	}
	if version > 0 && reflect.DeepEqual(row["ttl"], next["ttl"]) {
		if create {
			b.check(id, version)
		}
		return false, nil
	}
	b.putItem(next, version)
	return true, nil
}

func (s *Store) refreshPointers(ctx context.Context, b *batch, old, j jobs.Job, seen map[key]bool) error {
	expiry := expires(&j)
	if old.Version == 0 || reflect.DeepEqual(expires(&old), expiry) {
		return nil
	}
	if seen == nil {
		seen = map[key]bool{}
	}
	for _, job := range []jobs.Job{old, j} {
		keys := dedup.KeysOf(job)
		for _, k := range []jobs.DedupKey{{Kind: "U", Hash: keys.URLKey, JobID: j.JobID}, {Kind: "K", Hash: keys.IdentityKey, JobID: j.JobID}} {
			if k.Hash == "" || seen[dedupKey(k)] {
				continue
			}
			seen[dedupKey(k)] = true
			if _, err := s.pointer(ctx, b, k, expiry, false); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Store) PutDedup(ctx context.Context, k jobs.DedupKey, expected int64) error {
	if err := k.Validate(); err != nil {
		return fmt.Errorf("dedup: %w", err)
	}
	j, err := s.GetJob(ctx, k.JobID)
	if err != nil {
		if errors.Is(err, app.ErrNotFound) && expected != 0 {
			return app.ErrConflict
		}
		return err
	}
	k.Version = expected
	b := s.batch()
	changed, err := s.pointer(ctx, b, k, expires(&j), true)
	if err != nil || !changed {
		return err
	}
	b.check(jobKey(j.JobID), j.Version)
	return s.commit(ctx, b)
}

func (s *Store) DeleteDedup(ctx context.Context, k jobs.DedupKey, expected int64) error {
	if err := k.Validate(); err != nil {
		return fmt.Errorf("dedup: %w", err)
	}
	b := s.batch()
	b.remove(dedupKey(k), expected)
	return s.commit(ctx, b)
}

func (s *Store) applyDeltaKeys(ctx context.Context, b *batch, j jobs.Job, d app.JobDelta, seen map[key]bool) (bool, error) {
	changed := len(d.Remove) > 0
	for i, k := range slices.Concat(d.Remove, d.Add) {
		if err := k.Validate(); err != nil {
			return false, fmt.Errorf("dedup: %w", err)
		}
		id := dedupKey(k)
		if k.JobID != j.JobID || seen[id] {
			return false, app.ErrConflict
		}
		seen[id] = true
		if i < len(d.Remove) {
			b.remove(id, k.Version)
			continue
		}
		added, err := s.pointer(ctx, b, k, expires(&j), true)
		if err != nil {
			return false, err
		}
		changed = changed || added
	}
	return changed, nil
}

type deltaState struct {
	oldJob        jobs.Job
	job           jobs.Job
	oldMember     sources.Membership
	member        sources.Membership
	jobChanged    bool
	memberChanged bool
}

func (s *Store) writeDeltaState(ctx context.Context, b *batch, state deltaState, seen map[key]bool) error {
	if state.jobChanged {
		if err := s.refreshPointers(ctx, b, state.oldJob, state.job, seen); err != nil {
			return err
		}
		b.put(jobKey(state.job.JobID), &state.job, state.oldJob.Version)
	} else {
		b.check(jobKey(state.job.JobID), state.oldJob.Version)
	}
	if state.memberChanged {
		b.put(memberKey(state.member), &state.member, state.member.Version)
		memberPointer(b, state.oldMember, state.member, state.member.Version)
	} else {
		b.check(memberKey(state.member), state.member.Version)
	}
	return s.commit(ctx, b)
}

func (s *Store) ApplyDelta(ctx context.Context, d app.JobDelta) error {
	j, m := d.Job, d.Member
	if j.JobID != m.JobID || j.SourceID != m.SourceID || j.ExternalID != m.ExternalID {
		return app.ErrConflict
	}
	if err := m.Validate(); err != nil {
		return fmt.Errorf("membership: %w", err)
	}
	oldJob, jobChanged, err := s.jobChange(ctx, j)
	if err != nil {
		return err
	}
	old, err := optional[sources.Membership](ctx, s, memberKey(m))
	if err != nil {
		return err
	}
	oldVersion := old.Version
	old.Version = m.Version
	memberChanged := !reflect.DeepEqual(old, m)
	b := s.batch()
	seen := map[key]bool{}
	keysChanged, err := s.applyDeltaKeys(ctx, b, j, d, seen)
	if err != nil {
		return err
	}
	if !jobChanged && !memberChanged && !keysChanged {
		return nil
	}
	if j.Version != oldJob.Version || m.Version != oldVersion {
		return app.ErrConflict
	}
	return s.writeDeltaState(ctx, b, deltaState{oldJob: oldJob, job: j, oldMember: old, member: m, jobChanged: jobChanged, memberChanged: memberChanged}, seen)
}
