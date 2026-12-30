package bot_test

import (
	"strings"
	"testing"

	"github.com/LESdylan/automate/internal/domain/sources"
)

func TestAddCompany(t *testing.T) {
	for _, tc := range []struct {
		name        string
		text        string
		wantSource  string
		wantCompany string
		wantReply   []string
		wantVersion int64
		fresh       bool
	}{
		{
			name: "with a name", text: "/addcompany greenhouse orbitlabs Orbit Labs",
			wantSource: "greenhouse:orbitlabs", wantCompany: "Orbit Labs", wantVersion: 1, fresh: true,
			wantReply: []string{"greenhouse:orbitlabs", "Orbit Labs", "baseline"},
		},
		{
			name: "without a name", text: "/addcompany lever orbitboard",
			wantSource: "lever:orbitboard", wantCompany: "orbitboard", wantVersion: 1, fresh: true,
			wantReply: []string{"lever:orbitboard"},
		},
		{
			name: "token is lowercased in the identity", text: "/addcompany ashby OrbitBoard",
			wantSource: "ashby:orbitboard", wantCompany: "OrbitBoard", wantVersion: 1, fresh: true,
			wantReply: []string{"ashby:orbitboard"},
		},
		{
			name: "multi word name", text: "/addcompany greenhouse orbitworkshop Orbit Workshop Ltd",
			wantSource: "greenhouse:orbitworkshop", wantCompany: "Orbit Workshop Ltd", wantVersion: 1, fresh: true,
			wantReply: []string{"Orbit Workshop Ltd"},
		},
		{
			name: "already tracked", text: "/addcompany greenhouse orbit",
			wantSource: sourceID, wantCompany: companyLabel, wantVersion: 1,
			wantReply: []string{"already tracked"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newBotFixture(t)
			got := f.command(t, tc.text)
			for _, want := range tc.wantReply {
				if !strings.Contains(got, want) {
					t.Errorf("reply %q is missing %q", got, want)
				}
			}
			assertAddedSource(t, f, tc.wantSource, tc.wantCompany, tc.wantVersion, tc.fresh)
		})
	}
}

func assertAddedSource(t *testing.T, f botFixture, wantSource, wantCompany string, wantVersion int64, fresh bool) {
	t.Helper()
	source, err := f.store.GetSource(t.Context(), wantSource)
	if err != nil {
		t.Fatalf("source %s: %v", wantSource, err)
	}
	if source.Version != wantVersion || !source.Enabled || source.State != sources.Active {
		t.Errorf("source = %+v", source)
	}
	if source.CompanyName != wantCompany {
		t.Errorf("company name = %q, want %q", source.CompanyName, wantCompany)
	}
	company, err := f.store.GetCompany(t.Context(), source.CompanyID)
	if err != nil {
		t.Fatal(err)
	}
	if company.Name == "" {
		t.Errorf("company = %+v", company)
	}
	if !fresh {
		return
	}
	if source.BaselineComplete {
		t.Error("a new source must start with a pending baseline")
	}
	if source.LastSuccessfulAt != nil || source.LastAttemptedAt != nil {
		t.Error("the command fetched the board itself")
	}
	if company.Name != wantCompany {
		t.Errorf("company = %+v, want name %q", company, wantCompany)
	}
}

func TestAddCompanyRejectsInvalidInput(t *testing.T) {
	for _, tc := range []struct {
		name      string
		text      string
		wantReply string
	}{
		{name: "no arguments", text: "/addcompany", wantReply: "Usage"},
		{name: "provider only", text: "/addcompany greenhouse", wantReply: "Usage"},
		{name: "unknown provider", text: "/addcompany workday orbit", wantReply: "provider"},
		{name: "empty provider", text: "/addcompany  orbit", wantReply: "Usage"},
		{name: "token with a slash", text: "/addcompany greenhouse or/bit", wantReply: "token"},
		{name: "token with a dot", text: "/addcompany greenhouse orbit.example", wantReply: "token"},
		{name: "token too long", text: "/addcompany greenhouse " + strings.Repeat("a", 65), wantReply: "token"},
		{name: "url instead of a token", text: "/addcompany greenhouse https://orbit.example/jobs", wantReply: "token"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newBotFixture(t)
			got := f.command(t, tc.text)
			if !strings.Contains(strings.ToLower(got), strings.ToLower(tc.wantReply)) {
				t.Errorf("reply %q is missing %q", got, tc.wantReply)
			}
			page, err := f.store.ListSources(t.Context(), 100, "")
			if err != nil {
				t.Fatal(err)
			}
			if len(page.Items) != 1 || page.Items[0].SourceID != sourceID {
				t.Errorf("sources = %+v, want only the seeded one", page.Items)
			}
		})
	}
}

func TestAddCompanyDoesNotRefetchAnExistingBoard(t *testing.T) {
	f := newBotFixture(t)
	before, err := f.store.GetSource(t.Context(), sourceID)
	if err != nil {
		t.Fatal(err)
	}
	f.command(t, "/addcompany greenhouse orbit New Name")
	after, err := f.store.GetSource(t.Context(), sourceID)
	if err != nil {
		t.Fatal(err)
	}
	if before.Version != after.Version || before.CompanyName != after.CompanyName || !after.BaselineComplete {
		t.Errorf("existing source changed: %+v -> %+v", before, after)
	}
}

func TestRemoveCompany(t *testing.T) {
	for _, tc := range []struct {
		name      string
		text      string
		wantReply string
		wantState sources.State
		enabled   bool
	}{
		{name: "tracked", text: "/removecompany greenhouse orbit", wantReply: "Disabled", wantState: sources.Disabled},
		{name: "unknown", text: "/removecompany lever orbit", wantReply: "not tracked"},
		{name: "invalid provider", text: "/removecompany workday orbit", wantReply: "provider"},
		{name: "invalid token", text: "/removecompany greenhouse or/bit", wantReply: "token"},
		{name: "no arguments", text: "/removecompany", wantReply: "Usage"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newBotFixture(t)
			got := f.command(t, tc.text)
			if !strings.Contains(strings.ToLower(got), strings.ToLower(tc.wantReply)) {
				t.Errorf("reply %q is missing %q", got, tc.wantReply)
			}
			assertRemovedSource(t, f, tc.wantState, tc.enabled)
		})
	}
}

func assertRemovedSource(t *testing.T, f botFixture, wantState sources.State, enabled bool) {
	t.Helper()
	source, err := f.store.GetSource(t.Context(), sourceID)
	if err != nil {
		t.Fatal(err)
	}
	if wantState == "" {
		if !source.Enabled || source.State != sources.Active {
			t.Errorf("an invalid request changed the source: %+v", source)
		}
		return
	}
	if source.State != wantState || source.Enabled != enabled {
		t.Errorf("source = %+v", source)
	}
	if !source.BaselineComplete || source.LastSuccessfulAt == nil {
		t.Error("disabling dropped the sync history")
	}
	members, err := f.store.ListMemberships(t.Context(), sourceID, 100, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(members.Items) != 2 {
		t.Errorf("memberships = %d, want the history kept", len(members.Items))
	}
}

func TestRemoveCompanyIsIdempotent(t *testing.T) {
	f := newBotFixture(t)
	f.command(t, "/removecompany greenhouse orbit")
	first, err := f.store.GetSource(t.Context(), sourceID)
	if err != nil {
		t.Fatal(err)
	}
	f.command(t, "/removecompany greenhouse orbit")
	second, err := f.store.GetSource(t.Context(), sourceID)
	if err != nil {
		t.Fatal(err)
	}
	if first.Version != second.Version || second.State != sources.Disabled || second.Enabled {
		t.Errorf("repeat changed the source: %+v -> %+v", first, second)
	}
}

func TestCompaniesListsTrackedBoards(t *testing.T) {
	f := newBotFixture(t)
	f.command(t, "/addcompany lever orbit Orbit Labs")
	got := f.command(t, "/companies")
	if !strings.Contains(got, "greenhouse:orbit") || !strings.Contains(got, "lever:orbit") || !strings.Contains(got, "Orbit Labs") {
		t.Errorf("reply %q", got)
	}
	f.command(t, "/removecompany lever orbit")
	got = f.command(t, "/companies")
	if strings.Contains(got, "lever:orbit") {
		t.Errorf("a disabled board is still listed as tracked: %q", got)
	}
}

func TestAddCompanyNameIsEscapedAndLimited(t *testing.T) {
	f := newBotFixture(t)
	f.cfg.ArgumentLimit = 12
	got := f.command(t, "/addcompany greenhouse evilboard <b>Evil</b> "+strings.Repeat("n", 40))
	if strings.Contains(got, "<b>") {
		t.Errorf("reply carries unescaped markup: %q", got)
	}
	source, err := f.store.GetSource(t.Context(), "greenhouse:evilboard")
	if err != nil {
		t.Fatal(err)
	}
	if len(source.CompanyName) > 12 {
		t.Errorf("company name is %d characters, want at most 12", len(source.CompanyName))
	}
}
