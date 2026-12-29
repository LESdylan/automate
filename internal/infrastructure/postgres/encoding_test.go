package postgres

import (
	"encoding/base64"
	"errors"
	"slices"
	"testing"
	"time"

	app "github.com/univers42/jobRadar42/internal/application"
	"github.com/univers42/jobRadar42/internal/domain/candidates"
	"github.com/univers42/jobRadar42/internal/domain/sources"
)

func encoded(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }

func TestBounds(t *testing.T) {
	query := scope("sources")
	for _, tc := range []struct {
		name    string
		after   string
		through string
		limit   int
		cursor  string
		want    string
		fail    bool
	}{
		{"first page", "", "", 2, "", "", false},
		{"resume", "", "", 2, encoded(query + "lever:b"), "lever:b", false},
		{"foreign scope", "", "", 2, encoded(scope("members", "board") + "x"), "", true},
		{"malformed", "", "", 2, "!", "", true},
		{"zero limit", "", "", 0, "", "", true},
		{"negative limit", "", "", -1, "", "", true},
		{"not advancing", "lever:c", "", 2, encoded(query + "lever:b"), "", true},
		{"repeated key", "lever:b", "", 2, encoded(query + "lever:b"), "", true},
		{"upper bound", "", "19700101000000.000000000$", 2, encoded(query + "19700101000000.000000000$"), "", true},
		{"below upper bound", "", "19700101000000.000000000$", 2, encoded(query + "19700101000000.000000000#z"), "19700101000000.000000000#z", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := bounds(query, tc.after, tc.through, tc.limit, tc.cursor)
			if tc.fail {
				if !errors.Is(err, app.ErrInvalidCursor) {
					t.Fatalf("got %q, %v, want %v", got, err, app.ErrInvalidCursor)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("got %q, %v, want %q", got, err, tc.want)
			}
		})
	}
}

func TestPageOf(t *testing.T) {
	query := scope("sources")
	rows := []entry[string]{{key: "a", value: "a"}, {key: "b", value: "b"}, {key: "c", value: "c"}}
	for _, tc := range []struct {
		name    string
		limit   int
		visible func(string) (string, bool)
		items   []string
		cursor  string
	}{
		{"full page", 2, nil, []string{"a", "b"}, encoded(query + "b")},
		{"last page", 3, nil, []string{"a", "b", "c"}, ""},
		{"filtered", 2, func(v string) (string, bool) { return v, v != "a" }, []string{"b"}, encoded(query + "b")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			page := pageOf(query, slices.Clone(rows), tc.limit, tc.visible)
			if !slices.Equal(page.Items, tc.items) || page.Cursor != tc.cursor {
				t.Fatalf("got %+v, want %v %q", page, tc.items, tc.cursor)
			}
		})
	}
}

func TestMatchKeyRoundTrip(t *testing.T) {
	for _, at := range []time.Time{
		time.Unix(0, 0).UTC(),
		time.Unix(0, 1).UTC(),
		time.Date(2026, 1, 1, 12, 0, 0, 999999999, time.UTC),
	} {
		m := candidates.JobMatch{UserID: "u", JobID: "job", MatchedAt: at}
		key := app.MatchKey(m)
		inverted, jobID, ok := splitMatchKey(key)
		if !ok || jobID != "job" {
			t.Fatalf("%q: %q %q %v", key, inverted, jobID, ok)
		}
		got, err := matchedAt(inverted)
		if err != nil || !got.Equal(at) {
			t.Fatalf("got %v, %v, want %v", got, err, at)
		}
		if inverted != invert(stamp(at)) {
			t.Fatalf("inverted %q", inverted)
		}
	}
	for _, key := range []string{"", "MATCH#", "MATCH#short#job", "OTHER#19700101000000.000000000#job"} {
		if _, _, ok := splitMatchKey(key); ok {
			t.Fatalf("%q accepted", key)
		}
	}
}

func TestMemberPointerRoundTrip(t *testing.T) {
	for _, m := range []sources.Membership{
		{SourceID: "lever:board", ExternalID: "ext"},
		{SourceID: "other", ExternalID: "a#b"},
	} {
		key := memberPointer(m)
		sourceID, externalID, ok := splitMemberPointer(key)
		if !ok || sourceID != m.SourceID || externalID != m.ExternalID {
			t.Fatalf("%q: %q %q %v", key, sourceID, externalID, ok)
		}
	}
	for _, key := range []string{"", "board", "#ext", "board#"} {
		if _, _, ok := splitMemberPointer(key); ok {
			t.Fatalf("%q accepted", key)
		}
	}
}

func TestOutboxKeyRoundTrip(t *testing.T) {
	at := time.Date(2026, 1, 1, 12, 0, 0, 123456000, time.UTC)
	key := outboxKey(at, "intent")
	due, id, ok := splitOutboxKey(key)
	if !ok || id != "intent" || !due.Equal(at) {
		t.Fatalf("%q: %v %q %v", key, due, id, ok)
	}
	for _, bad := range []string{"", "short", "19700101000000.000000000", "not-a-time#id"} {
		if _, _, ok := splitOutboxKey(bad); ok {
			t.Fatalf("%q accepted", bad)
		}
	}
}
