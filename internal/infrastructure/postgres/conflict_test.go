package postgres

import (
	"encoding/base64"
	"errors"
	"testing"
	"time"

	app "github.com/univers42/jobRadar42/internal/application"
	"github.com/univers42/jobRadar42/internal/domain"
	"github.com/univers42/jobRadar42/internal/domain/applications"
	"github.com/univers42/jobRadar42/internal/domain/candidates"
	"github.com/univers42/jobRadar42/internal/domain/events"
	"github.com/univers42/jobRadar42/internal/domain/jobs"
	"github.com/univers42/jobRadar42/internal/domain/sources"
	rg "github.com/univers42/jobRadar42/pkg/resourcegovernor"
	"github.com/univers42/jobRadar42/tests/contracts"
)

func pageSource(token string) sources.Source {
	return sources.Source{
		SourceID: "lever:" + token, Token: token, Provider: sources.Lever, CompanyID: "company",
		State: sources.Active, Priority: sources.Normal,
	}
}

func pageDelta(id string) app.JobDelta {
	now := contracts.Now()
	job := jobs.Job{
		SourceID: "board", ExternalID: id, JobID: id, CompanyID: "company", ContentHash: "hash",
		Status: jobs.Active, FirstObservedAt: now, LastUpdatedAt: now, LastObservedAt: now,
	}
	return app.JobDelta{
		Job:    job,
		Member: sources.Membership{SourceID: job.SourceID, ExternalID: id, JobID: id, State: "active", ContentHash: "hash", PendingMatch: true},
		Add:    []jobs.DedupKey{{Kind: "U", Hash: "url", JobID: id}},
	}
}

func pageMatch(id string) candidates.JobMatch {
	return candidates.JobMatch{UserID: "u", JobID: id, MatchedAt: contracts.Now(), JobHash: "hash"}
}

func pageIntent(id string) (candidates.NotificationOutbox, candidates.Notification) {
	m := pageMatch(id)
	expiry := contracts.Now().Add(30 * 24 * time.Hour)
	row := candidates.NotificationOutbox{
		ID: id, UserID: m.UserID, JobID: id, MatchKey: app.MatchKey(m), DueAt: contracts.Now(),
		ExpiresAt: expiry, DispatchState: "pending",
	}
	notice := candidates.Notification{
		ID: id, UserID: m.UserID, JobID: id, ChatID: "chat", CreatedAt: contracts.Now(),
		ExpiresAt: expiry, Status: "pending",
	}
	return row, notice
}

func pageEvent(id string) events.Envelope {
	return events.Envelope{
		ID: id, Type: events.JobMatched, SchemaVersion: 1, OccurredAt: contracts.Now(),
		CorrelationID: id, IdempotencyKey: id, Payload: []byte("{}"),
	}
}

func seedPages(t *testing.T, db *DB) {
	t.Helper()
	ctx := t.Context()
	for _, id := range []string{"a", "b", "c"} {
		if err := db.Sources().PutSource(ctx, pageSource(id), 0); err != nil {
			t.Fatal(err)
		}
		if err := db.Jobs().ApplyDelta(ctx, pageDelta(id)); err != nil {
			t.Fatal(err)
		}
		if err := db.Matches().PutMatch(ctx, pageMatch(id), 0); err != nil {
			t.Fatal(err)
		}
		a, err := applications.NewApplication("u", id, contracts.Now(), "u", "init-"+id)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Applications().PutApplication(ctx, a, 0); err != nil {
			t.Fatal(err)
		}
		feedback := candidates.UserFeedback{
			UserID: "u", JobID: id, ActionID: "like-" + id, ChangedAt: contracts.Now(), Preference: candidates.More,
		}
		if err := db.Applications().PutFeedback(ctx, feedback, 0); err != nil {
			t.Fatal(err)
		}
		row, notice := pageIntent(id)
		if err := db.Outbox().Enqueue(ctx, row, notice, 1); err != nil {
			t.Fatal(err)
		}
		if err := db.Events().AppendEvent(ctx, pageEvent(id)); err != nil {
			t.Fatal(err)
		}
	}
	alias := sources.Membership{SourceID: "other", ExternalID: "z", JobID: "a", ContentHash: "hash", State: "active", AliasOf: new("a")}
	if err := db.Jobs().PutMembership(ctx, alias, 0); err != nil {
		t.Fatal(err)
	}
}

func TestCursorTampering(t *testing.T) {
	db := fresh(t)
	seedPages(t, db)
	ctx := t.Context()
	now := contracts.Now()
	listers := []struct {
		name string
		list func(int, string) (string, error)
	}{
		{"sources", func(n int, c string) (string, error) {
			p, err := db.Sources().ListSources(ctx, n, c)
			return p.Cursor, err
		}},
		{"memberships", func(n int, c string) (string, error) {
			p, err := db.Jobs().ListMemberships(ctx, "board", n, c)
			return p.Cursor, err
		}},
		{"job memberships", func(n int, c string) (string, error) {
			p, err := db.Jobs().ListJobMemberships(ctx, "a", n, c)
			return p.Cursor, err
		}},
		{"dedup", func(n int, c string) (string, error) {
			p, err := db.Jobs().ListDedup(ctx, "U", "url", n, c)
			return p.Cursor, err
		}},
		{"matches", func(n int, c string) (string, error) {
			p, err := db.Matches().ListMatches(ctx, "u", n, c)
			return p.Cursor, err
		}},
		{"applications", func(n int, c string) (string, error) {
			p, err := db.Applications().ListApplications(ctx, "u", n, c)
			return p.Cursor, err
		}},
		{"feedback", func(n int, c string) (string, error) {
			p, err := db.Applications().ListFeedback(ctx, "u", n, c)
			return p.Cursor, err
		}},
		{"due", func(n int, c string) (string, error) {
			p, err := db.Outbox().ListDue(ctx, now, n, c)
			return p.Cursor, err
		}},
		{"events", func(n int, c string) (string, error) {
			p, err := db.Events().ListEvents(ctx, "", n, c)
			return p.Cursor, err
		}},
	}
	cursors := make([]string, len(listers))
	for i, l := range listers {
		cursor, err := l.list(1, "")
		if err != nil {
			t.Fatalf("%s: %v", l.name, err)
		}
		if cursor == "" {
			t.Fatalf("%s: no cursor", l.name)
		}
		cursors[i] = cursor
	}
	for i, l := range listers {
		t.Run(l.name, func(t *testing.T) {
			flipped := []byte(cursors[i])
			if flipped[0] == 'A' {
				flipped[0] = 'B'
			} else {
				flipped[0] = 'A'
			}
			bad := []string{"!", string(flipped)}
			for j, other := range cursors {
				if j != i {
					bad = append(bad, other)
				}
			}
			for _, cursor := range bad {
				if _, err := l.list(1, cursor); !errors.Is(err, app.ErrInvalidCursor) {
					t.Fatalf("cursor %q: got %v, want %v", cursor, err, app.ErrInvalidCursor)
				}
			}
			if _, err := l.list(0, ""); !errors.Is(err, app.ErrInvalidCursor) {
				t.Fatalf("limit 0: got %v, want %v", err, app.ErrInvalidCursor)
			}
		})
	}
}

func TestCursorUpperBound(t *testing.T) {
	db := fresh(t)
	seedPages(t, db)
	ctx := t.Context()
	now := contracts.Now()
	beyond := base64.RawURLEncoding.EncodeToString([]byte(scope("due", stamp(now)) + stamp(now) + "$"))
	if _, err := db.Outbox().ListDue(ctx, now, 1, beyond); !errors.Is(err, app.ErrInvalidCursor) {
		t.Fatalf("got %v, want %v", err, app.ErrInvalidCursor)
	}
}

func TestWriteConflicts(t *testing.T) {
	now := contracts.Now()
	for _, tc := range []struct {
		name string
		want error
		run  func(*testing.T, *DB) error
	}{
		{"source", app.ErrConflict, func(t *testing.T, db *DB) error {
			v := pageSource("a")
			if err := db.Sources().PutSource(t.Context(), v, 0); err != nil {
				t.Fatal(err)
			}
			v.CompanyName = "other"
			return db.Sources().PutSource(t.Context(), v, 0)
		}},
		{"company", app.ErrConflict, func(t *testing.T, db *DB) error {
			v := sources.Company{CompanyID: "company", Countries: new([]string{})}
			if err := db.Sources().PutCompany(t.Context(), v, 0); err != nil {
				t.Fatal(err)
			}
			v.Name = "other"
			return db.Sources().PutCompany(t.Context(), v, 0)
		}},
		{"job", app.ErrConflict, func(t *testing.T, db *DB) error {
			d := pageDelta("a")
			if err := db.Jobs().ApplyDelta(t.Context(), d); err != nil {
				t.Fatal(err)
			}
			d.Job.Title = new("other")
			return db.Jobs().PutJob(t.Context(), d.Job, 0)
		}},
		{"membership", app.ErrConflict, func(t *testing.T, db *DB) error {
			d := pageDelta("a")
			if err := db.Jobs().ApplyDelta(t.Context(), d); err != nil {
				t.Fatal(err)
			}
			d.Member.PendingMatch = false
			return db.Jobs().PutMembership(t.Context(), d.Member, 0)
		}},
		{"dedup put", app.ErrConflict, func(t *testing.T, db *DB) error {
			d := pageDelta("a")
			if err := db.Jobs().ApplyDelta(t.Context(), d); err != nil {
				t.Fatal(err)
			}
			return db.Jobs().PutDedup(t.Context(), d.Add[0], 5)
		}},
		{"dedup delete", app.ErrConflict, func(t *testing.T, db *DB) error {
			d := pageDelta("a")
			if err := db.Jobs().ApplyDelta(t.Context(), d); err != nil {
				t.Fatal(err)
			}
			return db.Jobs().DeleteDedup(t.Context(), d.Add[0], 5)
		}},
		{"delta", app.ErrConflict, func(t *testing.T, db *DB) error {
			d := pageDelta("a")
			if err := db.Jobs().ApplyDelta(t.Context(), d); err != nil {
				t.Fatal(err)
			}
			d.Job.Title = new("other")
			return db.Jobs().ApplyDelta(t.Context(), d)
		}},
		{"match", app.ErrConflict, func(t *testing.T, db *DB) error {
			m := pageMatch("a")
			if err := db.Matches().PutMatch(t.Context(), m, 0); err != nil {
				t.Fatal(err)
			}
			m.Score = 10
			return db.Matches().PutMatch(t.Context(), m, 0)
		}},
		{"user", app.ErrConflict, func(t *testing.T, db *DB) error {
			v := candidates.User{UserID: "u", TelegramUserID: "tg"}
			if err := db.Matches().PutUser(t.Context(), v, 0); err != nil {
				t.Fatal(err)
			}
			v.TelegramUserID = "other"
			return db.Matches().PutUser(t.Context(), v, 0)
		}},
		{"profile", app.ErrConflict, func(t *testing.T, db *DB) error {
			v := candidates.CandidateProfile{UserID: "u", Skills: new([]string{})}
			if err := db.Matches().PutProfile(t.Context(), v, 0); err != nil {
				t.Fatal(err)
			}
			v.ExperienceYears = new(3.0)
			return db.Matches().PutProfile(t.Context(), v, 0)
		}},
		{"preferences", app.ErrConflict, func(t *testing.T, db *DB) error {
			v := candidates.UserPreferences{UserID: "u", Weights: map[string]float64{"skills": 0}}
			if err := db.Matches().PutPreferences(t.Context(), v, 0); err != nil {
				t.Fatal(err)
			}
			v.Threshold = 70
			return db.Matches().PutPreferences(t.Context(), v, 0)
		}},
		{"application", app.ErrConflict, func(t *testing.T, db *DB) error {
			a, err := applications.NewApplication("u", "a", now, "u", "init")
			if err != nil {
				t.Fatal(err)
			}
			if err := db.Applications().PutApplication(t.Context(), a, 0); err != nil {
				t.Fatal(err)
			}
			b, err := applications.TransitionBy(a, applications.Saved, now, "u", "save")
			if err != nil {
				t.Fatal(err)
			}
			return db.Applications().PutApplication(t.Context(), b, 0)
		}},
		{"feedback", app.ErrConflict, func(t *testing.T, db *DB) error {
			v := candidates.UserFeedback{UserID: "u", JobID: "a", ActionID: "like", ChangedAt: now, Preference: candidates.More}
			if err := db.Applications().PutFeedback(t.Context(), v, 0); err != nil {
				t.Fatal(err)
			}
			v.ActionID = "other"
			return db.Applications().PutFeedback(t.Context(), v, 0)
		}},
		{"enqueue", app.ErrConflict, func(t *testing.T, db *DB) error {
			if err := db.Matches().PutMatch(t.Context(), pageMatch("a"), 0); err != nil {
				t.Fatal(err)
			}
			row, notice := pageIntent("a")
			if err := db.Outbox().Enqueue(t.Context(), row, notice, 1); err != nil {
				t.Fatal(err)
			}
			row.Payload = "different"
			return db.Outbox().Enqueue(t.Context(), row, notice, 1)
		}},
		{"claim", app.ErrConflict, func(t *testing.T, db *DB) error {
			claimReady(t, db)
			_, err := db.Outbox().Claim(t.Context(), now, "a", 99)
			return err
		}},
		{"deliver", app.ErrConflict, func(t *testing.T, db *DB) error {
			claimed := claimReady(t, db)
			return db.Outbox().Deliver(t.Context(), now, "a", claimed.Version+1, now)
		}},
		{"retry", app.ErrConflict, func(t *testing.T, db *DB) error {
			claimed := claimReady(t, db)
			return db.Outbox().Retry(t.Context(), now, "a", claimed.Version+1, now.Add(time.Second))
		}},
		{"uncertain", app.ErrConflict, func(t *testing.T, db *DB) error {
			claimed := claimReady(t, db)
			return db.Outbox().MarkUncertain(t.Context(), now, "a", claimed.Version+1)
		}},
		{"fail", app.ErrConflict, func(t *testing.T, db *DB) error {
			claimed := claimReady(t, db)
			return db.Outbox().Fail(t.Context(), now, "a", claimed.Version+1, now)
		}},
		{"fail without time", app.ErrConflict, func(t *testing.T, db *DB) error {
			claimed := claimReady(t, db)
			return db.Outbox().Fail(t.Context(), now, "a", claimed.Version, time.Time{})
		}},
		{"event", app.ErrConflict, func(t *testing.T, db *DB) error {
			e := pageEvent("a")
			if err := db.Events().AppendEvent(t.Context(), e); err != nil {
				t.Fatal(err)
			}
			e.Payload = []byte("[]")
			return db.Events().AppendEvent(t.Context(), e)
		}},
		{"state", app.ErrConflict, func(t *testing.T, db *DB) error {
			v := domain.SystemState{Mode: "NORMAL"}
			if err := db.State().PutState(t.Context(), v, 0); err != nil {
				t.Fatal(err)
			}
			return db.State().PutState(t.Context(), v, 0)
		}},
		{"transition", app.ErrConflict, func(t *testing.T, db *DB) error {
			paused := domain.SystemState{
				Paused: true, ManualPause: true, Mode: "PAUSED",
				Reason: new("maintenance"), Actor: new("operator"), ChangedAt: new(now),
			}
			if err := db.State().AppendTransition(t.Context(), paused, 0, pauseEvent("pause")); err != nil {
				t.Fatal(err)
			}
			return db.State().AppendTransition(t.Context(), paused, 0, pauseEvent("pause-2"))
		}},
		{"acquire", app.ErrConflict, func(t *testing.T, db *DB) error {
			if _, err := db.State().AcquireLease(t.Context(), "tick", "a", time.Minute, now); err != nil {
				t.Fatal(err)
			}
			_, err := db.State().AcquireLease(t.Context(), "tick", "b", time.Minute, now)
			return err
		}},
		{"renew", app.ErrConflict, func(t *testing.T, db *DB) error {
			lease, err := db.State().AcquireLease(t.Context(), "tick", "a", time.Minute, now)
			if err != nil {
				t.Fatal(err)
			}
			lease.Owner = new("wrong")
			_, err = db.State().RenewLease(t.Context(), lease, time.Minute, now)
			return err
		}},
		{"release", app.ErrConflict, func(t *testing.T, db *DB) error {
			lease, err := db.State().AcquireLease(t.Context(), "tick", "a", time.Minute, now)
			if err != nil {
				t.Fatal(err)
			}
			lease.Owner = new("wrong")
			return db.State().ReleaseLease(t.Context(), lease)
		}},
		{"cursor", app.ErrConflict, func(t *testing.T, db *DB) error {
			if err := db.State().AdvanceCursor(t.Context(), "consumer", "b", 0); err != nil {
				t.Fatal(err)
			}
			return db.State().AdvanceCursor(t.Context(), "consumer", "c", 0)
		}},
		{"offset", app.ErrConflict, func(t *testing.T, db *DB) error {
			if err := db.State().AdvanceTelegramOffset(t.Context(), 0, nil); err != nil {
				t.Fatal(err)
			}
			return db.State().AdvanceTelegramOffset(t.Context(), 4, nil)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := fresh(t)
			err := tc.run(t, db)
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
}

func claimReady(t *testing.T, db *DB) candidates.NotificationOutbox {
	t.Helper()
	ctx := t.Context()
	if err := db.Matches().PutMatch(ctx, pageMatch("a"), 0); err != nil {
		t.Fatal(err)
	}
	row, notice := pageIntent("a")
	if err := db.Outbox().Enqueue(ctx, row, notice, 1); err != nil {
		t.Fatal(err)
	}
	claimed, err := db.Outbox().Claim(ctx, row.DueAt, row.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	return claimed
}

func pauseEvent(id string) events.Envelope {
	e := pageEvent(id)
	e.Type = events.SystemPaused
	return e
}

func TestGovernorConflicts(t *testing.T) {
	now := contracts.Now()
	periods := []string{"M#1970-01"}
	reservation := rg.Reservation{
		ID: "first", Periods: periods, Reserved: rg.ResourceCost{"requests": 3},
		State: rg.Open, ValidUntil: now.Add(time.Minute),
	}
	claims := []rg.Claim{{Period: periods[0], MaxClaimed: rg.ResourceCost{"requests": 10}}}
	for _, tc := range []struct {
		name string
		run  func(*testing.T, *DB) error
	}{
		{"state", func(t *testing.T, db *DB) error {
			ctx := t.Context()
			state, err := db.Governor().LoadState(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if err := db.Governor().SaveState(ctx, state); err != nil {
				t.Fatal(err)
			}
			return db.Governor().SaveState(ctx, state)
		}},
		{"create", func(t *testing.T, db *DB) error {
			ctx := t.Context()
			state, err := db.Governor().LoadState(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.Governor().Create(ctx, reservation, claims, state); err != nil {
				t.Fatal(err)
			}
			other := reservation
			other.ID = "second"
			_, err = db.Governor().Create(ctx, other, claims, state)
			return err
		}},
		{"claim version", func(t *testing.T, db *DB) error {
			ctx := t.Context()
			state, err := db.Governor().LoadState(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.Governor().Create(ctx, reservation, claims, state); err != nil {
				t.Fatal(err)
			}
			current, err := db.Governor().LoadState(ctx)
			if err != nil {
				t.Fatal(err)
			}
			other := reservation
			other.ID = "second"
			stale := []rg.Claim{{Period: periods[0], Version: 99, MaxClaimed: rg.ResourceCost{"requests": 10}}}
			_, err = db.Governor().Create(ctx, other, stale, current)
			return err
		}},
		{"transition", func(t *testing.T, db *DB) error {
			ctx := t.Context()
			state, err := db.Governor().LoadState(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.Governor().Create(ctx, reservation, claims, state); err != nil {
				t.Fatal(err)
			}
			started := reservation
			started.StartedAt = new(now)
			return db.Governor().Transition(ctx, reservation, started, state)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := fresh(t)
			if err := tc.run(t, db); !errors.Is(err, rg.ErrConflict) {
				t.Fatalf("got %v, want %v", err, rg.ErrConflict)
			}
		})
	}
}
