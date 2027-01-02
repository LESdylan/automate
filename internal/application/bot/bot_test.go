package bot_test

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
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
	"github.com/LESdylan/automate/pkg/resourcegovernor/memstore"
)

const (
	allowedUser  = int64(1001)
	outsideUser  = int64(2002)
	domainUser   = "u1"
	jobA         = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	jobB         = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	sourceID     = "greenhouse:orbit"
	companyID    = "co-orbit"
	companyLabel = "Acme"
)

func epoch() time.Time { return time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC) }

func ptr[T any](v T) *T { return &v }

type testClock struct {
	mu sync.Mutex
	at time.Time
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.at
}

func (c *testClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.at = c.at.Add(d)
}

type acknowledgement struct{ id, text string }

type fakeMessenger struct {
	mu      sync.Mutex
	updates []app.Update
	sent    []app.Message
	acks    []acknowledgement
	offsets []int64
	limits  []int
	sendErr error
	pollErr error
	ackErr  error
}

func (m *fakeMessenger) Send(ctx context.Context, message app.Message) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := telegram.CheckHTML(message.Text); err != nil {
		return err
	}
	m.sent = append(m.sent, message)
	return m.sendErr
}

func (m *fakeMessenger) Poll(ctx context.Context, offset int64, limit int) ([]app.Update, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.offsets = append(m.offsets, offset)
	m.limits = append(m.limits, limit)
	if m.pollErr != nil {
		return nil, m.pollErr
	}
	return append([]app.Update(nil), m.updates...), nil
}

func (m *fakeMessenger) Acknowledge(ctx context.Context, callbackID, text string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.acks = append(m.acks, acknowledgement{callbackID, text})
	return m.ackErr
}

func (m *fakeMessenger) messages() []app.Message {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]app.Message(nil), m.sent...)
}

func (m *fakeMessenger) acknowledgements() []acknowledgement {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]acknowledgement(nil), m.acks...)
}

func (m *fakeMessenger) polledOffsets() []int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]int64(nil), m.offsets...)
}

type pauseCall struct{ reason, actor string }

type fakeControl struct {
	mu        sync.Mutex
	pauses    []pauseCall
	resumes   []string
	pauseErr  error
	resumeErr error
}

func (c *fakeControl) Pause(_ context.Context, reason, actor string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pauses = append(c.pauses, pauseCall{reason, actor})
	return c.pauseErr
}

func (c *fakeControl) Resume(_ context.Context, actor string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.resumes = append(c.resumes, actor)
	return c.resumeErr
}

type recordingState struct {
	app.StateStore
	mu       sync.Mutex
	advances []int64
	failNext bool
}

func (r *recordingState) AdvanceTelegramOffset(ctx context.Context, next int64, expected *int64) error {
	r.mu.Lock()
	r.advances = append(r.advances, next)
	fail := r.failNext
	r.failNext = false
	r.mu.Unlock()
	if fail {
		return context.DeadlineExceeded
	}
	return r.StateStore.AdvanceTelegramOffset(ctx, next, expected)
}

func (r *recordingState) recorded() []int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]int64(nil), r.advances...)
}

type botFixture struct {
	store     *memory.Store
	state     *recordingState
	clock     *testClock
	messenger *fakeMessenger
	control   *fakeControl
	governor  *rg.Governor
	deps      bot.Deps
	cfg       bot.Config
}

func newBotFixture(t *testing.T) botFixture {
	t.Helper()
	clock := &testClock{at: epoch()}
	store := memory.New(clock)
	seed(t, store, clock)
	governor, err := rg.New(memstore.New(), clock.Now, rg.Policy{
		Limits: []rg.Limit{{Resource: "scheduler_invocations", Period: "month", Class: "billing", Limit: 14_000_000, CutoffBasisPoints: 9000}},
	})
	if err != nil {
		t.Fatal(err)
	}
	reserve(t, governor, "seed-tick", rg.ResourceCost{"scheduler_invocations": 1})
	state := &recordingState{StateStore: store}
	messenger := &fakeMessenger{}
	control := &fakeControl{}
	deps := bot.Deps{
		Messenger:    messenger,
		State:        state,
		Sources:      store,
		Jobs:         store,
		Matches:      store,
		Applications: store,
		Tasks:        store,
		Governor:     governor,
		Usage:        governor,
		Control:      control,
		Clock:        clock,
		Log:          slog.New(slog.DiscardHandler),
	}
	cfg := bot.Config{AllowedUserIDs: []int64{allowedUser}, AdminUserIDs: []int64{allowedUser}, UserIDs: []string{domainUser}}
	return botFixture{store: store, state: state, clock: clock, messenger: messenger, control: control, governor: governor, deps: deps, cfg: cfg}
}

func reserve(t *testing.T, governor *rg.Governor, id string, cost rg.ResourceCost) {
	t.Helper()
	ctx := t.Context()
	if _, err := governor.Reserve(ctx, id, cost); err != nil {
		t.Fatal(err)
	}
	if err := governor.MarkStarted(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := governor.Commit(ctx, id, cost); err != nil {
		t.Fatal(err)
	}
}

func seed(t *testing.T, store *memory.Store, clock *testClock) {
	t.Helper()
	ctx, now := t.Context(), clock.Now()
	seedUser(t, store)
	if err := store.PutCompany(ctx, sources.Company{CompanyID: companyID, Name: companyLabel}, 0); err != nil {
		t.Fatal(err)
	}
	source := sources.Source{
		SourceID: sourceID, CompanyID: companyID, CompanyName: companyLabel,
		Provider: sources.Greenhouse, Token: "orbit", Host: "boards-api.greenhouse.io",
		Enabled: true, Priority: sources.High, State: sources.Active, BaselineComplete: true,
		LastSuccessfulAt: ptr(now.Add(-time.Hour)), NextScheduledAt: ptr(now.Add(time.Hour)),
	}
	if err := store.PutSource(ctx, source, 0); err != nil {
		t.Fatal(err)
	}
	seedJob(t, store, jobA, "Backend Engineer", now.Add(-time.Hour))
	seedJob(t, store, jobB, "Platform Engineer", now.Add(-2*time.Hour))
	seedMatch(t, store, jobA, 50, now.Add(-time.Hour))
	seedMatch(t, store, jobB, 90, now.Add(-2*time.Hour))
	seedNotification(t, store, jobA, now.Add(-time.Hour))
	seedApplication(t, store, jobA, applications.Saved, now.Add(-30*time.Minute))
	seedApplication(t, store, jobB, applications.Applied, now.Add(-90*time.Minute))
	if err := store.AdvanceCursor(ctx, "heartbeat", now.Add(-time.Minute).UTC().Format(time.RFC3339Nano), 0); err != nil {
		t.Fatal(err)
	}
}

func seedUser(t *testing.T, store *memory.Store) {
	t.Helper()
	ctx := t.Context()
	if err := store.PutUser(ctx, candidates.User{UserID: domainUser, TelegramUserID: "1001", ChatID: ptr("1001"), Enabled: true}, 0); err != nil {
		t.Fatal(err)
	}
	if err := store.PutProfile(ctx, candidates.CandidateProfile{UserID: domainUser, AcceptedSeniorityLevels: []string{"junior"}}, 0); err != nil {
		t.Fatal(err)
	}
	prefs := candidates.UserPreferences{
		UserID: domainUser, AlertsEnabled: true, Threshold: 60,
		Locations: &[]string{"paris"}, RemotePolicies: &[]string{"remote"},
		HardDimensions: []string{"seniority", "geography"},
		Weights:        map[string]float64{"skills": 30, "seniority": 25},
	}
	if err := store.PutPreferences(ctx, prefs, 0); err != nil {
		t.Fatal(err)
	}
}

func (f botFixture) withStore(store *memory.Store) botFixture {
	f.store = store
	f.state = &recordingState{StateStore: store}
	f.deps.State = f.state
	f.deps.Sources = store
	f.deps.Jobs = store
	f.deps.Matches = store
	f.deps.Applications = store
	return f
}

func seedJob(t *testing.T, store *memory.Store, id, title string, observed time.Time) {
	t.Helper()
	job := jobs.Job{
		JobID: id, ExternalID: "ext-" + id, SourceID: sourceID, CompanyID: companyID, CompanyName: companyLabel,
		Title: ptr(title), FirstObservedAt: observed, LastObservedAt: observed, LastUpdatedAt: observed,
		ContentHash: "hash-" + id, Status: jobs.Active,
		OriginalApplicationURL: ptr("https://acme.example/apply/" + id),
		CanonicalURL:           ptr("https://acme.example/apply/" + id),
	}
	if err := store.PutJob(t.Context(), job, 0); err != nil {
		t.Fatal(err)
	}
	member := sources.Membership{SourceID: sourceID, ExternalID: job.ExternalID, JobID: id, ContentHash: job.ContentHash, State: "active"}
	if err := store.PutMembership(t.Context(), member, 0); err != nil {
		t.Fatal(err)
	}
}

func seedMatch(t *testing.T, store *memory.Store, jobID string, score float64, matched time.Time) {
	t.Helper()
	match := candidates.JobMatch{
		UserID: domainUser, JobID: jobID, MatchedAt: matched, JobHash: "hash-" + jobID,
		Score: score, Explanation: "seniority: compatible (1.00)",
	}
	if err := store.PutMatch(t.Context(), match, 0); err != nil {
		t.Fatal(err)
	}
}

func seedNotification(t *testing.T, store *memory.Store, jobID string, created time.Time) {
	t.Helper()
	ctx := t.Context()
	match, err := store.GetMatchByJob(ctx, domainUser, jobID)
	if err != nil {
		t.Fatal(err)
	}
	id := "notice-" + jobID
	expires := created.Add(30 * 24 * time.Hour)
	item := candidates.NotificationOutbox{
		ID: id, UserID: domainUser, JobID: jobID, MatchKey: app.MatchKey(match),
		DueAt: created, DispatchState: "pending", Payload: "{}", ExpiresAt: expires,
	}
	notice := candidates.Notification{ID: id, UserID: domainUser, JobID: jobID, ChatID: "1001", CreatedAt: created, Status: "pending", ExpiresAt: expires}
	if err := store.Enqueue(ctx, item, notice, match.Version); err != nil {
		t.Fatal(err)
	}
}

func seedApplication(t *testing.T, store *memory.Store, jobID string, to applications.State, changed time.Time) {
	t.Helper()
	ctx := t.Context()
	initial, err := applications.NewApplication(domainUser, jobID, changed.Add(-time.Hour), "1001", "seed/"+jobID+"/discovered")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.PutApplication(ctx, initial, 0); err != nil {
		t.Fatal(err)
	}
	stored, err := store.GetApplication(ctx, domainUser, jobID)
	if err != nil {
		t.Fatal(err)
	}
	updated, err := applications.TransitionBy(stored, to, changed, "1001", "seed/"+jobID+"/"+string(to))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.PutApplication(ctx, updated, stored.Version); err != nil {
		t.Fatal(err)
	}
}

func (f botFixture) run(t *testing.T) (*tick.Run, bot.Result) {
	t.Helper()
	step := bot.New(f.deps, f.cfg)
	run := &tick.Run{Mode: rg.Normal}
	if err := step.Run(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	return run, step.Result()
}

func (f botFixture) command(t *testing.T, text string) string {
	t.Helper()
	before := len(f.messenger.messages())
	f.messenger.updates = []app.Update{{ID: 1, UserID: allowedUser, ChatID: allowedUser, Text: text}}
	f.run(t)
	messages := f.messenger.messages()
	if len(messages) != before+1 {
		t.Fatalf("new messages = %d, want exactly one: %+v", len(messages)-before, messages)
	}
	last := messages[len(messages)-1]
	if last.ChatID != allowedUser {
		t.Fatalf("reply chat = %d, want %d", last.ChatID, allowedUser)
	}
	return last.Text
}

func TestStepIdentity(t *testing.T) {
	f := newBotFixture(t)
	step := bot.New(f.deps, f.cfg)
	if step.Name() != "telegram" || !step.Control() {
		t.Errorf("name = %q, control = %v", step.Name(), step.Control())
	}
}

func TestUnauthorizedUserIsIgnored(t *testing.T) {
	for _, tc := range []struct {
		name   string
		update app.Update
	}{
		{name: "command", update: app.Update{ID: 7, UserID: outsideUser, ChatID: outsideUser, Text: "/help"}},
		{name: "callback", update: app.Update{ID: 7, UserID: outsideUser, ChatID: outsideUser, Callback: "save:" + jobA, CallbackID: "cb-7"}},
		{name: "no user", update: app.Update{ID: 7, ChatID: outsideUser, Text: "/pause now"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newBotFixture(t)
			f.messenger.updates = []app.Update{tc.update}
			_, result := f.run(t)
			if len(f.messenger.messages()) != 0 || len(f.messenger.acknowledgements()) != 0 {
				t.Errorf("replied to an unauthorized user: %+v %+v", f.messenger.messages(), f.messenger.acknowledgements())
			}
			if result.Unauthorized != 1 {
				t.Errorf("result = %+v, want one unauthorized update", result)
			}
			offset, err := f.store.GetTelegramOffset(t.Context())
			if err != nil || offset.NextUpdateID == nil || *offset.NextUpdateID != 8 {
				t.Errorf("offset = %+v %v, want 8", offset, err)
			}
			if len(f.control.pauses) != 0 {
				t.Error("an unauthorized user changed the pause state")
			}
		})
	}
}

func TestEmptyAllowlistIgnoresEveryone(t *testing.T) {
	f := newBotFixture(t)
	f.cfg.AllowedUserIDs = nil
	f.messenger.updates = []app.Update{{ID: 1, UserID: allowedUser, ChatID: allowedUser, Text: "/help"}}
	_, result := f.run(t)
	if len(f.messenger.messages()) != 0 || result.Unauthorized != 1 {
		t.Errorf("messages = %+v, result = %+v", f.messenger.messages(), result)
	}
}

func TestOffsetAdvancesAfterEachUpdate(t *testing.T) {
	f := newBotFixture(t)
	f.messenger.updates = []app.Update{
		{ID: 10, UserID: allowedUser, ChatID: allowedUser, Text: "/help"},
		{ID: 11, UserID: outsideUser, ChatID: outsideUser, Text: "/help"},
		{ID: 12, UserID: allowedUser, ChatID: allowedUser, Text: "/stats"},
	}
	f.run(t)
	if got := f.state.recorded(); len(got) != 3 || got[0] != 11 || got[1] != 12 || got[2] != 13 {
		t.Errorf("advances = %v, want [11 12 13]", got)
	}
	offset, err := f.store.GetTelegramOffset(t.Context())
	if err != nil || offset.NextUpdateID == nil || *offset.NextUpdateID != 13 {
		t.Errorf("offset = %+v %v, want 13", offset, err)
	}
	if got := f.messenger.polledOffsets(); len(got) != 1 || got[0] != 0 {
		t.Errorf("poll offsets = %v, want [0]", got)
	}
}

func TestPollUsesTheStoredOffset(t *testing.T) {
	f := newBotFixture(t)
	if err := f.store.AdvanceTelegramOffset(t.Context(), 42, nil); err != nil {
		t.Fatal(err)
	}
	f.messenger.updates = []app.Update{{ID: 42, UserID: allowedUser, ChatID: allowedUser, Text: "/help"}}
	f.run(t)
	if got := f.messenger.polledOffsets(); len(got) != 1 || got[0] != 42 {
		t.Errorf("poll offsets = %v, want [42]", got)
	}
	offset, err := f.store.GetTelegramOffset(t.Context())
	if err != nil || offset.NextUpdateID == nil || *offset.NextUpdateID != 43 {
		t.Errorf("offset = %+v %v, want 43", offset, err)
	}
}

func TestReplayedCommandIsIdempotent(t *testing.T) {
	f := newBotFixture(t)
	update := app.Update{ID: 5, UserID: allowedUser, ChatID: allowedUser, Text: "/addcompany lever orbit Orbit Labs"}
	f.messenger.updates = []app.Update{update}
	f.run(t)
	first, err := f.store.GetSource(t.Context(), "lever:orbit")
	if err != nil {
		t.Fatal(err)
	}
	f.run(t)
	second, err := f.store.GetSource(t.Context(), "lever:orbit")
	if err != nil {
		t.Fatal(err)
	}
	if first.Version != second.Version || second.Version != 1 {
		t.Errorf("source version after replay = %d, want 1", second.Version)
	}
	offset, err := f.store.GetTelegramOffset(t.Context())
	if err != nil || offset.NextUpdateID == nil || *offset.NextUpdateID != 6 {
		t.Errorf("offset = %+v %v, want 6", offset, err)
	}
	if len(f.messenger.messages()) != 2 {
		t.Errorf("each replay answers once, got %d messages", len(f.messenger.messages()))
	}
}

func TestReplayedCallbackDoesNotRepeatTheTransition(t *testing.T) {
	f := newBotFixture(t)
	f.messenger.updates = []app.Update{{ID: 9, UserID: allowedUser, ChatID: allowedUser, Callback: "ignore:" + jobA, CallbackID: "cb-9"}}
	f.run(t)
	before, err := f.store.GetApplication(t.Context(), domainUser, jobA)
	if err != nil {
		t.Fatal(err)
	}
	f.run(t)
	after, err := f.store.GetApplication(t.Context(), domainUser, jobA)
	if err != nil {
		t.Fatal(err)
	}
	if after.State != applications.Ignored || len(after.History) != len(before.History) || after.Version != before.Version {
		t.Errorf("replay changed the application: %+v -> %+v", before, after)
	}
	if len(f.messenger.acknowledgements()) != 2 {
		t.Errorf("acknowledgements = %d, want one per delivery", len(f.messenger.acknowledgements()))
	}
}

func TestCrashBetweenHandlingAndAdvancingReplays(t *testing.T) {
	f := newBotFixture(t)
	f.state.failNext = true
	f.messenger.updates = []app.Update{{ID: 3, UserID: allowedUser, ChatID: allowedUser, Callback: "ignore:" + jobA, CallbackID: "cb-3"}}
	step := bot.New(f.deps, f.cfg)
	if err := step.Run(t.Context(), &tick.Run{Mode: rg.Normal}); err == nil {
		t.Fatal("expected the offset write failure to surface")
	}
	if _, err := f.store.GetTelegramOffset(t.Context()); err == nil {
		t.Fatal("the offset advanced although the write failed")
	}
	f.run(t)
	ignored, err := f.store.GetApplication(t.Context(), domainUser, jobA)
	if err != nil {
		t.Fatal(err)
	}
	if ignored.State != applications.Ignored || len(ignored.History) != 3 {
		t.Errorf("application = %+v, want ignored with three records", ignored)
	}
	offset, err := f.store.GetTelegramOffset(t.Context())
	if err != nil || offset.NextUpdateID == nil || *offset.NextUpdateID != 4 {
		t.Errorf("offset = %+v %v, want 4", offset, err)
	}
}

func TestRunsWhilePaused(t *testing.T) {
	f := newBotFixture(t)
	state, err := f.store.GetState(t.Context())
	if err != nil && !errors.Is(err, app.ErrNotFound) {
		t.Fatal(err)
	}
	state.Paused, state.ManualPause, state.Mode = true, true, string(rg.Paused)
	state.Reason, state.Actor, state.ChangedAt = ptr("maintenance"), ptr("admin"), ptr(epoch())
	if err := f.store.PutState(t.Context(), state, state.Version); err != nil {
		t.Fatal(err)
	}
	f.messenger.updates = []app.Update{{ID: 1, UserID: allowedUser, ChatID: allowedUser, Text: "/help"}}
	f.run(t)
	if len(f.messenger.messages()) != 1 {
		t.Errorf("a paused tick did not answer Telegram: %+v", f.messenger.messages())
	}
}

func TestPollFailureSurfaces(t *testing.T) {
	f := newBotFixture(t)
	f.messenger.pollErr = context.DeadlineExceeded
	step := bot.New(f.deps, f.cfg)
	if err := step.Run(t.Context(), &tick.Run{Mode: rg.Normal}); err == nil {
		t.Fatal("expected the poll error to surface")
	}
	if len(f.state.recorded()) != 0 {
		t.Error("the offset advanced without a successful poll")
	}
}

func TestUpdateWithoutPayloadIsSkipped(t *testing.T) {
	f := newBotFixture(t)
	f.messenger.updates = []app.Update{{ID: 1}, {ID: 2, UserID: allowedUser, ChatID: allowedUser, Text: "/help"}}
	_, result := f.run(t)
	if len(f.messenger.messages()) != 1 || result.Updates != 2 {
		t.Errorf("messages = %d, result = %+v", len(f.messenger.messages()), result)
	}
	offset, err := f.store.GetTelegramOffset(t.Context())
	if err != nil || offset.NextUpdateID == nil || *offset.NextUpdateID != 3 {
		t.Errorf("offset = %+v %v, want 3", offset, err)
	}
}

func TestArgumentsAreDataNotFormatStrings(t *testing.T) {
	f := newBotFixture(t)
	text := f.command(t, "/pause %s%d%n!verb(MISSING)")
	if !strings.Contains(text, "%s%d%n!verb(MISSING)") {
		t.Errorf("reason was interpreted as a format string: %q", text)
	}
	if len(f.control.pauses) != 1 || f.control.pauses[0].reason != "%s%d%n!verb(MISSING)" {
		t.Errorf("pauses = %+v", f.control.pauses)
	}
}

func TestLongArgumentsAreLimited(t *testing.T) {
	f := newBotFixture(t)
	f.cfg.ArgumentLimit = 16
	text := f.command(t, "/pause "+strings.Repeat("r", 500))
	if strings.Contains(text, strings.Repeat("r", 17)) {
		t.Errorf("the reason was not length limited: %q", text)
	}
	if len(f.control.pauses) != 1 || len(f.control.pauses[0].reason) > 16 {
		t.Errorf("pauses = %+v", f.control.pauses)
	}
}

func TestHostileCommandArgumentsAreEscaped(t *testing.T) {
	f := newBotFixture(t)
	text := f.command(t, "/pause <b>stop</b> & wait")
	if strings.Contains(text, "<b>") || !strings.Contains(text, "&lt;b&gt;stop&lt;/b&gt; &amp; wait") {
		t.Errorf("reply carries unescaped user text: %q", text)
	}
}

func TestUnknownUserMappingIsReported(t *testing.T) {
	f := newBotFixture(t)
	f.cfg.UserIDs = nil
	text := f.command(t, "/latest")
	if !strings.Contains(text, "No candidate profile") {
		t.Errorf("text = %q", text)
	}
}
