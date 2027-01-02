package bot_test

import (
	"fmt"
	"testing"

	"github.com/LESdylan/automate/internal/domain/tasks"
)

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
	want := "Queued. The draft arrives here once your computer is on."
	if got != want {
		t.Fatalf("reply = %q, want %q", got, want)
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
				if got := commandAs(t, *f, allowedUser, "/prep "+jobA); got != "Queued. The draft arrives here once your computer is on." {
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
