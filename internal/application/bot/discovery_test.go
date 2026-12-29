package bot_test

import (
	"strings"
	"testing"

	app "github.com/univers42/jobRadar42/internal/application"
	"github.com/univers42/jobRadar42/internal/application/sourcediscovery"
	"github.com/univers42/jobRadar42/internal/domain/sources"
)

func (f botFixture) withDiscovery(t *testing.T, admins []int64) botFixture {
	t.Helper()
	svc, err := sourcediscovery.New(sourcediscovery.Deps{
		Sources: f.store, Events: f.store,
		Providers: map[sources.Provider]app.Provider{}, Governor: f.governor, Clock: f.clock,
	}, sourcediscovery.Config{MaxPending: 200, MaxSources: 20})
	if err != nil {
		t.Fatal(err)
	}
	f.deps.Discovery = svc
	f.cfg.AdminUserIDs = admins
	return f
}

func (f botFixture) seedCandidate(t *testing.T, id string, state sources.State) {
	t.Helper()
	provider, token, ok := splitSourceID(id)
	if !ok {
		t.Fatalf("bad id %q", id)
	}
	src := sources.Source{
		SourceID: id, Provider: provider, Token: token, CompanyID: "co-" + token, CompanyName: token,
		Host: "boards-api.greenhouse.io", Enabled: false, State: state, Priority: sources.Normal,
	}
	if err := f.store.PutSource(t.Context(), src, 0); err != nil {
		t.Fatal(err)
	}
}

func splitSourceID(id string) (sources.Provider, string, bool) {
	for i := range id {
		if id[i] == ':' {
			return sources.Provider(id[:i]), id[i+1:], true
		}
	}
	return "", "", false
}

func TestSuggestStoresPendingForAllowedUser(t *testing.T) {
	f := newBotFixture(t).withDiscovery(t, nil)
	got := f.command(t, "/suggest https://boards.greenhouse.io/newcorp")
	if !strings.Contains(got, "greenhouse:newcorp") || !strings.Contains(strings.ToLower(got), "pending") {
		t.Fatalf("reply %q, want the pending candidate id", got)
	}
	src, err := f.store.GetSource(t.Context(), "greenhouse:newcorp")
	if err != nil || src.State != sources.Pending || src.Enabled {
		t.Fatalf("candidate = %+v %v, want pending and disabled", src, err)
	}
}

func TestSuggestAcceptsProviderToken(t *testing.T) {
	f := newBotFixture(t).withDiscovery(t, nil)
	got := f.command(t, "/suggest lever:newcorp")
	if !strings.Contains(got, "lever:newcorp") {
		t.Fatalf("reply %q", got)
	}
	if _, err := f.store.GetSource(t.Context(), "lever:newcorp"); err != nil {
		t.Fatalf("candidate not stored: %v", err)
	}
}

func TestSuggestRejectsInvalidCandidate(t *testing.T) {
	f := newBotFixture(t).withDiscovery(t, nil)
	got := f.command(t, "/suggest https://evil.example/newcorp")
	if !strings.Contains(strings.ToLower(got), "rejected") {
		t.Fatalf("reply %q, want a rejection", got)
	}
	page, err := f.store.ListSources(t.Context(), 100, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, src := range page.Items {
		if src.SourceID != sourceID {
			t.Fatalf("an invalid candidate was stored: %+v", src)
		}
	}
}

func TestSuggestUsageWithoutArgument(t *testing.T) {
	f := newBotFixture(t).withDiscovery(t, nil)
	got := f.command(t, "/suggest")
	if !strings.Contains(strings.ToLower(got), "usage") {
		t.Fatalf("reply %q, want usage", got)
	}
}

func TestSuggestDuplicate(t *testing.T) {
	f := newBotFixture(t).withDiscovery(t, nil)
	f.command(t, "/suggest greenhouse:newcorp")
	got := f.command(t, "/suggest greenhouse:newcorp")
	if !strings.Contains(strings.ToLower(got), "already") {
		t.Fatalf("reply %q, want already known", got)
	}
}

func TestNonAdminCannotApprove(t *testing.T) {
	f := newBotFixture(t).withDiscovery(t, []int64{9999})
	f.seedCandidate(t, "lever:newcorp", sources.Validated)
	got := f.command(t, "/approve lever:newcorp")
	if !strings.Contains(strings.ToLower(got), "admin") {
		t.Fatalf("reply %q, want an admin-only refusal", got)
	}
	src, err := f.store.GetSource(t.Context(), "lever:newcorp")
	if err != nil || src.State != sources.Validated || src.Enabled {
		t.Fatalf("non-admin activated the candidate: %+v %v", src, err)
	}
}

func TestSuggestFromNonAdminStoresPendingButCannotActivate(t *testing.T) {
	f := newBotFixture(t).withDiscovery(t, []int64{9999})
	f.command(t, "/suggest greenhouse:newcorp")
	src, err := f.store.GetSource(t.Context(), "greenhouse:newcorp")
	if err != nil || src.State != sources.Pending {
		t.Fatalf("candidate = %+v %v, want pending", src, err)
	}
	f.command(t, "/approve greenhouse:newcorp")
	src, err = f.store.GetSource(t.Context(), "greenhouse:newcorp")
	if err != nil || src.Enabled || src.State == sources.Active {
		t.Fatalf("a non-admin activated the candidate: %+v %v", src, err)
	}
}

func TestAdminApproveActivatesValidated(t *testing.T) {
	f := newBotFixture(t).withDiscovery(t, []int64{allowedUser})
	f.seedCandidate(t, "lever:newcorp", sources.Validated)
	got := f.command(t, "/approve lever:newcorp")
	if !strings.Contains(strings.ToLower(got), "activated") {
		t.Fatalf("reply %q, want activated", got)
	}
	src, err := f.store.GetSource(t.Context(), "lever:newcorp")
	if err != nil || src.State != sources.Active || !src.Enabled || src.BaselineComplete {
		t.Fatalf("candidate = %+v %v, want active enabled with silent baseline", src, err)
	}
}

func TestAdminRejectMarksRejected(t *testing.T) {
	f := newBotFixture(t).withDiscovery(t, []int64{allowedUser})
	f.seedCandidate(t, "lever:newcorp", sources.Validated)
	got := f.command(t, "/reject lever:newcorp not relevant")
	if !strings.Contains(strings.ToLower(got), "rejected") {
		t.Fatalf("reply %q, want rejected", got)
	}
	src, err := f.store.GetSource(t.Context(), "lever:newcorp")
	if err != nil || src.State != sources.Rejected || src.Enabled {
		t.Fatalf("candidate = %+v %v, want rejected disabled", src, err)
	}
}

func TestNonAdminCannotReject(t *testing.T) {
	f := newBotFixture(t).withDiscovery(t, []int64{9999})
	f.seedCandidate(t, "lever:newcorp", sources.Validated)
	got := f.command(t, "/reject lever:newcorp")
	if !strings.Contains(strings.ToLower(got), "admin") {
		t.Fatalf("reply %q, want admin-only refusal", got)
	}
	src, err := f.store.GetSource(t.Context(), "lever:newcorp")
	if err != nil || src.State != sources.Validated {
		t.Fatalf("non-admin rejected the candidate: %+v %v", src, err)
	}
}

func TestSourcesListsCandidatesForAdminsOnly(t *testing.T) {
	f := newBotFixture(t).withDiscovery(t, []int64{allowedUser})
	f.seedCandidate(t, "lever:pendingcorp", sources.Pending)
	f.seedCandidate(t, "ashby:validatedcorp", sources.Validated)
	f.seedCandidate(t, "greenhouse:rejectedcorp", sources.Rejected)
	got := f.command(t, "/sources")
	if !strings.Contains(got, "lever:pendingcorp") || !strings.Contains(got, "ashby:validatedcorp") {
		t.Fatalf("admin reply %q, want pending and validated candidates", got)
	}
	if strings.Contains(got, "greenhouse:rejectedcorp") {
		t.Fatalf("admin reply %q must not list rejected candidates", got)
	}
	if !strings.Contains(got, sourceID) {
		t.Fatalf("admin reply %q must still list real sources", got)
	}

	nonAdmin := newBotFixture(t).withDiscovery(t, []int64{9999})
	nonAdmin.seedCandidate(t, "lever:pendingcorp", sources.Pending)
	got = nonAdmin.command(t, "/sources")
	if strings.Contains(got, "lever:pendingcorp") {
		t.Fatalf("non-admin reply %q must not list candidates", got)
	}
	if !strings.Contains(got, sourceID) {
		t.Fatalf("non-admin reply %q must still list real sources", got)
	}
}

func TestCandidateCommandsWithoutDiscoveryConfigured(t *testing.T) {
	for _, admins := range [][]int64{nil, {allowedUser}} {
		for _, text := range []string{"/suggest greenhouse:newcorp", "/approve greenhouse:newcorp", "/reject greenhouse:newcorp"} {
			f := newBotFixture(t)
			f.cfg.AdminUserIDs = admins
			if got := f.command(t, text); got != "Source discovery is not configured." {
				t.Errorf("%s with admins %v: reply %q, want the not-configured notice", text, admins, got)
			}
		}
	}
}
