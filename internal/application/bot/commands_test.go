package bot_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/application/bot"
	"github.com/LESdylan/automate/internal/application/tick"
	"github.com/LESdylan/automate/internal/domain/applications"
	"github.com/LESdylan/automate/internal/domain/candidates"
	"github.com/LESdylan/automate/internal/domain/jobs"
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
		{name: "help", text: "/help", want: []string{"/latest", "/addcompany &lt;url or provider token&gt;", "/pause [reason]"}},
		{name: "latest", text: "/latest", want: []string{"Latest matches", "Platform Engineer", "90/100", ", posted today"}},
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
		seedMatch(t, f.store, id, float64(70+i), epoch().Add(-time.Duration(i+3)*time.Hour))
	}
	latest := f.command(t, "/latest")
	top := f.command(t, "/top")
	if strings.Contains(latest, jobA) || strings.Contains(top, jobA) {
		t.Errorf("below-threshold jobA should be excluded: latest=%q top=%q", latest, top)
	}
	if strings.Index(latest, jobB) > strings.Index(latest, strings.Repeat("c", 32)) {
		t.Errorf("latest is not newest first: %q", latest)
	}
	if strings.Index(top, jobB) > strings.Index(top, strings.Repeat("i", 32)) {
		t.Errorf("top is not highest first: %q", top)
	}
	if n := strings.Count(latest, "/100"); n != 5 {
		t.Errorf("latest listed %d matches, want 5: %q", n, latest)
	}
	if n := strings.Count(top, "/100"); n != 5 {
		t.Errorf("top listed %d matches, want 5: %q", n, top)
	}
	if strings.Contains(latest, "Role g") {
		t.Errorf("latest kept the oldest match beyond the limit: %q", latest)
	}
	if strings.Contains(top, "Role c") {
		t.Errorf("top kept the lowest score beyond the limit: %q", top)
	}
}

type countingJobStore struct {
	app.JobStore
	gets map[string]int
}

func (c *countingJobStore) GetJob(ctx context.Context, jobID string) (jobs.Job, error) {
	c.gets[jobID]++
	return c.JobStore.GetJob(ctx, jobID)
}

func TestMatchListFiltersAndCapsLoads(t *testing.T) {
	f := newBotFixture(t)
	f.cfg.ListLimit = 2
	f.cfg.MaxPostingAgeDays = 30
	store := memory.New(f.clock)
	seedUser(t, store)
	f = f.withStore(store)
	counter := &countingJobStore{JobStore: store, gets: make(map[string]int)}
	f.deps.Jobs = counter

	oldTime := epoch().Add(-31 * 24 * time.Hour)
	twoDaysAgo := epoch().Add(-48 * time.Hour)
	oneDayAgo := epoch().Add(-24 * time.Hour)

	seedJob := func(id, title string, status jobs.Status, pub time.Time, score float64, rejected bool, matchedAt time.Time) {
		seedMatchListJob(t, store, matchListSeed{id: id, title: title, status: status, pub: pub, score: score, rejected: rejected, matchedAt: matchedAt})
	}

	seedJob("job-rejected", "Rejected Role", jobs.Active, oneDayAgo, 95, true, epoch().Add(-1*time.Minute))
	seedJob("job-low", "Low Score Role", jobs.Active, oneDayAgo, 59, false, epoch().Add(-2*time.Minute))
	seedJob("job-expired", "Expired Role", jobs.Expired, oneDayAgo, 90, false, epoch().Add(-3*time.Minute))
	seedJob("job-old", "Old Role", jobs.Active, oldTime, 90, false, epoch().Add(-4*time.Minute))
	seedJob("job-older-open", "Older Open", jobs.Active, twoDaysAgo, 80, false, epoch().Add(-5*time.Minute))
	seedJob("job-newer-open", "Newer Open", jobs.Active, oneDayAgo, 75, false, epoch().Add(-6*time.Minute))
	seedJob("job-extra", "Extra Open", jobs.Active, oneDayAgo, 99, false, epoch().Add(-7*time.Minute))

	latest := f.command(t, "/latest")
	if !strings.Contains(latest, "Newer Open") || !strings.Contains(latest, "Older Open") {
		t.Fatalf("latest = %q, want Newer Open and Older Open", latest)
	}
	if strings.Index(latest, "Newer Open") > strings.Index(latest, "Older Open") {
		t.Errorf("latest not sorted by posting date newest first: %q", latest)
	}
	if strings.Contains(latest, "Extra Open") || strings.Contains(latest, "Expired Role") || strings.Contains(latest, "Old Role") || strings.Contains(latest, "Rejected Role") || strings.Contains(latest, "Low Score Role") {
		t.Errorf("latest included filtered or excess job: %q", latest)
	}
	if !strings.Contains(latest, ", posted 1 day ago") || !strings.Contains(latest, ", posted 2 days ago") {
		t.Errorf("latest missing posted age suffix: %q", latest)
	}
	if counter.gets["job-rejected"] != 0 || counter.gets["job-low"] != 0 {
		t.Errorf("loaded rejected or below-threshold jobs: %+v", counter.gets)
	}
	if totalLoads := sumLoads(t, counter.gets); totalLoads > 3*f.cfg.ListLimit {
		t.Errorf("loaded %d jobs, want at most %d", totalLoads, 3*f.cfg.ListLimit)
	}

	counter.gets = make(map[string]int)
	for i := range 8 {
		id := fmt.Sprintf("job-exp-%d", i)
		seedJob(id, "Exp", jobs.Expired, oneDayAgo, 98, false, epoch().Add(time.Duration(i)*time.Second))
	}
	_ = f.command(t, "/top")
	if topLoads := sumLoads(t, counter.gets); topLoads > 3*f.cfg.ListLimit {
		t.Errorf("top loaded %d jobs, want at most %d", topLoads, 3*f.cfg.ListLimit)
	}
}

func TestMatchListShowsTheClosestOpenJobsWhenNoneReachTheThreshold(t *testing.T) {
	f := newBotFixture(t)
	f.cfg.ListLimit = 2
	f.cfg.MaxPostingAgeDays = 30
	store := memory.New(f.clock)
	seedUser(t, store)
	f = f.withStore(store)
	counter := &countingJobStore{JobStore: store, gets: make(map[string]int)}
	f.deps.Jobs = counter

	day := epoch().Add(-24 * time.Hour)
	bad := candidates.Verdict{Result: candidates.Incompatible}
	good := candidates.Verdict{Result: candidates.Compatible, Score: 1}
	for i, s := range []matchListSeed{
		{id: "job-sales", title: "Sales Lead", status: jobs.Active, pub: day, score: 65, rejected: true,
			verdicts: map[string]candidates.Verdict{"category": bad, "skills": good}},
		{id: "job-far", title: "Backend Engineer", status: jobs.Active, pub: day, score: 55, rejected: true,
			verdicts: map[string]candidates.Verdict{"geography": bad, "employment_type": bad, "category": good}},
		{id: "job-weak", title: "Support Engineer", status: jobs.Active, pub: day, score: 40,
			verdicts: map[string]candidates.Verdict{"category": good}},
		{id: "job-fourth", title: "Fourth Role", status: jobs.Active, pub: day, score: 30, rejected: true},
		{id: "job-closed", title: "Closed Role", status: jobs.Expired, pub: day, score: 58, rejected: true},
		{id: "job-stale", title: "Stale Role", status: jobs.Active, pub: epoch().Add(-31 * 24 * time.Hour), score: 57, rejected: true},
	} {
		s.matchedAt = epoch().Add(-time.Duration(i+1) * time.Minute)
		seedMatchListJob(t, store, s)
	}

	for _, text := range []string{"/top", "/latest"} {
		counter.gets = make(map[string]int)
		got := f.command(t, text)
		want := "No open matches above your threshold.\n" +
			"Closest open jobs:\n" +
			"1. 65/100 Sales Lead - " + companyLabel + " (job-sales), posted 1 day ago\n" +
			"   does not fit: category\n" +
			"2. 55/100 Backend Engineer - " + companyLabel + " (job-far), posted 1 day ago\n" +
			"   does not fit: employment type, geography\n" +
			"3. 40/100 Support Engineer - " + companyLabel + " (job-weak), posted 1 day ago\n" +
			"   score is below your threshold of 60"
		if got != want {
			t.Errorf("%s =\n%s\nwant\n%s", text, got, want)
		}
		if loads := sumLoads(t, counter.gets); loads > 9 {
			t.Errorf("%s loaded %d jobs, want at most 9", text, loads)
		}
	}
}

func TestJobLinesLinkTheTitleToThePosting(t *testing.T) {
	f := newBotFixture(t)
	store := memory.New(f.clock)
	seedUser(t, store)
	f = f.withStore(store)
	day := epoch().Add(-24 * time.Hour)
	for id, link := range map[string]string{
		"job-linked": "https://boards.example.com/acme/jobs/1?a=1&b=2",
	} {
		j := jobs.Job{
			JobID: id, ExternalID: "ext-" + id, SourceID: sourceID, CompanyID: companyID, CompanyName: companyLabel,
			Title: ptr("Role " + id), PublishedAt: &day, FirstObservedAt: day, LastObservedAt: day, LastUpdatedAt: day,
			ContentHash: "hash-" + id, Status: jobs.Active, CanonicalURL: ptr(link),
		}
		if err := store.PutJob(t.Context(), j, 0); err != nil {
			t.Fatal(err)
		}
		m := candidates.JobMatch{UserID: domainUser, JobID: id, MatchedAt: day, JobHash: j.ContentHash, Score: 80}
		if err := store.PutMatch(t.Context(), m, 0); err != nil {
			t.Fatal(err)
		}
	}
	got := f.command(t, "/top")
	if want := `80/100 <a href="https://boards.example.com/acme/jobs/1?a=1&amp;b=2">Role job-linked</a> - ` + companyLabel; !strings.Contains(got, want) {
		t.Errorf("top = %q, want the title linked as %q", got, want)
	}
}

type matchListSeed struct {
	id        string
	title     string
	status    jobs.Status
	pub       time.Time
	score     float64
	rejected  bool
	matchedAt time.Time
	verdicts  map[string]candidates.Verdict
}

func seedMatchListJob(t *testing.T, store *memory.Store, s matchListSeed) {
	t.Helper()
	j := jobs.Job{
		JobID: s.id, ExternalID: "ext-" + s.id, SourceID: sourceID, CompanyID: companyID, CompanyName: companyLabel,
		Title: ptr(s.title), PublishedAt: &s.pub, FirstObservedAt: s.pub, LastObservedAt: s.pub, LastUpdatedAt: s.pub,
		ContentHash: "hash-" + s.id, Status: s.status,
	}
	if err := store.PutJob(t.Context(), j, 0); err != nil {
		t.Fatal(err)
	}
	m := candidates.JobMatch{
		UserID: domainUser, JobID: s.id, MatchedAt: s.matchedAt, JobHash: j.ContentHash,
		Score: s.score, Rejected: s.rejected, Verdicts: s.verdicts,
	}
	if err := store.PutMatch(t.Context(), m, 0); err != nil {
		t.Fatal(err)
	}
}

func sumLoads(t *testing.T, gets map[string]int) int {
	t.Helper()
	total := 0
	for id, n := range gets {
		total += n
		if n > 1 {
			t.Errorf("job %s loaded %d times, want at most 1", id, n)
		}
	}
	return total
}

func TestEmptyLists(t *testing.T) {
	for _, tc := range []struct {
		text string
		want string
	}{
		{text: "/latest", want: "No open matches above your threshold."},
		{text: "/top", want: "No open matches above your threshold."},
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
