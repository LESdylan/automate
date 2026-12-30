package sourcediscovery_test

import (
	"errors"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/application/sourcediscovery"
	"github.com/LESdylan/automate/internal/application/tick"
	"github.com/LESdylan/automate/internal/domain/jobs"
	"github.com/LESdylan/automate/internal/domain/scheduling"
	"github.com/LESdylan/automate/internal/domain/sources"
	"github.com/LESdylan/automate/internal/infrastructure/httpfetch"
	"github.com/LESdylan/automate/internal/infrastructure/memory"
	"github.com/LESdylan/automate/internal/infrastructure/mock"
	"github.com/LESdylan/automate/internal/infrastructure/providers/ashby"
	"github.com/LESdylan/automate/internal/infrastructure/providers/fetcherr"
	"github.com/LESdylan/automate/internal/infrastructure/providers/greenhouse"
	"github.com/LESdylan/automate/internal/infrastructure/providers/lever"
	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
	"github.com/LESdylan/automate/pkg/resourcegovernor/memstore"
)

func posting(id string) jobs.Posting {
	return jobs.Posting{ExternalID: id, Title: ptr("Engineer")}
}

func fetchFailure(kind httpfetch.Kind) error {
	return &fetcherr.Error{Provider: "greenhouse", Kind: kind, Err: errors.New(string(kind))}
}

func (f sdFixture) runStep(t *testing.T, mode rg.OperatingMode) *tick.Run {
	t.Helper()
	run := &tick.Run{Mode: mode}
	if err := f.svc.Run(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	return run
}

func TestValidationOutcomes(t *testing.T) {
	for _, tc := range []struct {
		name         string
		postings     []jobs.Posting
		notModified  bool
		err          error
		autoActivate bool
		wantState    sources.State
		wantEnabled  bool
		wantEvent    string
	}{
		{name: "well formed list", postings: []jobs.Posting{posting("1")}, wantState: sources.Validated, wantEvent: "source.discovered"},
		{name: "empty list", postings: []jobs.Posting{}, wantState: sources.Validated, wantEvent: "source.discovered"},
		{name: "not modified", notModified: true, wantState: sources.Validated, wantEvent: "source.discovered"},
		{name: "auto activate", postings: []jobs.Posting{posting("1")}, autoActivate: true, wantState: sources.Active, wantEnabled: true, wantEvent: "source.discovered"},
		{name: "not found", err: fetchFailure(httpfetch.NotFound), wantState: sources.Rejected, wantEvent: "source.failed"},
		{name: "malformed", err: fetchFailure(httpfetch.Malformed), wantState: sources.Rejected, wantEvent: "source.failed"},
		{name: "forbidden", err: fetchFailure(httpfetch.Forbidden), wantState: sources.Rejected, wantEvent: "source.failed"},
		{name: "blocked", err: fetchFailure(httpfetch.Blocked), wantState: sources.Rejected, wantEvent: "source.failed"},
		{name: "transient stays pending", err: fetchFailure(httpfetch.Transient), wantState: sources.Pending, wantEvent: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newSDFixture(t, sourcediscovery.Config{AutoActivate: tc.autoActivate, MaxPending: 200, MaxSources: 20})
			provider := f.provider(sources.Greenhouse)
			provider.postings, provider.notModified, provider.err = tc.postings, tc.notModified, tc.err
			if _, err := f.svc.Propose(t.Context(), "greenhouse:acme"); err != nil {
				t.Fatal(err)
			}
			f.runStep(t, rg.Normal)
			if provider.calls != 1 {
				t.Fatalf("provider calls = %d, want 1", provider.calls)
			}
			assertValidationOutcome(t, f, tc.wantState, tc.wantEnabled, tc.wantEvent)
		})
	}
}

func assertValidationOutcome(t *testing.T, f sdFixture, wantState sources.State, wantEnabled bool, wantEvent string) {
	t.Helper()
	src, err := f.store.GetSource(t.Context(), "greenhouse:acme")
	if err != nil {
		t.Fatal(err)
	}
	if src.State != wantState || src.Enabled != wantEnabled {
		t.Errorf("candidate = %+v, want state %s enabled %v", src, wantState, wantEnabled)
	}
	if (wantState == sources.Validated || wantState == sources.Active) && src.FailureCount != 0 {
		t.Errorf("a %s candidate keeps failure count %d, want 0", wantState, src.FailureCount)
	}
	if wantState == sources.Active && src.BaselineComplete {
		t.Error("an activated source must start with a silent baseline")
	}
	if wantEvent != "" {
		assertEventType(t, f.store, wantEvent)
	}
}

func TestValidationChargesOnlyTheDedicatedResource(t *testing.T) {
	f := newSDFixture(t, sourcediscovery.Config{MaxPending: 200, MaxSources: 20})
	f.provider(sources.Greenhouse).postings = []jobs.Posting{posting("1")}
	if _, err := f.svc.Propose(t.Context(), "greenhouse:acme"); err != nil {
		t.Fatal(err)
	}
	run := f.runStep(t, rg.Normal)
	if run.Counters.Requests != 0 {
		t.Errorf("validation added %d requests to the collection counters", run.Counters.Requests)
	}
	usage, err := f.gov.GetUsage(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if usage.Used[sourcediscovery.ResourceValidation] != 1 {
		t.Errorf("dedicated resource used = %d, want 1", usage.Used[sourcediscovery.ResourceValidation])
	}
	if usage.Used["http_requests"] != 0 {
		t.Errorf("collection allowance used = %d, want 0", usage.Used["http_requests"])
	}
}

func TestDailyLimitStopsValidationsWithoutTouchingCollection(t *testing.T) {
	limits := []rg.Limit{
		{Resource: "http_requests", Period: "day", Class: "application", Limit: 1000},
		{Resource: "source_validation_requests", Period: "day", Class: "external_api", Limit: 2},
	}
	f := newSDFixtureLimits(t, sourcediscovery.Config{MaxPending: 200, MaxSources: 20, MaxValidationsPerTick: 5}, limits)
	provider := f.provider(sources.Greenhouse)
	provider.postings = []jobs.Posting{posting("1")}
	for _, token := range []string{"one", "two", "three"} {
		if _, err := f.svc.Propose(t.Context(), "greenhouse:"+token); err != nil {
			t.Fatal(err)
		}
	}
	f.runStep(t, rg.Normal)
	if provider.calls != 1 {
		t.Fatalf("provider calls = %d, want 1 before the daily limit stops discovery", provider.calls)
	}
	usage, err := f.gov.GetUsage(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if usage.Used["http_requests"] != 0 {
		t.Errorf("collection allowance used = %d, want 0", usage.Used["http_requests"])
	}
	for _, token := range []string{"two", "three"} {
		src, err := f.store.GetSource(t.Context(), "greenhouse:"+token)
		if err != nil || src.State != sources.Pending {
			t.Errorf("candidate %s = %+v %v, want still pending", token, src, err)
		}
	}
}

func TestModeWalkAndCollectionOrdering(t *testing.T) {
	due := sources.Source{
		SourceID: "greenhouse:live", Provider: sources.Greenhouse, Token: "live", CompanyID: "co-live",
		Enabled: true, State: sources.Active, Priority: sources.High, NextScheduledAt: ptr(epoch().Add(-time.Minute)),
	}
	for _, mode := range []rg.OperatingMode{rg.Normal, rg.Optimized, rg.Restricted, rg.Critical, rg.Paused} {
		t.Run(string(mode), func(t *testing.T) {
			f := newSDFixture(t, sourcediscovery.Config{MaxPending: 200, MaxSources: 20})
			f.provider(sources.Greenhouse).postings = []jobs.Posting{posting("1")}
			if _, err := f.svc.Propose(t.Context(), "greenhouse:acme"); err != nil {
				t.Fatal(err)
			}
			f.runStep(t, mode)
			assertModeBehavior(t, f, mode, due)
		})
	}
}

func assertModeBehavior(t *testing.T, f sdFixture, mode rg.OperatingMode, due sources.Source) {
	t.Helper()
	provider := f.provider(sources.Greenhouse)
	src, err := f.store.GetSource(t.Context(), "greenhouse:acme")
	if err != nil {
		t.Fatal(err)
	}
	result := f.svc.Result()
	usage, err := f.gov.GetUsage(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if mode == rg.Normal {
		if provider.calls != 1 || src.State == sources.Pending || result.Skipped {
			t.Fatalf("NORMAL: calls=%d state=%s skipped=%v", provider.calls, src.State, result.Skipped)
		}
		if usage.Used[sourcediscovery.ResourceValidation] != 1 {
			t.Fatalf("NORMAL dedicated usage = %d, want 1", usage.Used[sourcediscovery.ResourceValidation])
		}
	} else {
		if provider.calls != 0 || src.State != sources.Pending || !result.Skipped {
			t.Fatalf("%s: calls=%d state=%s skipped=%v, want no work and a skip report", mode, provider.calls, src.State, result.Skipped)
		}
		if usage.Used[sourcediscovery.ResourceValidation] != 0 {
			t.Fatalf("%s reserved %d validations, want 0", mode, usage.Used[sourcediscovery.ResourceValidation])
		}
	}
	assertCollectionOrdering(t, mode, due, provider.calls)
}

func assertCollectionOrdering(t *testing.T, mode rg.OperatingMode, due sources.Source, calls int) {
	t.Helper()
	selected := scheduling.Select(scheduling.DefaultPolicy(), []sources.Source{due}, scheduling.Mode(mode), epoch(), scheduling.Budget{MaxFetches: 10})
	if mode == rg.Optimized {
		if len(selected) == 0 {
			t.Fatal("collection stopped at OPTIMIZED while discovery is already off; discovery must be disabled first")
		}
		if calls != 0 {
			t.Fatal("discovery ran at OPTIMIZED")
		}
	}
	if mode == rg.Paused && len(selected) != 0 {
		t.Fatal("collection fetched while paused")
	}
}

func TestTransientBackoffAndAttemptCap(t *testing.T) {
	f := newSDFixture(t, sourcediscovery.Config{MaxPending: 200, MaxSources: 20})
	provider := f.provider(sources.Greenhouse)
	provider.err = fetchFailure(httpfetch.Transient)
	if _, err := f.svc.Propose(t.Context(), "greenhouse:acme"); err != nil {
		t.Fatal(err)
	}
	f.runStep(t, rg.Normal)
	src, err := f.store.GetSource(t.Context(), "greenhouse:acme")
	if err != nil || src.State != sources.Pending || src.FailureCount != 1 {
		t.Fatalf("after first transient = %+v %v, want pending with 1 attempt", src, err)
	}
	if src.NextScheduledAt == nil || !src.NextScheduledAt.Equal(epoch().Add(time.Hour)) {
		t.Fatalf("backoff = %v, want one hour", src.NextScheduledAt)
	}
	f.runStep(t, rg.Normal)
	if provider.calls != 1 {
		t.Fatalf("calls = %d, want the backing-off candidate skipped", provider.calls)
	}
	f.clock.advance(time.Hour)
	f.runStep(t, rg.Normal)
	src, err = f.store.GetSource(t.Context(), "greenhouse:acme")
	if err != nil || src.FailureCount != 2 || src.State != sources.Pending {
		t.Fatalf("after second transient = %+v %v, want pending with 2 attempts", src, err)
	}
	f.clock.advance(2 * time.Hour)
	f.runStep(t, rg.Normal)
	src, err = f.store.GetSource(t.Context(), "greenhouse:acme")
	if err != nil || src.State != sources.Rejected {
		t.Fatalf("after third transient = %+v %v, want rejected at the attempt cap", src, err)
	}
	if provider.calls != 3 {
		t.Fatalf("calls = %d, want 3 attempts", provider.calls)
	}
	assertEventType(t, f.store, "source.failed")
}

func TestMaxValidationsPerTick(t *testing.T) {
	f := newSDFixture(t, sourcediscovery.Config{MaxPending: 200, MaxSources: 20, MaxValidationsPerTick: 1})
	f.provider(sources.Greenhouse).postings = []jobs.Posting{posting("1")}
	for _, token := range []string{"one", "two"} {
		if _, err := f.svc.Propose(t.Context(), "greenhouse:"+token); err != nil {
			t.Fatal(err)
		}
	}
	f.runStep(t, rg.Normal)
	if calls := f.provider(sources.Greenhouse).calls; calls != 1 {
		t.Fatalf("calls = %d, want 1 validation per tick", calls)
	}
	pending := 0
	for _, token := range []string{"one", "two"} {
		src, err := f.store.GetSource(t.Context(), "greenhouse:"+token)
		if err != nil {
			t.Fatal(err)
		}
		if src.State == sources.Pending {
			pending++
		}
	}
	if pending != 1 {
		t.Fatalf("pending = %d, want exactly one candidate left pending", pending)
	}
}

func mockBoardService(t *testing.T, cfg sourcediscovery.Config) (*sourcediscovery.Service, *memory.Store) {
	t.Helper()
	srv := httptest.NewServer(mock.New())
	t.Cleanup(srv.Close)
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	client, err := httpfetch.New(httpfetch.Config{
		AllowedHosts: []string{u.Hostname()}, AllowPrivateNetworks: true, PerHostRate: 1000, PerHostBurst: 1000,
	}, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	providers := map[sources.Provider]app.Provider{
		sources.Greenhouse: greenhouse.New(client, srv.URL),
		sources.Lever:      lever.New(client, srv.URL),
		sources.Ashby:      ashby.New(client, srv.URL),
	}
	clock := &sdClock{at: epoch()}
	store := memory.New(clock)
	gov, err := rg.New(memstore.New(), clock.Now, rg.Policy{Limits: discoveryLimits()})
	if err != nil {
		t.Fatal(err)
	}
	svc, err := sourcediscovery.New(sourcediscovery.Deps{
		Sources: store, Events: store, Providers: providers, Governor: gov, Clock: clock,
	}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return svc, store
}

func TestValidationAgainstMockBoards(t *testing.T) {
	for _, tc := range []struct {
		name      string
		candidate string
		wantState sources.State
	}{
		{name: "greenhouse board answers", candidate: "https://boards.greenhouse.io/orbit", wantState: sources.Validated},
		{name: "lever board answers", candidate: "https://jobs.lever.co/orbit", wantState: sources.Validated},
		{name: "ashby board answers", candidate: "https://jobs.ashbyhq.com/orbit", wantState: sources.Validated},
		{name: "unknown board is not found", candidate: "https://boards.greenhouse.io/missingboard", wantState: sources.Rejected},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, store := mockBoardService(t, sourcediscovery.Config{MaxPending: 200, MaxSources: 20})
			p, err := svc.Propose(t.Context(), tc.candidate)
			if err != nil || p.Outcome != sourcediscovery.OutcomePending {
				t.Fatalf("propose = %+v %v", p, err)
			}
			if err := svc.Run(t.Context(), &tick.Run{Mode: rg.Normal}); err != nil {
				t.Fatal(err)
			}
			src, err := store.GetSource(t.Context(), p.SourceID)
			if err != nil {
				t.Fatal(err)
			}
			if src.State != tc.wantState {
				t.Errorf("candidate = %+v, want state %s", src, tc.wantState)
			}
		})
	}
}
