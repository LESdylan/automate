package sourcediscovery_test

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/univers42/jobRadar42/internal/application/discovery"
	"github.com/univers42/jobRadar42/internal/application/sourcediscovery"
	"github.com/univers42/jobRadar42/internal/application/tick"
	"github.com/univers42/jobRadar42/internal/domain/jobs"
	"github.com/univers42/jobRadar42/internal/domain/matching"
	"github.com/univers42/jobRadar42/internal/domain/normalize"
	"github.com/univers42/jobRadar42/internal/domain/scheduling"
	"github.com/univers42/jobRadar42/internal/domain/sources"
	"github.com/univers42/jobRadar42/internal/infrastructure/httpfetch"
	rg "github.com/univers42/jobRadar42/pkg/resourcegovernor"
)

func (f sdFixture) redue(t *testing.T, id string) {
	t.Helper()
	src, err := f.store.GetSource(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	src.NextScheduledAt = ptr(epoch().Add(-time.Minute))
	if err := f.store.PutSource(t.Context(), src, src.Version); err != nil {
		t.Fatal(err)
	}
}

func (f sdFixture) collectionStep(report func(string, jobs.Job)) *discovery.Step {
	return discovery.New(discovery.Deps{
		Sources: f.store, Jobs: f.store, Matches: f.store, Outbox: f.store, Events: f.store,
		Providers: f.providers, Clock: f.clock, Jitter: func() float64 { return 0.5 },
		ReportJobURLs: report,
	}, discovery.Config{
		Policy: scheduling.DefaultPolicy(), Lexicon: normalize.DefaultLexicon(), Matching: matching.DefaultConfig(),
		NotifyThreshold: 60, SourceBudget: 0, MaxSources: 10,
	})
}

func TestFirstSeenJobURLBecomesPendingCandidate(t *testing.T) {
	f := newSDFixture(t, sourcediscovery.Config{MaxIntakePerTick: 5, MaxPending: 200, MaxSources: 20})
	f.provider(sources.Lever).err = fetchFailure(httpfetch.Transient)
	f.seedSource(t, "greenhouse:orbit", sources.Active, true)
	f.redue(t, "greenhouse:orbit")
	var reports atomic.Int64
	disc := f.collectionStep(func(sourceID string, job jobs.Job) {
		reports.Add(1)
		f.svc.RecordJobURLs(sourceID, job)
	})
	f.provider(sources.Greenhouse).postings = []jobs.Posting{{ExternalID: "1", Title: ptr("Engineer"), ApplyURL: ptr("https://jobs.lever.co/othercorp")}}
	if err := disc.Run(t.Context(), &tick.Run{Mode: rg.Normal}); err != nil {
		t.Fatal(err)
	}
	if reports.Load() != 1 {
		t.Fatalf("first-seen job reported %d times, want 1", reports.Load())
	}
	if _, err := f.store.GetSource(t.Context(), "lever:othercorp"); err == nil {
		t.Fatal("the candidate was stored during collection, before the discovery tick")
	}
	f.runStep(t, rg.Normal)
	cand, err := f.store.GetSource(t.Context(), "lever:othercorp")
	if err != nil || cand.State != sources.Pending || cand.Enabled {
		t.Fatalf("candidate = %+v %v, want a pending disabled candidate after the NORMAL tick", cand, err)
	}
}

func TestSeenAgainJobReportsNothing(t *testing.T) {
	f := newSDFixture(t, sourcediscovery.Config{MaxIntakePerTick: 5, MaxPending: 200, MaxSources: 20})
	f.provider(sources.Lever).err = fetchFailure(httpfetch.Transient)
	f.seedSource(t, "greenhouse:orbit", sources.Active, true)
	f.redue(t, "greenhouse:orbit")
	var reports atomic.Int64
	disc := f.collectionStep(func(sourceID string, job jobs.Job) {
		reports.Add(1)
		f.svc.RecordJobURLs(sourceID, job)
	})
	f.provider(sources.Greenhouse).postings = []jobs.Posting{{ExternalID: "1", Title: ptr("Engineer"), ApplyURL: ptr("https://jobs.lever.co/othercorp")}}
	if err := disc.Run(t.Context(), &tick.Run{Mode: rg.Normal}); err != nil {
		t.Fatal(err)
	}
	f.runStep(t, rg.Normal)
	f.redue(t, "greenhouse:orbit")
	if err := disc.Run(t.Context(), &tick.Run{Mode: rg.Normal}); err != nil {
		t.Fatal(err)
	}
	if reports.Load() != 1 {
		t.Fatalf("a job seen again was reported %d times, want still 1", reports.Load())
	}
	f.runStep(t, rg.Normal)
	page, err := f.store.ListSources(t.Context(), 100, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, src := range page.Items {
		if src.SourceID != "greenhouse:orbit" && src.SourceID != "lever:othercorp" {
			t.Fatalf("a seen-again job produced an extra candidate: %+v", src)
		}
	}
}
