package tasks_test

import (
	"strings"
	"testing"
	"time"

	"github.com/LESdylan/automate/internal/domain/tasks"
)

func TestNewID(t *testing.T) {
	maxPart := strings.Repeat("a", 64)
	tooLong := strings.Repeat("a", 65)
	for _, tc := range []struct {
		name                  string
		recipe, userID, jobID string
		want                  string
		wantErr               bool
	}{
		{"valid", "cover", "user_1", "job-2.3:4", "cover#user_1#job-2.3:4", false},
		{"max length", maxPart, maxPart, maxPart, maxPart + "#" + maxPart + "#" + maxPart, false},
		{"empty recipe", "", "u", "j", "", true},
		{"empty user", "r", "", "j", "", true},
		{"empty job", "r", "u", "", "", true},
		{"too long recipe", tooLong, "u", "j", "", true},
		{"too long user", "r", tooLong, "j", "", true},
		{"too long job", "r", "u", tooLong, "", true},
		{"hash in recipe", "a#b", "u", "j", "", true},
		{"hash in user", "r", "a#b", "j", "", true},
		{"hash in job", "r", "u", "a#b", "", true},
		{"space", "r 1", "u", "j", "", true},
		{"slash", "r/1", "u", "j", "", true},
		{"non ascii", "r", "ü", "j", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tasks.NewID(tc.recipe, tc.userID, tc.jobID)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("NewID(%q, %q, %q) = %q, want error", tc.recipe, tc.userID, tc.jobID, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("NewID(%q, %q, %q): %v", tc.recipe, tc.userID, tc.jobID, err)
			}
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestValidate(t *testing.T) {
	now := time.Unix(1000, 0).UTC()
	exp := now.Add(tasks.Lifetime)
	id, err := tasks.NewID("cover", "u1", "j1")
	if err != nil {
		t.Fatal(err)
	}
	base := func() tasks.Task {
		return tasks.Task{
			TaskID:    id,
			Recipe:    "cover",
			UserID:    "u1",
			JobID:     "j1",
			State:     tasks.Open,
			CreatedAt: now,
			ExpiresAt: exp,
		}
	}
	for _, tc := range []struct {
		name    string
		mutate  func(*tasks.Task)
		wantErr bool
	}{
		{"valid open", func(*tasks.Task) {}, false},
		{"valid done with result", func(v *tasks.Task) {
			v.State = tasks.Done
			v.Result = strings.Repeat("x", tasks.MaxResultBytes)
			v.Tool = strings.Repeat("t", 32)
		}, false},
		{"valid done failed", func(v *tasks.Task) {
			v.State = tasks.Done
			v.Failed = true
			v.Attempts = 3
			v.PartsSent = 1
		}, false},
		{"mismatched id", func(v *tasks.Task) { v.TaskID = "other#u1#j1" }, true},
		{"invalid part", func(v *tasks.Task) { v.Recipe = "bad#part" }, true},
		{"invalid state", func(v *tasks.Task) { v.State = "pending" }, true},
		{"negative attempts", func(v *tasks.Task) { v.Attempts = -1 }, true},
		{"negative parts sent", func(v *tasks.Task) { v.PartsSent = -1 }, true},
		{"result too long", func(v *tasks.Task) {
			v.State = tasks.Done
			v.Result = strings.Repeat("x", tasks.MaxResultBytes+1)
		}, true},
		{"result invalid utf8", func(v *tasks.Task) {
			v.State = tasks.Done
			v.Result = "\xff\xfe"
		}, true},
		{"tool too long", func(v *tasks.Task) { v.Tool = strings.Repeat("t", 33) }, true},
		{"missing created_at", func(v *tasks.Task) { v.CreatedAt = time.Time{} }, true},
		{"missing expires_at", func(v *tasks.Task) { v.ExpiresAt = time.Time{} }, true},
		{"open with result", func(v *tasks.Task) { v.Result = "draft" }, true},
		{"open with failed", func(v *tasks.Task) { v.Failed = true }, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := base()
			tc.mutate(&v)
			err := v.Validate()
			if tc.wantErr && err == nil {
				t.Fatalf("Validate() succeeded, want error")
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("Validate() = %v, want nil", err)
			}
		})
	}
}
