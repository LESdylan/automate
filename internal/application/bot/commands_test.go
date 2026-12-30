package bot_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/application/bot"
	"github.com/LESdylan/automate/internal/application/tick"
	"github.com/LESdylan/automate/internal/domain/applications"
	"github.com/LESdylan/automate/internal/domain/sources"
	"github.com/LESdylan/automate/internal/infrastructure/memory"
	"github.com/LESdylan/automate/internal/infrastructure/telegram"
	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
)

func TestCommands(t *testing.T) {
	for _, tc := range []struct {
		name   string
		text   string
		want   []string
		absent []string
	}{
		{name: "start", text: "/start", want: []string{"/help", "/latest", "/top", "/saved", "/applied", "/preferences", "/companies", "/addcompany", "/removecompany", "/sources", "/stats", "/health", "/budget", "/pause", "/resume"}},
		{name: "help", text: "/help", want: []string{"/latest", "/addcompany &lt;provider&gt; &lt;token&gt;", "/pause [reason]"}},
		{name: "latest", text: "/latest", want: []string{"Latest matches", "Backend Engineer", "50/100"}},
		{name: "top", text: "/top", want: []string{"Top matches", "Platform Engineer", "90/100"}},
		{name: "saved", text: "/saved", want: []string{"Saved jobs", "Backend Engineer"}, absent: []string{"Platform Engineer"}},
		{name: "applied", text: "/applied", want: []string{"Applied jobs", "Platform Engineer"}, absent: []string{"Backend Engineer"}},
		{name: "preferences", text: "/preferences", want: []string{"Preferences", "Alerts: enabled", "Threshold: 60", "paris", "remote", "seniority"}},
		{name: "companies", text: "/companies", want: []string{"Tracked companies", companyLabel, sourceID}},
		{name: "sources", text: "/sources", want: []string{"Sources", sourceID, "state: active", "baseline: complete", "last success: 2026-01-01T11:00:00Z", "next attempt: 2026-01-01T13:00:00Z", "failures: 0"}},
		{name: "stats", text: "/stats", want: []string{"Stats", "jobs: 2", "matches: 2", "notifications: 1", "applications: 2"}},
		{name: "health", text: "/health", want: []string{"Health", "mode: NORMAL", "paused: false", "last tick: 2026-01-01T11:59:00Z", "breaker open: none"}},
		{name: "budget", text: "/budget", want: []string{"Budget", "mode: NORMAL", "scheduler_invocations: used 1, claimed 1, limit 14000000, 0.0%"}},
		{name: "pause", text: "/pause maintenance window", want: []string{"Paused", "maintenance window"}},
		{name: "pause without reason", text: "/pause", want: []string{"Paused"}},
		{name: "resume", text: "/resume", want: []string{"Resumed"}},
		{name: "unknown", text: "/doesnotexist", want: []string{"/help", "/latest"}},
		{name: "plain text", text: "hello there", want: []string{"/help", "/latest"}},
		{name: "command with bot suffix", text: "/HELP@jobradar_bot", want: []string{"/latest", "/addcompany"}},
		{name: "surrounding spaces", text: "  /help  ", want: []string{"/latest"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newBotFixture(t)
			got := f.command(t, tc.text)
			assertReplyMatches(t, got, tc.want, tc.absent)
			if len(f.messenger.acknowledgements()) != 0 {
				t.Errorf("a command acknowledged a callback: %+v", f.messenger.acknowledgements())
			}
		})
	}
}

func assertReplyMatches(t *testing.T, got string, want, absent []string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Errorf("reply %q is missing %q", got, w)
		}
	}
	for _, a := range absent {
		if strings.Contains(got, a) {
			t.Errorf("reply %q must not contain %q", got, a)
		}
	}
}

func TestPauseAndResumeReachControl(t *testing.T) {
	for _, tc := range []struct {
		name        string
		text        string
		wantReason  string
		wantPauses  int
		wantResumes int
	}{
		{name: "pause with reason", text: "/pause disk full", wantReason: "disk full", wantPauses: 1},
		{name: "pause without reason", text: "/pause", wantPauses: 1},
		{name: "resume", text: "/resume", wantResumes: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newBotFixture(t)
			f.command(t, tc.text)
			assertControlCalls(t, f, tc.wantPauses, tc.wantResumes, tc.wantReason)
		})
	}
}

func assertControlCalls(t *testing.T, f botFixture, wantPauses, wantResumes int, wantReason string) {
	t.Helper()
	if len(f.control.pauses) != wantPauses || len(f.control.resumes) != wantResumes {
		t.Fatalf("pauses = %+v, resumes = %v", f.control.pauses, f.control.resumes)
	}
	if wantPauses == 1 {
		call := f.control.pauses[0]
		if call.actor != "1001" {
			t.Errorf("actor = %q, want the Telegram user ID", call.actor)
		}
		if wantReason != "" && call.reason != wantReason {
			t.Errorf("reason = %q, want %q", call.reason, wantReason)
		}
		if wantReason == "" && strings.TrimSpace(call.reason) == "" {
			t.Error("a pause without a reason must still record one")
		}
	}
	if wantResumes == 1 && f.control.resumes[0] != "1001" {
		t.Errorf("actor = %q", f.control.resumes[0])
	}
}

func TestControlFailuresAreReported(t *testing.T) {
	for _, tc := range []struct {
		name string
		text string
		fail bool
	}{
		{name: "pause refused", text: "/pause", fail: true},
		{name: "resume refused", text: "/resume", fail: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newBotFixture(t)
			f.control.pauseErr = errors.New("unreliable accounting")
			f.control.resumeErr = errors.New("unsafe resume")
			got := f.command(t, tc.text)
			if !strings.Contains(got, "failed") {
				t.Errorf("reply %q does not report the failure", got)
			}
			if strings.Contains(got, "unreliable accounting") && tc.text == "/resume" {
				t.Errorf("reply leaked the wrong cause: %q", got)
			}
		})
	}
}

func TestLatestAndTopOrderAndLimit(t *testing.T) {
	f := newBotFixture(t)
	for i := range 7 {
		id := strings.Repeat(string(rune('c'+i)), 32)
		seedJob(t, f.store, id, "Role "+string(rune('c'+i)), epoch().Add(-time.Duration(i+3)*time.Hour))
		seedMatch(t, f.store, id, float64(10+i), epoch().Add(-time.Duration(i+3)*time.Hour))
	}
	latest := f.command(t, "/latest")
	top := f.command(t, "/top")
	if strings.Index(latest, jobA) > strings.Index(latest, jobB) {
		t.Errorf("latest is not newest first: %q", latest)
	}
	if strings.Index(top, jobB) > strings.Index(top, jobA) {
		t.Errorf("top is not highest first: %q", top)
	}
	if n := strings.Count(latest, "/100"); n != 5 {
		t.Errorf("latest listed %d matches, want 5: %q", n, latest)
	}
	if n := strings.Count(top, "/100"); n != 5 {
		t.Errorf("top listed %d matches, want 5: %q", n, top)
	}
	if strings.Contains(latest, "Role i") {
		t.Errorf("latest kept the oldest match beyond the limit: %q", latest)
	}
	if strings.Contains(top, "Role c") {
		t.Errorf("top kept the lowest score beyond the limit: %q", top)
	}
}

func TestEmptyLists(t *testing.T) {
	for _, tc := range []struct {
		text string
		want string
	}{
		{text: "/latest", want: "No matches"},
		{text: "/top", want: "No matches"},
		{text: "/saved", want: "No saved jobs"},
		{text: "/applied", want: "No applied jobs"},
		{text: "/companies", want: "No companies"},
		{text: "/sources", want: "No sources"},
		{text: "/stats", want: "jobs: 0"},
	} {
		t.Run(tc.text, func(t *testing.T) {
			f := newBotFixture(t)
			store := memory.New(f.clock)
			seedUser(t, store)
			f = f.withStore(store)
			got := f.command(t, tc.text)
			if !strings.Contains(got, tc.want) {
				t.Errorf("reply %q is missing %q", got, tc.want)
			}
		})
	}
}

func TestPreferencesAreReadOnly(t *testing.T) {
	f := newBotFixture(t)
	before, err := f.store.GetPreferences(t.Context(), domainUser)
	if err != nil {
		t.Fatal(err)
	}
	f.command(t, "/preferences")
	after, err := f.store.GetPreferences(t.Context(), domainUser)
	if err != nil {
		t.Fatal(err)
	}
	if before.Version != after.Version || before.Threshold != after.Threshold || before.AlertsEnabled != after.AlertsEnabled {
		t.Errorf("preferences changed: %+v -> %+v", before, after)
	}
}

func TestPreferencesUnknownValuesAreNotInvented(t *testing.T) {
	f := newBotFixture(t)
	store := memory.New(f.clock)
	seedUser(t, store)
	prefs, err := store.GetPreferences(t.Context(), domainUser)
	if err != nil {
		t.Fatal(err)
	}
	prefs.Locations, prefs.RemotePolicies, prefs.EmploymentTypes = nil, nil, nil
	if err := store.PutPreferences(t.Context(), prefs, prefs.Version); err != nil {
		t.Fatal(err)
	}
	f = f.withStore(store)
	got := f.command(t, "/preferences")
	if !strings.Contains(got, "not stated") {
		t.Errorf("unknown preferences are not labelled: %q", got)
	}
	if strings.Contains(got, "paris") {
		t.Errorf("a removed preference is still shown: %q", got)
	}
}

func TestSourcesReportUnknownTimesAndBreaker(t *testing.T) {
	f := newBotFixture(t)
	source, err := f.store.GetSource(t.Context(), sourceID)
	if err != nil {
		t.Fatal(err)
	}
	source.LastSuccessfulAt, source.NextScheduledAt = nil, nil
	source.State, source.FailureCount = sources.Open, 5
	if err := f.store.PutSource(t.Context(), source, source.Version); err != nil {
		t.Fatal(err)
	}
	got := f.command(t, "/sources")
	if !strings.Contains(got, "state: open") || !strings.Contains(got, "failures: 5") {
		t.Errorf("reply %q", got)
	}
	if strings.Count(got, "not stated") < 2 {
		t.Errorf("unknown times are not labelled: %q", got)
	}
	health := f.command(t, "/health")
	if !strings.Contains(health, "breaker open: "+sourceID) {
		t.Errorf("health does not list the open breaker: %q", health)
	}
}

func TestHealthReportsPause(t *testing.T) {
	f := newBotFixture(t)
	if err := f.governor.Pause(t.Context(), "disk full", "admin"); err != nil {
		t.Fatal(err)
	}
	got := f.command(t, "/health")
	if !strings.Contains(got, "paused: true") || !strings.Contains(got, "mode: PAUSED") {
		t.Errorf("reply %q", got)
	}
}

func TestBudgetPercentageFormula(t *testing.T) {
	f := newBotFixture(t)
	reserve(t, f.governor, "extra-ticks", rg.ResourceCost{"scheduler_invocations": 1_399_999})
	got := f.command(t, "/budget")
	if !strings.Contains(got, "used 1400000") || !strings.Contains(got, "10.0%") {
		t.Errorf("reply %q does not show 100 x 1400000 / 14000000 = 10.0%%", got)
	}
}

func TestStatsCountNotificationsAndApplications(t *testing.T) {
	f := newBotFixture(t)
	ctx := t.Context()
	existing, err := f.store.GetApplication(ctx, domainUser, jobA)
	if err != nil {
		t.Fatal(err)
	}
	updated, err := applications.TransitionBy(existing, applications.Ignored, epoch().Add(-10*time.Minute), "1001", "extra/ignore")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.PutApplication(ctx, updated, existing.Version); err != nil {
		t.Fatal(err)
	}
	got := f.command(t, "/stats")
	if !strings.Contains(got, "applications: 2") {
		t.Errorf("a second transition must not add an application: %q", got)
	}
	if !strings.Contains(got, "notifications: 1") {
		t.Errorf("reply %q", got)
	}
}

func TestCommandSendFailureSurfaces(t *testing.T) {
	f := newBotFixture(t)
	f.messenger.sendErr = errors.New("telegram unavailable")
	f.messenger.updates = []app.Update{{ID: 1, UserID: allowedUser, ChatID: allowedUser, Text: "/help"}}
	step := bot.New(f.deps, f.cfg)
	if err := step.Run(t.Context(), &tick.Run{Mode: rg.Normal}); err == nil {
		t.Fatal("expected the send error to surface")
	}
	if got := f.state.recorded(); len(got) != 0 {
		t.Errorf("the offset advanced past an unanswered command: %v", got)
	}
}

func TestRefusedReplyDoesNotBlockLaterCommands(t *testing.T) {
	f := newBotFixture(t)
	f.messenger.sendErr = &telegram.Error{Method: "sendMessage", Code: 400, Description: "Bad Request: chat not found"}
	f.messenger.updates = []app.Update{
		{ID: 1, UserID: allowedUser, ChatID: allowedUser, Text: "/help"},
		{ID: 2, UserID: allowedUser, ChatID: allowedUser, Text: "/help"},
	}
	step := bot.New(f.deps, f.cfg)
	if err := step.Run(t.Context(), &tick.Run{Mode: rg.Normal}); err != nil {
		t.Fatalf("a reply Telegram refuses for good must not fail the step: %v", err)
	}
	if got := f.state.recorded(); len(got) != 2 || got[1] != 3 {
		t.Errorf("the offset must pass both updates: %v", got)
	}
}
