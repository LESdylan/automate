package sqlite

import (
	"encoding/base64"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/domain/candidates"
	"github.com/LESdylan/automate/internal/domain/events"
	"github.com/LESdylan/automate/internal/domain/jobs"
	"github.com/LESdylan/automate/internal/domain/sources"
	"github.com/LESdylan/automate/internal/infrastructure/sqlstore"
	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
)

type rowCounts struct {
	jobs, memberships, dedup, outbox, intents, events, reservations, ledger int64
}

func countRows(t *testing.T, db *DB) rowCounts {
	t.Helper()
	var c rowCounts
	for _, q := range []struct {
		query string
		dst   *int64
	}{
		{"SELECT count(*) FROM jobs", &c.jobs},
		{"SELECT count(*) FROM source_memberships", &c.memberships},
		{"SELECT count(*) FROM dedup_keys", &c.dedup},
		{"SELECT count(*) FROM notification_outbox", &c.outbox},
		{"SELECT count(*) FROM notification_intents", &c.intents},
		{"SELECT count(*) FROM integration_events", &c.events},
		{"SELECT count(*) FROM resource_reservations", &c.reservations},
		{"SELECT count(*) FROM resource_usage_ledger", &c.ledger},
	} {
		if err := db.handle.QueryRowContext(t.Context(), q.query).Scan(q.dst); err != nil {
			t.Fatal(err)
		}
	}
	return c
}

func retentionJob(id string, observed time.Time) jobs.Job {
	return jobs.Job{
		JobID: id, ExternalID: id, SourceID: "board", CompanyID: "company", ContentHash: "hash",
		Status: jobs.Active, FirstObservedAt: observed, LastObservedAt: observed, LastUpdatedAt: observed,
	}
}

func retentionMember(id string, ended *time.Time) sources.Membership {
	state := "active"
	if ended != nil {
		state = "expired"
	}
	return sources.Membership{
		SourceID: "board", ExternalID: id, JobID: id, ContentHash: "hash", State: state, EndedAt: ended,
	}
}

func retentionEvent(id string, at time.Time) events.Envelope {
	return events.Envelope{
		ID: id, Type: events.JobMatched, SchemaVersion: 1, OccurredAt: at,
		CorrelationID: id, IdempotencyKey: id, Payload: []byte("{}"),
	}
}

func enqueueRetention(t *testing.T, db *DB, id, jobID string, at, expiry time.Time) {
	t.Helper()
	ctx := t.Context()
	match := candidates.JobMatch{UserID: "u", JobID: jobID, MatchedAt: at, JobHash: "hash"}
	if err := db.Matches().PutMatch(ctx, match, 0); err != nil {
		t.Fatal(err)
	}
	row := candidates.NotificationOutbox{
		ID: id, UserID: "u", JobID: jobID, MatchKey: app.MatchKey(match),
		DueAt: at, ExpiresAt: expiry, DispatchState: "pending",
	}
	notice := candidates.Notification{
		ID: id, UserID: "u", JobID: jobID, ChatID: "chat", CreatedAt: at, ExpiresAt: expiry, Status: "pending",
	}
	if err := db.Outbox().Enqueue(ctx, row, notice, 1); err != nil {
		t.Fatal(err)
	}
}

func seedPurgeGovernor(t *testing.T, db *DB, now func() time.Time) {
	t.Helper()
	ctx := t.Context()
	governor, err := rg.New(db.Governor(), now, rg.Policy{
		Limits: []rg.Limit{{Resource: "requests", Period: "month", Limit: 1000}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := governor.Reserve(ctx, "settled", rg.ResourceCost{"requests": 3}); err != nil {
		t.Fatal(err)
	}
	if err := governor.Commit(ctx, "settled", rg.ResourceCost{"requests": 3}); err != nil {
		t.Fatal(err)
	}
	if _, err := governor.Reserve(ctx, "open", rg.ResourceCost{"requests": 3}); err != nil {
		t.Fatal(err)
	}
}

func seedPurgeRetention(t *testing.T, db *DB, now func() time.Time, start time.Time) {
	t.Helper()
	ctx := t.Context()
	day := 24 * time.Hour
	live := retentionJob("live", start)
	old := retentionJob("old", start.Add(-100*day))
	recent := retentionJob("recent", start.Add(-100*day))
	recent.Status, recent.ExpiredAt, recent.ExpiresAt = jobs.Expired, new(start), new(start)
	recent.LastObservedAt, recent.LastUpdatedAt = start, start
	for _, job := range []jobs.Job{live, old, recent} {
		if err := db.Jobs().PutJob(ctx, job, 0); err != nil {
			t.Fatal(err)
		}
	}
	for _, key := range []jobs.DedupKey{
		{Kind: "U", Hash: "url-live", JobID: "live"},
		{Kind: "U", Hash: "url-old", JobID: "old"},
	} {
		if err := db.Jobs().PutDedup(ctx, key, 0); err != nil {
			t.Fatal(err)
		}
	}
	old.Status, old.ExpiredAt, old.ExpiresAt = jobs.Expired, new(start.Add(-91*day)), new(start.Add(-91*day))
	old.LastObservedAt, old.LastUpdatedAt = start.Add(-91*day), start.Add(-91*day)
	if err := db.Jobs().PutJob(ctx, old, 1); err != nil {
		t.Fatal(err)
	}
	for _, member := range []sources.Membership{
		retentionMember("live", nil),
		retentionMember("old", new(start.Add(-91*day))),
		retentionMember("recent", new(start)),
	} {
		if err := db.Jobs().PutMembership(ctx, member, 0); err != nil {
			t.Fatal(err)
		}
	}
	enqueueRetention(t, db, "intent-old", "old", start, start.Add(day))
	enqueueRetention(t, db, "intent-live", "live", start, start.Add(20*day))
	if err := db.Events().AppendEvent(ctx, retentionEvent("event-old", start)); err != nil {
		t.Fatal(err)
	}
	if err := db.Events().AppendEvent(ctx, retentionEvent("event-new", start.Add(8*day))); err != nil {
		t.Fatal(err)
	}
	seedPurgeGovernor(t, db, now)
}

func TestPurgeRetention(t *testing.T) {
	db, clock := openInternal(t, filepath.Join(t.TempDir(), "jobradar.db"))
	ctx := t.Context()
	start := clock.at
	day := 24 * time.Hour
	seedPurgeRetention(t, db, clock.Now, start)

	clock.at = start.Add(8 * day)
	for _, phase := range []struct {
		name    string
		after   time.Duration
		deleted int64
		want    rowCounts
	}{
		{"expired only", 8 * day, 6, rowCounts{jobs: 2, memberships: 2, dedup: 1, outbox: 1, intents: 1, events: 1, reservations: 2, ledger: 1}},
		{"repeat", 8 * day, 0, rowCounts{jobs: 2, memberships: 2, dedup: 1, outbox: 1, intents: 1, events: 1, reservations: 2, ledger: 1}},
		{"late", 400 * day, 5, rowCounts{jobs: 1, memberships: 1, dedup: 1, outbox: 0, intents: 0, events: 0, reservations: 2, ledger: 1}},
	} {
		t.Run(phase.name, func(t *testing.T) {
			at := start.Add(phase.after)
			deleted, err := db.Purge(ctx, at)
			if err != nil {
				t.Fatal(err)
			}
			if deleted != phase.deleted {
				t.Fatalf("deleted %d, want %d", deleted, phase.deleted)
			}
			if got := countRows(t, db); got != phase.want {
				t.Fatalf("got %+v, want %+v", got, phase.want)
			}
		})
	}
	if _, err := db.Jobs().GetJob(ctx, "live"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Governor().Get(ctx, "open"); err != nil {
		t.Fatal(err)
	}
}

func TestPurgeBatchBound(t *testing.T) {
	db, clock := openInternal(t, filepath.Join(t.TempDir(), "jobradar.db"))
	ctx := t.Context()
	start := clock.at
	expired := start.Add(-91 * 24 * time.Hour)
	total := int64(purgeBatch + 5)
	for i := range total {
		job := retentionJob(fmt.Sprintf("job-%04d", i), start.Add(-100*24*time.Hour))
		job.Status, job.ExpiredAt, job.ExpiresAt = jobs.Expired, new(expired), new(expired)
		job.LastObservedAt, job.LastUpdatedAt = expired, expired
		if err := db.Jobs().PutJob(ctx, job, 0); err != nil {
			t.Fatal(err)
		}
	}
	for _, phase := range []struct {
		name    string
		deleted int64
		left    int64
	}{
		{"first batch", purgeBatch, 5},
		{"remainder", 5, 0},
	} {
		t.Run(phase.name, func(t *testing.T) {
			deleted, err := db.Purge(ctx, start)
			if err != nil {
				t.Fatal(err)
			}
			if deleted != phase.deleted {
				t.Fatalf("deleted %d, want %d", deleted, phase.deleted)
			}
			if got := countRows(t, db).jobs; got != phase.left {
				t.Fatalf("%d jobs left, want %d", got, phase.left)
			}
		})
	}
}

func TestListDueResumesFromACursorAtTheZeroTime(t *testing.T) {
	db, _ := openInternal(t, filepath.Join(t.TempDir(), "jobradar.db"))
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	enqueueRetention(t, db, "n1", "job1", at, at.Add(time.Hour))
	through := at.Add(time.Minute)
	cursor := base64.RawURLEncoding.EncodeToString([]byte(sqlstore.Scope("due", sqlstore.Stamp(through)) + sqlstore.Stamp(time.Time{}) + "#a"))
	page, err := db.Outbox().ListDue(t.Context(), through, 10, cursor)
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("items %d, err %v", len(page.Items), err)
	}
}
