package sourcediscovery_test

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/application/sourcediscovery"
	"github.com/LESdylan/automate/internal/domain/jobs"
	"github.com/LESdylan/automate/internal/domain/sources"
	"github.com/LESdylan/automate/internal/infrastructure/httpfetch"
	"github.com/LESdylan/automate/internal/infrastructure/memory"
	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
	"github.com/LESdylan/automate/pkg/resourcegovernor/memstore"
)

func epoch() time.Time { return time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC) }

func ptr[T any](v T) *T { return &v }

type sdClock struct {
	mu sync.Mutex
	at time.Time
}

func (c *sdClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.at
}

func (c *sdClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.at = c.at.Add(d)
}

type fakeProvider struct {
	postings    []jobs.Posting
	notModified bool
	err         error
	calls       int
}

func (f *fakeProvider) Fetch(ctx context.Context, _ sources.Source, cache sources.CacheState) ([]jobs.Posting, sources.CacheState, bool, app.FetchStats, error) {
	f.calls++
	if err := ctx.Err(); err != nil {
		return nil, cache, false, app.FetchStats{Requests: 1}, err
	}
	if f.err != nil {
		return nil, cache, false, app.FetchStats{Requests: 1}, f.err
	}
	if f.notModified {
		return nil, cache, true, app.FetchStats{Requests: 1}, nil
	}
	return f.postings, sources.CacheState{SnapshotHash: ptr("snapshot")}, false, app.FetchStats{Requests: 1}, nil
}

type sdFixture struct {
	store     *memory.Store
	clock     *sdClock
	gov       *rg.Governor
	providers map[sources.Provider]app.Provider
	svc       *sourcediscovery.Service
}

func discoveryLimits() []rg.Limit {
	return []rg.Limit{
		{Resource: "http_requests", Period: "day", Class: "application", Limit: 1000},
		{Resource: "source_validation_requests", Period: "day", Class: "external_api", Limit: 20},
	}
}

func newSDFixture(t *testing.T, cfg sourcediscovery.Config) sdFixture {
	t.Helper()
	return newSDFixtureLimits(t, cfg, discoveryLimits())
}

func newSDFixtureLimits(t *testing.T, cfg sourcediscovery.Config, limits []rg.Limit) sdFixture {
	t.Helper()
	clock := &sdClock{at: epoch()}
	store := memory.New(clock)
	gov, err := rg.New(memstore.New(), clock.Now, rg.Policy{Limits: limits})
	if err != nil {
		t.Fatal(err)
	}
	providers := map[sources.Provider]app.Provider{
		sources.Greenhouse: &fakeProvider{},
		sources.Lever:      &fakeProvider{},
		sources.Ashby:      &fakeProvider{},
	}
	svc, err := sourcediscovery.New(sourcediscovery.Deps{
		Sources: store, Events: store, Providers: providers, Governor: gov, Clock: clock,
	}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return sdFixture{store: store, clock: clock, gov: gov, providers: providers, svc: svc}
}

func (f sdFixture) provider(p sources.Provider) *fakeProvider {
	return f.providers[p].(*fakeProvider)
}

func (f sdFixture) seedSource(t *testing.T, id string, state sources.State, enabled bool) sources.Source {
	t.Helper()
	provider, token, ok := splitID(id)
	if !ok {
		t.Fatalf("bad source id %q", id)
	}
	src := sources.Source{
		SourceID: id, Provider: provider, Token: token, CompanyID: "co-" + token, CompanyName: token,
		Host: "boards-api.greenhouse.io", Enabled: enabled, State: state, Priority: sources.Normal,
	}
	if err := f.store.PutSource(t.Context(), src, 0); err != nil {
		t.Fatal(err)
	}
	return src
}

func splitID(id string) (sources.Provider, string, bool) {
	for i := range id {
		if id[i] == ':' {
			return sources.Provider(id[:i]), id[i+1:], true
		}
	}
	return "", "", false
}

func TestProposeStoresPending(t *testing.T) {
	f := newSDFixture(t, sourcediscovery.Config{MaxPending: 200, MaxSources: 20})
	p, err := f.svc.Propose(t.Context(), "https://boards.greenhouse.io/acme")
	if err != nil {
		t.Fatal(err)
	}
	if p.Outcome != sourcediscovery.OutcomePending || p.SourceID != "greenhouse:acme" || p.State != sources.Pending {
		t.Fatalf("proposal = %+v", p)
	}
	src, err := f.store.GetSource(t.Context(), "greenhouse:acme")
	if err != nil {
		t.Fatal(err)
	}
	if src.Enabled || src.State != sources.Pending || src.Priority != sources.Normal || src.BaselineComplete {
		t.Errorf("candidate = %+v, want disabled pending normal with incomplete baseline", src)
	}
	if src.FailureCount != 0 || src.NextScheduledAt != nil {
		t.Errorf("fresh candidate = %+v, want no attempts and no backoff", src)
	}
}

func TestProposeRejectsInvalidCandidate(t *testing.T) {
	f := newSDFixture(t, sourcediscovery.Config{MaxPending: 200, MaxSources: 20})
	p, err := f.svc.Propose(t.Context(), "https://evil.example/acme")
	if err != nil {
		t.Fatal(err)
	}
	if p.Outcome != sourcediscovery.OutcomeInvalid || p.Reason == "" {
		t.Fatalf("proposal = %+v, want invalid with a reason", p)
	}
	page, err := f.store.ListSources(t.Context(), 100, "")
	if err != nil || len(page.Items) != 0 {
		t.Fatalf("sources = %+v %v, want none", page.Items, err)
	}
}

func TestProposeDeduplicatesAgainstEveryState(t *testing.T) {
	for _, state := range []sources.State{
		sources.Active, sources.Backoff, sources.Open, sources.HalfOpen, sources.Disabled,
		sources.Pending, sources.Validated, sources.Rejected,
	} {
		t.Run(string(state), func(t *testing.T) {
			f := newSDFixture(t, sourcediscovery.Config{MaxPending: 200, MaxSources: 20})
			f.seedSource(t, "greenhouse:acme", state, state == sources.Active)
			p, err := f.svc.Propose(t.Context(), "greenhouse:acme")
			if err != nil {
				t.Fatal(err)
			}
			if p.Outcome != sourcediscovery.OutcomeDuplicate || p.State != state {
				t.Fatalf("proposal = %+v, want duplicate of %s", p, state)
			}
			src, err := f.store.GetSource(t.Context(), "greenhouse:acme")
			if err != nil || src.State != state || src.Version != 1 {
				t.Fatalf("existing source changed: %+v %v", src, err)
			}
		})
	}
}

func TestProposeDeduplicatesRepeatSubmission(t *testing.T) {
	f := newSDFixture(t, sourcediscovery.Config{MaxPending: 200, MaxSources: 20})
	first, err := f.svc.Propose(t.Context(), "lever:acme")
	if err != nil || first.Outcome != sourcediscovery.OutcomePending {
		t.Fatalf("first = %+v %v", first, err)
	}
	second, err := f.svc.Propose(t.Context(), "https://jobs.lever.co/acme")
	if err != nil || second.Outcome != sourcediscovery.OutcomeDuplicate {
		t.Fatalf("second = %+v %v, want duplicate", second, err)
	}
	src, err := f.store.GetSource(t.Context(), "lever:acme")
	if err != nil || src.Version != 1 {
		t.Fatalf("repeat bumped the version: %+v %v", src, err)
	}
}

func TestProposeEnforcesPendingCap(t *testing.T) {
	f := newSDFixture(t, sourcediscovery.Config{MaxPending: 2, MaxSources: 20})
	for _, token := range []string{"one", "two"} {
		p, err := f.svc.Propose(t.Context(), "greenhouse:"+token)
		if err != nil || p.Outcome != sourcediscovery.OutcomePending {
			t.Fatalf("propose %s = %+v %v", token, p, err)
		}
	}
	p, err := f.svc.Propose(t.Context(), "greenhouse:three")
	if err != nil {
		t.Fatal(err)
	}
	if p.Outcome != sourcediscovery.OutcomeRefused || p.Reason == "" {
		t.Fatalf("proposal = %+v, want refused with a clear reason", p)
	}
	if _, err := f.store.GetSource(t.Context(), "greenhouse:three"); err == nil {
		t.Fatal("the refused candidate was stored")
	}
}

func TestProposeIdentityLowercasesAndNames(t *testing.T) {
	f := newSDFixture(t, sourcediscovery.Config{MaxPending: 200, MaxSources: 20})
	p, err := f.svc.ProposeIdentity(t.Context(), sources.Ashby, "AcmeCorp", "Acme Corp")
	if err != nil || p.Outcome != sourcediscovery.OutcomePending || p.SourceID != "ashby:acmecorp" {
		t.Fatalf("proposal = %+v %v", p, err)
	}
	src, err := f.store.GetSource(t.Context(), "ashby:acmecorp")
	if err != nil || src.CompanyName != "Acme Corp" || src.Token != "acmecorp" {
		t.Fatalf("candidate = %+v %v", src, err)
	}
}

func TestApproveActivatesValidatedCandidate(t *testing.T) {
	f := newSDFixture(t, sourcediscovery.Config{MaxPending: 200, MaxSources: 20})
	f.seedSource(t, "lever:acme", sources.Validated, false)
	p, err := f.svc.Approve(t.Context(), "lever:acme", "admin")
	if err != nil {
		t.Fatal(err)
	}
	if p.Outcome != sourcediscovery.OutcomeActivated || p.State != sources.Active {
		t.Fatalf("proposal = %+v, want activated", p)
	}
	src, err := f.store.GetSource(t.Context(), "lever:acme")
	if err != nil {
		t.Fatal(err)
	}
	if !src.Enabled || src.State != sources.Active || src.Priority != sources.Normal || src.BaselineComplete {
		t.Errorf("activated source = %+v, want enabled active normal with silent baseline", src)
	}
	if src.FailureCount != 0 || src.NextScheduledAt != nil {
		t.Errorf("activated source kept validation bookkeeping: %+v", src)
	}
	assertEventType(t, f.store, "source.discovered")
}

func TestApproveRequiresValidatedState(t *testing.T) {
	for _, state := range []sources.State{sources.Pending, sources.Rejected, sources.Active, sources.Disabled} {
		t.Run(string(state), func(t *testing.T) {
			f := newSDFixture(t, sourcediscovery.Config{MaxPending: 200, MaxSources: 20})
			f.seedSource(t, "lever:acme", state, state == sources.Active)
			p, err := f.svc.Approve(t.Context(), "lever:acme", "admin")
			if err != nil {
				t.Fatal(err)
			}
			if p.Outcome == sourcediscovery.OutcomeActivated {
				t.Fatalf("approved a %s candidate: %+v", state, p)
			}
			src, err := f.store.GetSource(t.Context(), "lever:acme")
			if err != nil || src.State != state {
				t.Fatalf("state changed: %+v %v", src, err)
			}
		})
	}
}

func TestApproveRespectsActiveSourceCap(t *testing.T) {
	f := newSDFixture(t, sourcediscovery.Config{MaxPending: 200, MaxSources: 1})
	f.seedSource(t, "greenhouse:existing", sources.Active, true)
	f.seedSource(t, "lever:acme", sources.Validated, false)
	p, err := f.svc.Approve(t.Context(), "lever:acme", "admin")
	if err != nil {
		t.Fatal(err)
	}
	if p.Outcome != sourcediscovery.OutcomeRefused {
		t.Fatalf("proposal = %+v, want refused at the active source cap", p)
	}
	src, err := f.store.GetSource(t.Context(), "lever:acme")
	if err != nil || src.State != sources.Validated || src.Enabled {
		t.Fatalf("candidate activated despite the cap: %+v %v", src, err)
	}
}

func TestRejectMarksRejectedAndEmits(t *testing.T) {
	f := newSDFixture(t, sourcediscovery.Config{MaxPending: 200, MaxSources: 20})
	f.seedSource(t, "lever:acme", sources.Validated, false)
	p, err := f.svc.Reject(t.Context(), "lever:acme", "admin", "not a match")
	if err != nil {
		t.Fatal(err)
	}
	if p.Outcome != sourcediscovery.OutcomeRejected || p.State != sources.Rejected {
		t.Fatalf("proposal = %+v, want rejected", p)
	}
	src, err := f.store.GetSource(t.Context(), "lever:acme")
	if err != nil || src.State != sources.Rejected || src.Enabled {
		t.Fatalf("candidate = %+v %v", src, err)
	}
	assertEventType(t, f.store, "source.failed")
}

func TestRejectIsIdempotent(t *testing.T) {
	f := newSDFixture(t, sourcediscovery.Config{MaxPending: 200, MaxSources: 20})
	f.seedSource(t, "lever:acme", sources.Rejected, false)
	p, err := f.svc.Reject(t.Context(), "lever:acme", "admin", "again")
	if err != nil {
		t.Fatal(err)
	}
	if p.Outcome != sourcediscovery.OutcomeDuplicate {
		t.Fatalf("proposal = %+v, want duplicate for an already rejected candidate", p)
	}
	src, err := f.store.GetSource(t.Context(), "lever:acme")
	if err != nil || src.Version != 1 {
		t.Fatalf("repeat rejection bumped the version: %+v %v", src, err)
	}
}

func jobWithURL(sourceID, applyURL, canonicalURL string) jobs.Job {
	return jobs.Job{
		JobID: "job-" + sourceID, ExternalID: "ext", SourceID: sourceID,
		OriginalApplicationURL: ptr(applyURL), CanonicalURL: ptr(canonicalURL),
	}
}

func TestRecordJobURLsProposesCrossBoardOnNextTick(t *testing.T) {
	f := newSDFixture(t, sourcediscovery.Config{MaxPending: 200, MaxSources: 20})
	f.provider(sources.Lever).err = fetchFailure(httpfetch.Transient)
	f.seedSource(t, "greenhouse:acme", sources.Active, true)
	f.svc.RecordJobURLs("greenhouse:acme", jobWithURL("greenhouse:acme", "https://jobs.lever.co/othercorp", "https://jobs.lever.co/othercorp"))
	if _, err := f.store.GetSource(t.Context(), "lever:othercorp"); err == nil {
		t.Fatal("recording a job URL stored a candidate outside a tick")
	}
	f.runStep(t, rg.Normal)
	src, err := f.store.GetSource(t.Context(), "lever:othercorp")
	if err != nil || src.State != sources.Pending || src.Enabled {
		t.Fatalf("cross-board candidate = %+v %v, want a pending disabled candidate after a NORMAL tick", src, err)
	}
	if _, err := f.store.GetSource(t.Context(), "greenhouse:acme"); err != nil {
		t.Fatalf("the job's own source was disturbed: %v", err)
	}
}

func TestRecordJobURLsSkipsOnlyTheOwnSource(t *testing.T) {
	f := newSDFixture(t, sourcediscovery.Config{MaxPending: 200, MaxSources: 20})
	f.provider(sources.Lever).err = fetchFailure(httpfetch.Transient)
	f.seedSource(t, "greenhouse:acme", sources.Active, true)
	f.svc.RecordJobURLs("greenhouse:acme", jobWithURL("greenhouse:acme", "https://jobs.lever.co/acme", "https://boards.greenhouse.io/acme"))
	f.runStep(t, rg.Normal)
	page, err := f.store.ListSources(t.Context(), 100, "")
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, 0, len(page.Items))
	for _, src := range page.Items {
		ids = append(ids, src.SourceID)
	}
	slices.Sort(ids)
	if !slices.Equal(ids, []string{"greenhouse:acme", "lever:acme"}) {
		t.Fatalf("sources = %v, want the own source and the same company's board on another provider", ids)
	}
}

func TestRecordJobURLsCapsInMemoryList(t *testing.T) {
	f := newSDFixture(t, sourcediscovery.Config{MaxIntakePerTick: 200, MaxPending: 200, MaxSources: 20})
	for i := range 150 {
		token := fmt.Sprintf("corp%03d", i)
		f.svc.RecordJobURLs("lever:own", jobWithURL("lever:own", "https://boards.greenhouse.io/"+token, ""))
	}
	f.runStep(t, rg.Normal)
	page, err := f.store.ListSources(t.Context(), 200, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 100 {
		t.Fatalf("stored %d candidates, want the in-memory list capped at 100", len(page.Items))
	}
}

func TestIntakeBoundPerTick(t *testing.T) {
	f := newSDFixture(t, sourcediscovery.Config{MaxIntakePerTick: 5, MaxPending: 200, MaxSources: 20})
	tokens := []string{"one", "two", "three", "four", "five", "six", "seven"}
	var lines []string
	for _, token := range tokens {
		lines = append(lines, "greenhouse:"+token)
	}
	f.svc.QueueFileLines(lines)
	f.runStep(t, rg.Normal)
	if got := countStored(t, f.store, tokens); got != 5 {
		t.Fatalf("after one tick %d candidates stored, want the intake bound of 5", got)
	}
	f.runStep(t, rg.Normal)
	if got := countStored(t, f.store, tokens); got != 7 {
		t.Fatalf("after two ticks %d candidates stored, want the remaining queue drained", got)
	}
}

func TestQueueUntouchedOutsideNormal(t *testing.T) {
	f := newSDFixture(t, sourcediscovery.Config{MaxPending: 200, MaxSources: 20})
	f.svc.QueueFileLines([]string{"greenhouse:one", "greenhouse:two"})
	f.svc.RecordJobURLs("lever:own", jobWithURL("lever:own", "https://jobs.ashbyhq.com/other", ""))
	for _, mode := range []rg.OperatingMode{rg.Optimized, rg.Restricted, rg.Critical, rg.Paused} {
		f.runStep(t, mode)
		page, err := f.store.ListSources(t.Context(), 100, "")
		if err != nil || len(page.Items) != 0 {
			t.Fatalf("%s stored candidates: %+v %v, want the queue untouched", mode, page.Items, err)
		}
	}
	f.runStep(t, rg.Normal)
	if got := countStored(t, f.store, []string{"one", "two"}); got != 2 {
		t.Fatalf("file candidates stored = %d, want 2 once NORMAL resumes", got)
	}
	if _, err := f.store.GetSource(t.Context(), "ashby:other"); err != nil {
		t.Fatalf("the queued job URL pair was lost outside NORMAL: %v", err)
	}
}

func TestProposeLeverEUHost(t *testing.T) {
	f := newSDFixture(t, sourcediscovery.Config{MaxPending: 200, MaxSources: 20})
	prop, err := f.svc.Propose(t.Context(), "https://jobs.eu.lever.co/aurora")
	if err != nil || prop.Outcome != sourcediscovery.OutcomePending {
		t.Fatalf("Propose = %+v, %v", prop, err)
	}
	src, err := f.store.GetSource(t.Context(), "lever:aurora")
	if err != nil {
		t.Fatal(err)
	}
	if src.Host != "api.eu.lever.co" {
		t.Fatalf("Host = %q, want api.eu.lever.co", src.Host)
	}
}

func countStored(t *testing.T, store *memory.Store, tokens []string) int {
	t.Helper()
	count := 0
	for _, token := range tokens {
		if _, err := store.GetSource(t.Context(), "greenhouse:"+token); err == nil {
			count++
		}
	}
	return count
}

func assertEventType(t *testing.T, store *memory.Store, want string) {
	t.Helper()
	page, err := store.ListEvents(t.Context(), "", 100, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range page.Items {
		if string(e.Type) == want {
			return
		}
	}
	t.Fatalf("no %s event in %+v", want, page.Items)
}
