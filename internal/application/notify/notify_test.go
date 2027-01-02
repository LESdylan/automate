package notify_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/application/notify"
	"github.com/LESdylan/automate/internal/application/tick"
	"github.com/LESdylan/automate/internal/domain/candidates"
	"github.com/LESdylan/automate/internal/domain/jobs"
	"github.com/LESdylan/automate/internal/infrastructure/memory"
	"github.com/LESdylan/automate/internal/infrastructure/telegram"
	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
)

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

type fakeNotifier struct {
	mu   sync.Mutex
	sent []app.Message
	err  error
}

func (f *fakeNotifier) Send(ctx context.Context, m app.Message) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, m)
	return f.err
}

func (f *fakeNotifier) messages() []app.Message {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]app.Message(nil), f.sent...)
}

type sleepRecorder struct {
	mu    sync.Mutex
	calls []time.Duration
}

func (s *sleepRecorder) sleep(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, d)
	return nil
}

func (s *sleepRecorder) durations() []time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]time.Duration(nil), s.calls...)
}

type telegramStub struct {
	mu     sync.Mutex
	status int
	body   string
}

func (s *telegramStub) respond(status int, body string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.status, s.body = status, body
}

func (s *telegramStub) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	status, body := s.status, s.body
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

func telegramClient(t *testing.T) (*telegram.Client, *telegramStub) {
	t.Helper()
	stub := &telegramStub{status: http.StatusOK, body: `{"ok":true,"result":{"message_id":1}}`}
	srv := httptest.NewServer(stub)
	t.Cleanup(srv.Close)
	client, err := telegram.New(telegram.Config{BaseURL: srv.URL, Token: "123456:mock-token", Timeout: 5 * time.Second, MaxBodyBytes: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	return client, stub
}

type outboxFixture struct {
	store    *memory.Store
	clock    *testClock
	notifier *fakeNotifier
	sleeps   *sleepRecorder
	deps     notify.Deps
	cfg      notify.Config
}

func newOutboxFixture(t *testing.T) outboxFixture {
	t.Helper()
	clock := &testClock{at: epoch()}
	store := memory.New(clock)
	ctx := t.Context()
	if err := store.PutUser(ctx, candidates.User{UserID: "u1", TelegramUserID: "123", ChatID: ptr("123"), Enabled: true}, 0); err != nil {
		t.Fatal(err)
	}
	if err := store.PutUser(ctx, candidates.User{UserID: "u2", TelegramUserID: "456", ChatID: ptr("456"), Enabled: true}, 0); err != nil {
		t.Fatal(err)
	}
	notifier := &fakeNotifier{}
	sleeps := &sleepRecorder{}
	deps := notify.Deps{
		Outbox:   store,
		Jobs:     store,
		Matches:  store,
		Notifier: notifier,
		Clock:    clock,
		Sleep:    sleeps.sleep,
		Log:      slog.New(slog.DiscardHandler),
	}
	cfg := notify.Config{MaxMessages: 10, Spacing: time.Second, BaseBackoff: time.Minute, MaxBackoff: time.Hour}
	return outboxFixture{store: store, clock: clock, notifier: notifier, sleeps: sleeps, deps: deps, cfg: cfg}
}

func (f outboxFixture) enqueue(t *testing.T, userID, jobID string) candidates.NotificationOutbox {
	t.Helper()
	ctx, now := t.Context(), f.clock.Now()
	job := fullJob()
	job.JobID, job.ExternalID, job.ContentHash = jobID, "ext-"+jobID, "hash-"+jobID
	if err := f.store.PutJob(ctx, job, 0); err != nil {
		t.Fatal(err)
	}
	match := candidates.JobMatch{UserID: userID, JobID: jobID, MatchedAt: now, JobHash: job.ContentHash, Score: 73, Explanation: "skills: compatible (1.00)"}
	if err := f.store.PutMatch(ctx, match, 0); err != nil {
		t.Fatal(err)
	}
	match.Version = 1
	id := "notice-" + userID + "-" + jobID
	chatID := "123"
	if userID == "u2" {
		chatID = "456"
	}
	expires := now.Add(30 * 24 * time.Hour)
	item := candidates.NotificationOutbox{
		ID: id, UserID: userID, JobID: jobID, MatchKey: app.MatchKey(match),
		DueAt: now, DispatchState: "pending", Payload: "{}", ExpiresAt: expires,
	}
	notice := candidates.Notification{ID: id, UserID: userID, JobID: jobID, ChatID: chatID, CreatedAt: now, Status: "pending", ExpiresAt: expires}
	if err := f.store.Enqueue(ctx, item, notice, match.Version); err != nil {
		t.Fatal(err)
	}
	item.Version = 1
	return item
}

func (f outboxFixture) run(t *testing.T, mode rg.OperatingMode) (*tick.Run, notify.Result) {
	t.Helper()
	step := notify.New(f.deps, f.cfg)
	run := &tick.Run{Mode: mode}
	if err := step.Run(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	return run, step.Result()
}

func dueItems(t *testing.T, store *memory.Store, through time.Time) []candidates.NotificationOutbox {
	t.Helper()
	var out []candidates.NotificationOutbox
	cursor := ""
	for {
		page, err := store.ListDue(t.Context(), through, 100, cursor)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, page.Items...)
		if page.Cursor == "" {
			return out
		}
		cursor = page.Cursor
	}
}

func notificationOf(t *testing.T, store *memory.Store, userID, jobID string) candidates.Notification {
	t.Helper()
	match, err := store.GetMatchByJob(t.Context(), userID, jobID)
	if err != nil {
		t.Fatal(err)
	}
	if match.Notification == nil {
		t.Fatal("match has no notification record")
	}
	return *match.Notification
}

func TestOutboxDelivers(t *testing.T) {
	f := newOutboxFixture(t)
	item := f.enqueue(t, "u1", jobID)
	run, result := f.run(t, rg.Normal)
	messages := f.notifier.messages()
	if len(messages) != 1 {
		t.Fatalf("messages = %d, want 1", len(messages))
	}
	if messages[0].ChatID != 123 {
		t.Errorf("ChatID = %d, want 123", messages[0].ChatID)
	}
	if !strings.Contains(messages[0].Text, "Title: Backend Engineer") || len(messages[0].Buttons) != 2 {
		t.Errorf("message = %#v", messages[0])
	}
	if run.Counters.Snapshot().Messages != 1 || result.Sent != 1 {
		t.Errorf("counters = %+v, result = %+v", run.Counters.Snapshot(), result)
	}
	if left := dueItems(t, f.store, f.clock.Now().Add(time.Hour)); len(left) != 0 {
		t.Errorf("outbox still holds %+v", left)
	}
	notice := notificationOf(t, f.store, "u1", item.JobID)
	if notice.Status != "delivered" || notice.NotifiedAt == nil || !notice.NotifiedAt.Equal(f.clock.Now()) {
		t.Errorf("notification = %+v", notice)
	}
	if len(f.sleeps.durations()) != 0 {
		t.Errorf("first message waited %v", f.sleeps.durations())
	}
}

func TestOutboxOutcomes(t *testing.T) {
	for _, tc := range []struct {
		name          string
		status        int
		body          string
		wantStatus    string
		wantDueAfter  time.Duration
		wantFailed    int64
		wantRetried   int64
		wantUncertain int64
	}{
		{name: "success", wantStatus: "delivered"},
		{
			name: "retry after", status: http.StatusTooManyRequests,
			body:       `{"ok":false,"error_code":429,"description":"Too Many Requests","parameters":{"retry_after":120}}`,
			wantStatus: "pending", wantDueAfter: 2 * time.Minute, wantRetried: 1,
		},
		{
			name: "server error backs off", status: http.StatusInternalServerError,
			body:       `{"ok":false,"error_code":500,"description":"Internal Server Error"}`,
			wantStatus: "pending", wantDueAfter: time.Minute, wantRetried: 1,
		},
		{
			name: "permanent", status: http.StatusForbidden,
			body:       `{"ok":false,"error_code":403,"description":"Forbidden: bot was blocked by the user"}`,
			wantStatus: "failed", wantFailed: 1,
		},
		{name: "uncertain", status: http.StatusOK, body: `malformed`, wantStatus: "uncertain", wantUncertain: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newOutboxFixture(t)
			client, stub := telegramClient(t)
			f.deps.Notifier = client
			item := f.enqueue(t, "u1", jobID)
			if tc.body != "" {
				stub.respond(tc.status, tc.body)
			}
			_, result := f.run(t, rg.Normal)
			if result.Failed != tc.wantFailed || result.Retried != tc.wantRetried || result.Uncertain != tc.wantUncertain {
				t.Errorf("result = %+v", result)
			}
			notice := notificationOf(t, f.store, "u1", item.JobID)
			if notice.Status != tc.wantStatus {
				t.Errorf("notification status = %q, want %q", notice.Status, tc.wantStatus)
			}
			assertOutboxLeft(t, f, notice, tc.wantStatus, tc.wantDueAfter)
		})
	}
}

func assertOutboxLeft(t *testing.T, f outboxFixture, notice candidates.Notification, wantStatus string, wantDueAfter time.Duration) {
	t.Helper()
	now := f.clock.Now()
	left := dueItems(t, f.store, now.Add(24*time.Hour))
	switch wantStatus {
	case "delivered", "failed":
		if len(left) != 0 {
			t.Fatalf("item was not removed: %+v", left)
		}
		if notice.NotifiedAt == nil {
			t.Error("terminal outcome has no notification time")
		}
	case "uncertain":
		if len(left) != 0 {
			t.Fatalf("an uncertain item is offered for resend: %+v", left)
		}
		if notice.NotifiedAt != nil {
			t.Error("an uncertain send stamped a delivery time")
		}
	default:
		assertRetriedOutboxItem(t, f, left, now, wantDueAfter)
	}
}

func assertRetriedOutboxItem(t *testing.T, f outboxFixture, left []candidates.NotificationOutbox, now time.Time, wantDueAfter time.Duration) {
	t.Helper()
	if len(left) != 1 {
		t.Fatalf("due items = %+v, want one", left)
	}
	if left[0].DispatchState != "pending" || left[0].Attempts != 1 {
		t.Errorf("item = %+v", left[0])
	}
	if !left[0].DueAt.Equal(now.Add(wantDueAfter)) {
		t.Errorf("due at = %s, want %s", left[0].DueAt, now.Add(wantDueAfter))
	}
	if len(dueItems(t, f.store, now)) != 0 {
		t.Error("a retried item is due immediately")
	}
}

func TestOutboxPermanentFailureAppendsNoEvent(t *testing.T) {
	f := newOutboxFixture(t)
	client, stub := telegramClient(t)
	f.deps.Notifier = client
	f.enqueue(t, "u1", jobID)
	stub.respond(http.StatusBadRequest, `{"ok":false,"error_code":400,"description":"Bad Request: message text is empty"}`)
	if _, result := f.run(t, rg.Normal); result.Failed != 1 {
		t.Fatalf("result = %+v", result)
	}
	page, err := f.store.ListEvents(t.Context(), "", 100, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 0 {
		t.Errorf("events = %+v, want none", page.Items)
	}
	if _, err := f.store.GetMatchByJob(t.Context(), "u1", jobID); err != nil {
		t.Fatal(err)
	}
	if left := dueItems(t, f.store, f.clock.Now().Add(24*time.Hour)); len(left) != 0 {
		t.Errorf("a permanently failed item is still due: %+v", left)
	}
}

func TestOutboxExponentialBackoffIsCapped(t *testing.T) {
	f := newOutboxFixture(t)
	client, stub := telegramClient(t)
	f.deps.Notifier = client
	f.enqueue(t, "u1", jobID)
	want := []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 16 * time.Minute, 32 * time.Minute, time.Hour, time.Hour}
	for i, delay := range want {
		stub.respond(http.StatusServiceUnavailable, `{"ok":false,"error_code":503,"description":"Service Unavailable"}`)
		before := f.clock.Now()
		if _, result := f.run(t, rg.Normal); result.Retried != 1 {
			t.Fatalf("attempt %d: result = %+v", i+1, result)
		}
		left := dueItems(t, f.store, before.Add(48*time.Hour))
		if len(left) != 1 {
			t.Fatalf("attempt %d: due items = %+v", i+1, left)
		}
		if !left[0].DueAt.Equal(before.Add(delay)) {
			t.Fatalf("attempt %d: due at = %s, want %s", i+1, left[0].DueAt, before.Add(delay))
		}
		if left[0].Attempts != int64(i+1) {
			t.Fatalf("attempt %d: attempts = %d", i+1, left[0].Attempts)
		}
		f.clock.advance(delay)
	}
}

func TestOutboxPerTickCap(t *testing.T) {
	for _, tc := range []struct {
		name string
		cap  int
		jobs int
		want int
	}{
		{name: "cap below the queue", cap: 2, jobs: 5, want: 2},
		{name: "cap above the queue", cap: 10, jobs: 3, want: 3},
		{name: "cap of one", cap: 1, jobs: 4, want: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newOutboxFixture(t)
			f.cfg.MaxMessages = tc.cap
			for i := range tc.jobs {
				f.enqueue(t, "u1", strings.Repeat("0", 31)+string(rune('a'+i)))
			}
			run, _ := f.run(t, rg.Normal)
			if got := len(f.notifier.messages()); got != tc.want {
				t.Errorf("messages = %d, want %d", got, tc.want)
			}
			if got := run.Counters.Snapshot().Messages; got != int64(tc.want) {
				t.Errorf("counter = %d, want %d", got, tc.want)
			}
			if left := len(dueItems(t, f.store, f.clock.Now())); left != tc.jobs-tc.want {
				t.Errorf("still due = %d, want %d", left, tc.jobs-tc.want)
			}
		})
	}
}

func TestOutboxSpacing(t *testing.T) {
	for _, tc := range []struct {
		name  string
		users []string
		want  []time.Duration
	}{
		{name: "same chat", users: []string{"u1", "u1", "u1"}, want: []time.Duration{time.Second, time.Second}},
		{name: "different chats", users: []string{"u1", "u2"}, want: nil},
		{name: "mixed chats", users: []string{"u1", "u2", "u1"}, want: []time.Duration{time.Second}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newOutboxFixture(t)
			for i, user := range tc.users {
				f.enqueue(t, user, strings.Repeat("0", 31)+string(rune('a'+i)))
			}
			f.run(t, rg.Normal)
			got := f.sleeps.durations()
			if len(got) != len(tc.want) {
				t.Fatalf("sleeps = %v, want %v", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Errorf("sleep %d = %s, want %s", i, got[i], tc.want[i])
				}
			}
		})
	}
}

func TestOutboxStopsBelowMessageBudget(t *testing.T) {
	f := newOutboxFixture(t)
	f.cfg.MessageBudget = time.Hour
	f.enqueue(t, "u1", jobID)
	run, _ := f.run(t, rg.Normal)
	if len(f.notifier.messages()) != 0 || run.Counters.Snapshot().Messages != 0 {
		t.Errorf("a tick with no remaining budget sent %+v", f.notifier.messages())
	}
	if left := len(dueItems(t, f.store, f.clock.Now())); left != 1 {
		t.Errorf("due = %d, want the item preserved", left)
	}
}

func TestOutboxCriticalSendsNothing(t *testing.T) {
	for _, mode := range []rg.OperatingMode{rg.Critical, rg.Paused} {
		t.Run(string(mode), func(t *testing.T) {
			f := newOutboxFixture(t)
			f.enqueue(t, "u1", jobID)
			f.run(t, mode)
			if len(f.notifier.messages()) != 0 {
				t.Errorf("messages = %+v", f.notifier.messages())
			}
			if left := len(dueItems(t, f.store, f.clock.Now())); left != 1 {
				t.Errorf("due = %d, want the intent preserved", left)
			}
		})
	}
}

func TestOutboxRestartDoesNotResend(t *testing.T) {
	f := newOutboxFixture(t)
	f.enqueue(t, "u1", jobID)
	f.run(t, rg.Normal)
	f.clock.advance(time.Minute)
	step := notify.New(f.deps, f.cfg)
	run := &tick.Run{Mode: rg.Normal}
	if err := step.Run(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	if got := len(f.notifier.messages()); got != 1 {
		t.Errorf("messages after restart = %d, want 1", got)
	}
	if run.Counters.Snapshot().Messages != 0 {
		t.Error("the restarted step counted a message")
	}
}

func TestOutboxMissingJobFailsPermanently(t *testing.T) {
	f := newOutboxFixture(t)
	item := f.enqueue(t, "u1", jobID)
	expired := fullJob()
	expired.JobID, expired.ExternalID, expired.ContentHash = item.JobID, "ext-"+item.JobID, "hash-"+item.JobID
	expired.Status, expired.ExpiresAt = jobs.Expired, ptr(epoch().Add(-time.Hour))
	if err := f.store.PutJob(t.Context(), expired, 1); err != nil {
		t.Fatal(err)
	}
	_, result := f.run(t, rg.Normal)
	if result.Failed != 1 || len(f.notifier.messages()) != 0 {
		t.Errorf("result = %+v, messages = %d", result, len(f.notifier.messages()))
	}
	if left := dueItems(t, f.store, f.clock.Now().Add(24*time.Hour)); len(left) != 0 {
		t.Errorf("due = %+v", left)
	}
}

func TestOutboxNameAndControl(t *testing.T) {
	f := newOutboxFixture(t)
	step := notify.New(f.deps, f.cfg)
	if step.Name() != "notify" || step.Control() {
		t.Errorf("name = %q, control = %v", step.Name(), step.Control())
	}
}

func TestOutboxUnclassifiedSendErrorRetries(t *testing.T) {
	f := newOutboxFixture(t)
	f.notifier.err = io.ErrUnexpectedEOF
	f.enqueue(t, "u1", jobID)
	_, result := f.run(t, rg.Normal)
	if result.Retried != 1 || result.Failed != 0 {
		t.Errorf("result = %+v", result)
	}
	left := dueItems(t, f.store, f.clock.Now().Add(time.Hour))
	if len(left) != 1 || left[0].DispatchState != "pending" {
		t.Errorf("due = %+v", left)
	}
}

func TestOutboxRendersFromTheJobNotThePayload(t *testing.T) {
	f := newOutboxFixture(t)
	f.enqueue(t, "u1", jobID)
	f.run(t, rg.Normal)
	messages := f.notifier.messages()
	if len(messages) != 1 {
		t.Fatalf("messages = %d", len(messages))
	}
	if strings.Contains(messages[0].Text, `"job_id"`) || !strings.Contains(messages[0].Text, "Company: Acme") {
		t.Errorf("message text = %q", messages[0].Text)
	}
}

func TestOutboxExpiredJobFailsWithoutSending(t *testing.T) {
	f := newOutboxFixture(t)
	f.enqueue(t, "u1", jobID)
	job, err := f.store.GetJob(t.Context(), jobID)
	if err != nil {
		t.Fatal(err)
	}
	job.Status = jobs.Expired
	if err := f.store.PutJob(t.Context(), job, job.Version); err != nil {
		t.Fatal(err)
	}
	_, result := f.run(t, rg.Normal)
	if len(f.notifier.messages()) != 0 {
		t.Fatalf("sent %d messages for expired job, want 0", len(f.notifier.messages()))
	}
	if result.Failed != 1 || result.Sent != 0 || result.Retried != 0 {
		t.Errorf("result = %+v, want Failed=1", result)
	}
	if left := dueItems(t, f.store, f.clock.Now().Add(24*time.Hour)); len(left) != 0 {
		t.Errorf("due = %+v, want empty", left)
	}
}

type fakePlacePhotos struct {
	mu    sync.Mutex
	calls []string
	photo app.PlacePhoto
	ok    bool
	delay time.Duration
}

func (p *fakePlacePhotos) Photo(ctx context.Context, place string) (app.PlacePhoto, bool) {
	p.mu.Lock()
	p.calls = append(p.calls, place)
	delay := p.delay
	photo, ok := p.photo, p.ok
	p.mu.Unlock()
	if delay > 0 {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return app.PlacePhoto{}, false
		case <-timer.C:
		}
	}
	return photo, ok
}

type placePhotoCase struct {
	name         string
	location     []string
	photos       *fakePlacePhotos
	photoTimeout time.Duration
	wantPreview  string
	wantSuffix   string
	wantCalls    int
}

func runPlacePhotoCase(t *testing.T, tc placePhotoCase) {
	t.Helper()
	f := newOutboxFixture(t)
	item := f.enqueue(t, "u1", jobID)
	job, err := f.store.GetJob(t.Context(), jobID)
	if err != nil {
		t.Fatal(err)
	}
	job.Location = &tc.location
	if err := f.store.PutJob(t.Context(), job, job.Version); err != nil {
		t.Fatal(err)
	}
	match, err := f.store.GetMatch(t.Context(), "u1", item.MatchKey)
	if err != nil {
		t.Fatal(err)
	}
	baseline := notify.Render(job, match, job.CompanyName, f.clock.Now())

	if tc.photos != nil {
		f.deps.PlacePhotos = tc.photos
	}
	if tc.photoTimeout > 0 {
		f.cfg.PhotoTimeout = tc.photoTimeout
	}
	_, result := f.run(t, rg.Normal)
	if result.Sent != 1 {
		t.Fatalf("result = %+v, want Sent=1", result)
	}
	messages := f.notifier.messages()
	if len(messages) != 1 {
		t.Fatalf("messages = %d, want 1", len(messages))
	}
	assertPlacePhotoMessage(t, messages[0], baseline.Text, tc)
}

func assertPlacePhotoMessage(t *testing.T, got app.Message, baselineText string, tc placePhotoCase) {
	t.Helper()
	if got.PreviewURL != tc.wantPreview {
		t.Errorf("PreviewURL = %q, want %q", got.PreviewURL, tc.wantPreview)
	}
	wantText := baselineText + tc.wantSuffix
	if got.Text != wantText {
		t.Errorf("Text = %q, want %q", got.Text, wantText)
	}
	if tc.photos != nil && len(tc.photos.calls) != tc.wantCalls {
		t.Errorf("photo calls = %d, want %d", len(tc.photos.calls), tc.wantCalls)
	}
}

func TestOutboxPlacePhotos(t *testing.T) {
	samplePhoto := makePlacePhoto(
		"https://upload.wikimedia.org/960px-Paris.jpg",
		"https://commons.wikimedia.org/wiki/File:Paris.jpg",
		"Jane, CC BY 4.0",
	)
	for _, tc := range []placePhotoCase{
		{
			name:        "photo found",
			location:    []string{"Paris, France"},
			photos:      &fakePlacePhotos{photo: samplePhoto, ok: true},
			wantPreview: samplePhoto.URL,
			wantSuffix:  "\n" + `Photo: <a href="https://commons.wikimedia.org/wiki/File:Paris.jpg">Jane, CC BY 4.0</a>, Wikimedia Commons`,
			wantCalls:   1,
		},
		{
			name:      "no photo dependency",
			location:  []string{"Paris, France"},
			wantCalls: 0,
		},
		{
			name:      "remote location skips lookup",
			location:  []string{"Remote"},
			photos:    &fakePlacePhotos{photo: samplePhoto, ok: true},
			wantCalls: 0,
		},
		{
			name:         "slow lookup times out and sends plain message",
			location:     []string{"Paris, France"},
			photos:       &fakePlacePhotos{photo: samplePhoto, ok: true, delay: 40 * time.Millisecond},
			photoTimeout: 5 * time.Millisecond,
			wantCalls:    1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runPlacePhotoCase(t, tc)
		})
	}
}

func TestOutboxUsesJobCompanyWithoutStoredCompany(t *testing.T) {
	f := newOutboxFixture(t)
	f.enqueue(t, "u1", jobID)
	job, err := f.store.GetJob(t.Context(), jobID)
	if err != nil {
		t.Fatal(err)
	}
	job.CompanyID = "co-unlisted-labs"
	job.CompanyName = "Unlisted Labs"
	if err := f.store.PutJob(t.Context(), job, job.Version); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.GetCompany(t.Context(), job.CompanyID); err == nil {
		t.Fatalf("expected no stored company for %s", job.CompanyID)
	}
	_, result := f.run(t, rg.Normal)
	if result.Sent != 1 {
		t.Fatalf("result = %+v, want Sent=1", result)
	}
	messages := f.notifier.messages()
	if len(messages) != 1 || !strings.Contains(messages[0].Text, "Company: Unlisted Labs") {
		t.Fatalf("messages = %+v, want Company: Unlisted Labs", messages)
	}
}
