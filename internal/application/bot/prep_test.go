package bot_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/domain/candidates"
	"github.com/LESdylan/automate/internal/domain/tasks"
)

const queuedReply = "Queued. The draft arrives here once your computer is on."

func seedOpenPrepTasks(t *testing.T, f *botFixture, count int) {
	t.Helper()
	now := f.clock.Now()
	for i := range count {
		jid := fmt.Sprintf("job-%02d", i)
		id, err := tasks.NewID("prep", domainUser, jid)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.store.AddTask(t.Context(), tasks.Task{
			TaskID:    id,
			Recipe:    "prep",
			UserID:    domainUser,
			JobID:     jid,
			State:     tasks.Open,
			CreatedAt: now,
			UpdatedAt: now,
			ExpiresAt: now.Add(tasks.Lifetime),
		}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPrepQueuesTask(t *testing.T) {
	f := newBotFixture(t)
	got := f.command(t, "/prep "+jobA)
	if got != queuedReply {
		t.Fatalf("reply = %q, want %q", got, queuedReply)
	}
	list, err := f.store.ListTasks(t.Context(), tasks.Open, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Fatalf("open tasks = %d, want 1", len(list))
	}
	gotTask := list[0]
	wantID, err := tasks.NewID("prep", domainUser, jobA)
	if err != nil {
		t.Fatal(err)
	}
	if gotTask.TaskID != wantID || gotTask.Recipe != "prep" || gotTask.UserID != domainUser || gotTask.JobID != jobA || gotTask.State != tasks.Open {
		t.Fatalf("stored task = %+v", gotTask)
	}
	if !gotTask.CreatedAt.Equal(f.clock.Now()) {
		t.Errorf("CreatedAt = %v, want %v", gotTask.CreatedAt, f.clock.Now())
	}
	if !gotTask.ExpiresAt.Equal(f.clock.Now().Add(tasks.Lifetime)) {
		t.Errorf("ExpiresAt = %v, want %v", gotTask.ExpiresAt, f.clock.Now().Add(tasks.Lifetime))
	}
}

func TestPrepCommandTable(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, f *botFixture)
		user  int64
		text  string
		want  string
	}{
		{
			name: "member refused",
			user: memberTelegram,
			text: "/prep " + jobA,
			want: adminRefusal,
		},
		{
			name: "unknown job",
			user: allowedUser,
			text: "/prep missingjob",
			want: "Unknown job.",
		},
		{
			name: "malformed job",
			user: allowedUser,
			text: "/prep bad#job",
			want: "Unknown job.",
		},
		{
			name: "missing arg",
			user: allowedUser,
			text: "/prep",
			want: "Usage: /prep &lt;job id&gt;",
		},
		{
			name: "replay",
			setup: func(t *testing.T, f *botFixture) {
				t.Helper()
				if got := commandAs(t, *f, allowedUser, "/prep "+jobA); got != queuedReply {
					t.Fatalf("seed /prep = %q", got)
				}
			},
			user: allowedUser,
			text: "/prep " + jobA,
			want: "Already queued for this job.",
		},
		{
			name: "cap",
			setup: func(t *testing.T, f *botFixture) {
				t.Helper()
				seedOpenPrepTasks(t, f, tasks.MaxOpen)
			},
			user: allowedUser,
			text: "/prep " + jobA,
			want: "Too many drafts are waiting (20). Try again after one is delivered.",
		},
		{
			name: "nil store",
			setup: func(t *testing.T, f *botFixture) {
				t.Helper()
				f.deps.Tasks = nil
			},
			user: allowedUser,
			text: "/prep " + jobA,
			want: "Drafts are not configured.",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newBotFixture(t)
			f.cfg.AllowedUserIDs = append(f.cfg.AllowedUserIDs, memberTelegram)
			if tc.setup != nil {
				tc.setup(t, &f)
			}
			got := commandAs(t, f, tc.user, tc.text)
			if got != tc.want {
				t.Fatalf("reply = %q, want %q", got, tc.want)
			}
		})
	}
}

type draftPress struct {
	name     string
	setup    func(f *botFixture)
	user     int64
	data     string
	presses  int
	want     string
	wantOpen int
}

func TestDraftButton(t *testing.T) {
	for _, tc := range []draftPress{
		{name: "queues a draft", user: allowedUser, data: "prep:" + jobA, presses: 1, want: queuedReply, wantOpen: 1},
		{name: "pressed twice", user: allowedUser, data: "prep:" + jobA, presses: 2, want: "Already queued for this job.", wantOpen: 1},
		{name: "member refused", user: memberTelegram, data: "prep:" + jobA, presses: 1, want: adminRefusal},
		{name: "unknown job", user: allowedUser, data: "prep:missingjob", presses: 1, want: "Unknown job."},
		{name: "drafts off", setup: func(f *botFixture) { f.deps.Tasks = nil }, user: allowedUser, data: "prep:" + jobA, presses: 1, want: "Drafts are not configured."},
	} {
		t.Run(tc.name, func(t *testing.T) { assertDraftPress(t, tc) })
	}
}

func assertDraftPress(t *testing.T, tc draftPress) {
	t.Helper()
	f := newBotFixture(t)
	f.cfg.AllowedUserIDs = append(f.cfg.AllowedUserIDs, memberTelegram)
	if tc.setup != nil {
		tc.setup(&f)
	}
	var got string
	for i := range tc.presses {
		got = f.pressAs(t, int64(50+i), tc.user, tc.data)
	}
	if got != tc.want {
		t.Fatalf("answer = %q, want %q", got, tc.want)
	}
	if sent := f.messenger.messages(); len(sent) != 0 {
		t.Errorf("a button press sent a message: %+v", sent)
	}
	open, err := f.store.ListTasks(t.Context(), tasks.Open, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(open) != tc.wantOpen {
		t.Errorf("open tasks = %d, want %d", len(open), tc.wantOpen)
	}
}

type listedDrafts struct {
	name     string
	setup    func(t *testing.T, f *botFixture)
	user     int64
	text     string
	want     [][]app.Button
	wantText string
}

func TestMatchListsOfferADraftButtonPerJob(t *testing.T) {
	draftB := [][]app.Button{{{Text: "Draft 1", Data: "prep:" + jobB}}}
	for _, tc := range []listedDrafts{
		{name: "top", user: allowedUser, text: "/top", want: draftB},
		{name: "latest", user: allowedUser, text: "/latest", want: draftB},
		{name: "two jobs in list order", setup: func(t *testing.T, f *botFixture) {
			t.Helper()
			seedMatch(t, f.store, jobC, 95, f.clock.Now().Add(-3*time.Hour))
		}, user: allowedUser, text: "/top", want: [][]app.Button{{{Text: "Draft 1", Data: "prep:" + jobC}, {Text: "Draft 2", Data: "prep:" + jobB}}}},
		{name: "member gets none", user: memberTelegram, text: "/top", wantText: "Platform Engineer"},
		{name: "drafts off", setup: func(_ *testing.T, f *botFixture) { f.deps.Tasks = nil }, user: allowedUser, text: "/top"},
		{name: "nothing above the threshold", setup: lowerScore(jobB, 40), user: allowedUser, text: "/top", wantText: "Closest open jobs"},
		{name: "other commands", user: allowedUser, text: "/saved"},
	} {
		t.Run(tc.name, func(t *testing.T) { assertListedDrafts(t, tc) })
	}
}

func lowerScore(jobID string, score float64) func(*testing.T, *botFixture) {
	return func(t *testing.T, f *botFixture) {
		t.Helper()
		match, err := f.store.GetMatchByJob(t.Context(), domainUser, jobID)
		if err != nil {
			t.Fatal(err)
		}
		match.Score = score
		if err := f.store.PutMatch(t.Context(), match, match.Version); err != nil {
			t.Fatal(err)
		}
	}
}

func assertListedDrafts(t *testing.T, tc listedDrafts) {
	t.Helper()
	f := sharedFixture(t)
	memberMatch := candidates.JobMatch{UserID: memberUser, JobID: jobB, MatchedAt: f.clock.Now(), JobHash: "hash-" + jobB, Score: 90}
	if err := f.store.PutMatch(t.Context(), memberMatch, 0); err != nil {
		t.Fatal(err)
	}
	if tc.setup != nil {
		tc.setup(t, &f)
	}
	f.send(t, 60, tc.user, tc.text)
	sent := f.messenger.messages()
	got := sent[len(sent)-1]
	if !slices.EqualFunc(got.Buttons, tc.want, func(a, b []app.Button) bool { return slices.Equal(a, b) }) {
		t.Errorf("buttons = %+v, want %+v", got.Buttons, tc.want)
	}
	if !strings.Contains(got.Text, tc.wantText) {
		t.Errorf("text = %q, want it to contain %q", got.Text, tc.wantText)
	}
	if hint := strings.Contains(got.Text, "Draft buttons"); hint != (len(tc.want) > 0) {
		t.Errorf("hint present = %v with %d button rows: %q", hint, len(tc.want), got.Text)
	}
}
