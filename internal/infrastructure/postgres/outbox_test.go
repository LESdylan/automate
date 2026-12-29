package postgres

import (
	"slices"
	"testing"

	"github.com/univers42/jobRadar42/tests/contracts"
)

func TestFailClearsOutbox(t *testing.T) {
	db := fresh(t)
	now := contracts.Now()
	claimed := claimReady(t, db)
	if err := db.Outbox().Fail(t.Context(), now, "a", claimed.Version, now); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ query, want string }{
		{"SELECT count(*) FROM notification_outbox", "0"},
		{"SELECT count(*) FROM notification_intents", "1"},
		{"SELECT intent_id FROM job_matches WHERE user_id = 'u' AND job_id = 'a'", "a"},
		{"SELECT notification::json ->> 'Status' FROM job_matches WHERE user_id = 'u' AND job_id = 'a'", "failed"},
		{"SELECT version FROM job_matches WHERE user_id = 'u' AND job_id = 'a'", "3"},
	} {
		if got := queryColumn(t, db, tc.query); !slices.Equal(got, []string{tc.want}) {
			t.Fatalf("%s = %v, want %s", tc.query, got, tc.want)
		}
	}
}
