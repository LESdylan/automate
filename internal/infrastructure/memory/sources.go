package memory

import (
	"context"
	"fmt"
	"maps"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/domain/sources"
)

func cloneSource(v sources.Source) sources.Source {
	v.GeographicCoverage, v.AccessRestrictions = listCopy(v.GeographicCoverage), listCopy(v.AccessRestrictions)
	v.LastSuccessfulAt, v.LastAttemptedAt, v.NextScheduledAt = ptr(v.LastSuccessfulAt), ptr(v.LastAttemptedAt), ptr(v.NextScheduledAt)
	v.RelevantJobRate, v.PublicationFrequency, v.Reliability = ptr(v.RelevantJobRate), ptr(v.PublicationFrequency), ptr(v.Reliability)
	v.RankedAt, v.CooldownUntil = ptr(v.RankedAt), ptr(v.CooldownUntil)
	v.Cache.SnapshotHash, v.RematchAfter = ptr(v.Cache.SnapshotHash), ptr(v.RematchAfter)
	v.Cache.Pages = maps.Clone(v.Cache.Pages)
	for key, p := range v.Cache.Pages {
		v.Cache.Pages[key] = sources.PageCache{ETag: ptr(p.ETag), LastModified: ptr(p.LastModified), BodyHash: ptr(p.BodyHash)}
	}
	return v
}

func (s *Store) GetSource(ctx context.Context, id string) (sources.Source, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	v, err := lookup(ctx, s.sources.rows, id)
	return cloneSource(v), err
}

func (s *Store) PutSource(ctx context.Context, v sources.Source, expected int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.writable(ctx); err != nil {
		return err
	}
	if err := checkVersion(s.sources.rows[v.SourceID].Version, expected); err != nil {
		return err
	}
	if err := v.Validate(); err != nil {
		return fmt.Errorf("source: %w", err)
	}
	v.Version = expected + 1
	s.sources.put(v.SourceID, cloneSource(v))
	return nil
}

func (s *Store) ListSources(ctx context.Context, limit int, cursor string) (app.Page[sources.Source], error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return page(ctx, &s.sources, pageQuery[sources.Source]{
		query:   scope("sources"),
		limit:   limit,
		cursor:  cursor,
		visible: func(v sources.Source) (sources.Source, bool) { return cloneSource(v), true },
	})
}

func cloneCompany(v sources.Company) sources.Company {
	v.Countries, v.Restrictions = listCopy(v.Countries), listCopy(v.Restrictions)
	return v
}
func (s *Store) GetCompany(ctx context.Context, id string) (sources.Company, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	v, err := lookup(ctx, s.companies, id)
	return cloneCompany(v), err
}
func (s *Store) PutCompany(ctx context.Context, v sources.Company, expected int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.writable(ctx); err != nil {
		return err
	}
	if err := checkVersion(s.companies[v.CompanyID].Version, expected); err != nil {
		return err
	}
	if err := v.Validate(); err != nil {
		return fmt.Errorf("company: %w", err)
	}
	v.Version = expected + 1
	s.companies[v.CompanyID] = cloneCompany(v)
	return nil
}
