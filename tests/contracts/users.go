package contracts

import (
	"fmt"
	"testing"
	"time"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/domain/applications"
	"github.com/LESdylan/automate/internal/domain/candidates"
	"github.com/LESdylan/automate/internal/domain/events"
)

func match(id string) candidates.JobMatch {
	return candidates.JobMatch{UserID: "u", JobID: id, MatchedAt: Now(), JobHash: "hash"}
}

func RunMatchStore(t *testing.T, newStore func(*testing.T) app.MatchStore) {
	for _, name := range []string{"order", "version", "by job", "profile", "user", "preferences"} {
		t.Run(name, func(t *testing.T) {
			ctx, s := t.Context(), newStore(t)
			switch name {
			case "order":
				for _, id := range []string{"b", "a", "c"} {
					m := match(id)
					if id == "c" {
						m.MatchedAt = Now().Add(time.Nanosecond)
					}
					check(t, s.PutMatch(ctx, m, 0), nil)
				}
				list := func(n int, c string) (app.Page[candidates.JobMatch], error) { return s.ListMatches(ctx, "u", n, c) }
				order(t, list, func(m candidates.JobMatch) string { return m.JobID }, "c", "a", "b")
				p, err := list(1, "")
				check(t, err, nil)
				_, err = s.ListMatches(ctx, "u2", 1, p.Cursor)
				check(t, err, app.ErrInvalidCursor)
				_, err = s.GetMatch(ctx, "u2", app.MatchKey(match("b")))
				check(t, err, app.ErrNotFound)
			case "version":
				m := match("a")
				check(t, s.PutMatch(ctx, m, 0), nil)
				check(t, s.PutMatch(ctx, m, 0), nil)
				m.Score = 10
				check(t, s.PutMatch(ctx, m, 0), app.ErrConflict)
				check(t, s.PutMatch(ctx, m, 1), nil)
				got, err := s.GetMatch(ctx, "u", app.MatchKey(m))
				check(t, err, nil)
				m.Version = 2
				equal(t, got, m)
				m.MatchedAt = Now().Add(time.Second)
				check(t, s.PutMatch(ctx, m, 0), app.ErrConflict)
			case "by job":
				_, err := s.GetMatchByJob(ctx, "u", "a")
				check(t, err, app.ErrNotFound)
				m := match("a")
				check(t, s.PutMatch(ctx, m, 0), nil)
				m.Version = 1
				got, err := s.GetMatchByJob(ctx, "u", "a")
				check(t, err, nil)
				equal(t, got, m)
				byKey, err := s.GetMatch(ctx, "u", app.MatchKey(m))
				check(t, err, nil)
				equal(t, got, byKey)
				_, err = s.GetMatchByJob(ctx, "u2", "a")
				check(t, err, app.ErrNotFound)
				_, err = s.GetMatchByJob(ctx, "u", "missing")
				check(t, err, app.ErrNotFound)
				m.Score = 10
				check(t, s.PutMatch(ctx, m, 1), nil)
				m.Version = 2
				got, err = s.GetMatchByJob(ctx, "u", "a")
				check(t, err, nil)
				equal(t, got, m)
				other := match("b")
				other.MatchedAt = Now().Add(time.Second)
				check(t, s.PutMatch(ctx, other, 0), nil)
				got, err = s.GetMatchByJob(ctx, "u", "a")
				check(t, err, nil)
				equal(t, got, m)
			case "profile":
				p := candidates.CandidateProfile{UserID: "u", Skills: new([]string{}), ExperienceYears: new(0.0),
					AcceptedSeniorityLevels: []string{"junior", "mid"}, SkillAliases: map[string][]string{"go": {"golang", "go lang"}},
					ChatKeys: []string{"skills", "levels"}}
				check(t, s.PutProfile(ctx, p, 0), nil)
				check(t, s.PutProfile(ctx, p, 0), app.ErrConflict)
				got, err := s.GetProfile(ctx, "u")
				check(t, err, nil)
				p.Version = 1
				equal(t, got, p)
				got.SkillAliases["go"][0] = "changed"
				got.AcceptedSeniorityLevels[0] = "entry"
				got.ChatKeys[0] = "changed"
				again, err := s.GetProfile(ctx, "u")
				check(t, err, nil)
				equal(t, again.SkillAliases["go"], []string{"golang", "go lang"})
				equal(t, again.AcceptedSeniorityLevels, []string{"junior", "mid"})
				equal(t, again.ChatKeys, []string{"skills", "levels"})
			case "user":
				u := candidates.User{UserID: "u", TelegramUserID: "tg"}
				check(t, s.PutUser(ctx, u, 0), nil)
				u.Version = 1
				got, err := s.GetUser(ctx, "u")
				check(t, err, nil)
				equal(t, got, u)
				u.UserID = "other"
				check(t, s.PutUser(ctx, u, 0), app.ErrConflict)
			case "preferences":
				p := candidates.UserPreferences{UserID: "u", Weights: map[string]float64{"skills": 0},
					ExcludedCompanyIDs: []string{"acme"}, ExcludedTitleKeywords: []string{"sales"}, AcceptsRelocation: true,
					ChatKeys: []string{"exclude", "threshold"}}
				check(t, s.PutPreferences(ctx, p, 0), nil)
				p.Weights["skills"] = 1
				p.ExcludedCompanyIDs[0] = "changed"
				p.ExcludedTitleKeywords[0] = "changed"
				p.ChatKeys[0] = "changed"
				got, err := s.GetPreferences(ctx, "u")
				check(t, err, nil)
				equal(t, got.Weights["skills"], 0.0)
				equal(t, got.AlertsEnabled, false)
				equal(t, got.ExcludedCompanyIDs, []string{"acme"})
				equal(t, got.ExcludedTitleKeywords, []string{"sales"})
				equal(t, got.AcceptsRelocation, true)
				equal(t, got.ChatKeys, []string{"exclude", "threshold"})
			}
		})
	}
}

func RunApplicationStore(t *testing.T, newStore func(*testing.T) app.ApplicationStore) {
	for _, name := range []string{"transition", "feedback", "order"} {
		t.Run(name, func(t *testing.T) {
			ctx, s := t.Context(), newStore(t)
			for _, id := range []string{"b", "a", "c"} {
				a, err := applications.NewApplication("u", id, Now(), "u", "init-"+id)
				check(t, err, nil)
				check(t, s.PutApplication(ctx, a, 0), nil)
				f := candidates.UserFeedback{UserID: "u", JobID: id, ActionID: "like-" + id, ChangedAt: Now(), Preference: candidates.More}
				check(t, s.PutFeedback(ctx, f, 0), nil)
			}
			switch name {
			case "transition":
				a, err := s.GetApplication(ctx, "u", "a")
				check(t, err, nil)
				b, err := applications.TransitionBy(a, applications.Saved, Now(), "u", "save")
				check(t, err, nil)
				check(t, s.PutApplication(ctx, b, 1), nil)
				check(t, s.PutApplication(ctx, b, 1), nil)
				other, err := applications.TransitionBy(a, applications.Ignored, Now(), "u", "save")
				check(t, err, nil)
				check(t, s.PutApplication(ctx, other, 1), app.ErrConflict)
				check(t, s.PutApplication(ctx, other, 2), app.ErrConflict)
				got, err := s.GetApplication(ctx, "u", "a")
				check(t, err, nil)
				b.Version = 2
				equal(t, got, b)
				_, err = s.GetApplication(ctx, "other", "a")
				check(t, err, app.ErrNotFound)
			case "feedback":
				f, err := s.GetFeedback(ctx, "u", "a")
				check(t, err, nil)
				check(t, s.PutFeedback(ctx, f, 0), nil)
				f.Preference = candidates.Less
				check(t, s.PutFeedback(ctx, f, 1), app.ErrConflict)
				f.ActionID = "different"
				check(t, s.PutFeedback(ctx, f, 1), nil)
				_, err = s.GetFeedback(ctx, "other", "a")
				check(t, err, app.ErrNotFound)
			case "order":
				list := func(n int, c string) (app.Page[applications.Application], error) {
					return s.ListApplications(ctx, "u", n, c)
				}
				feedback := func(n int, c string) (app.Page[candidates.UserFeedback], error) {
					return s.ListFeedback(ctx, "u", n, c)
				}
				order(t, list, func(a applications.Application) string { return a.JobID }, "a", "b", "c")
				order(t, feedback, func(f candidates.UserFeedback) string { return f.JobID }, "a", "b", "c")
				p, err := list(1, "")
				check(t, err, nil)
				_, err = feedback(1, p.Cursor)
				check(t, err, app.ErrInvalidCursor)
			}
		})
	}
}

func intent(id string) (candidates.NotificationOutbox, candidates.Notification) {
	m := match(id)
	expiry := Now().Add(30 * 24 * time.Hour)
	row := candidates.NotificationOutbox{ID: id, UserID: m.UserID, JobID: id, MatchKey: app.MatchKey(m), DueAt: Now(), ExpiresAt: expiry, DispatchState: "pending"}
	n := candidates.Notification{ID: id, UserID: m.UserID, JobID: id, ChatID: "chat", CreatedAt: Now(), ExpiresAt: expiry, Status: "pending"}
	return row, n
}

func outboxOrder(t *testing.T, s app.OutboxStore, list func(int, string) (app.Page[candidates.NotificationOutbox], error), id func(candidates.NotificationOutbox) string) {
	ctx := t.Context()
	for _, key := range []string{"b", "d", "c"} {
		r, n := intent(key)
		if key == "c" {
			r.DueAt = Now().Add(-time.Second)
		}
		if key == "d" {
			r.DueAt = Now().Add(time.Second)
		}
		check(t, s.PutMatch(ctx, match(key), 0), nil)
		check(t, s.Enqueue(ctx, r, n, 1), nil)
	}
	order(t, list, id, "c", "a", "b")
	p, err := list(1, "")
	check(t, err, nil)
	_, err = s.ListDue(ctx, Now().Add(time.Nanosecond), 1, p.Cursor)
	check(t, err, app.ErrInvalidCursor)
}

type outboxHelpers struct {
	list func(int, string) (app.Page[candidates.NotificationOutbox], error)
	id   func(candidates.NotificationOutbox) string
	get  func() candidates.JobMatch
}

func outboxClaimed(t *testing.T, s app.OutboxStore, name string, row candidates.NotificationOutbox, n candidates.Notification, h outboxHelpers) {
	ctx := t.Context()
	claimed, err := s.Claim(ctx, row.DueAt, row.ID, 1)
	check(t, err, nil)
	equal(t, claimed.DispatchState, "in_flight")
	equal(t, claimed.Attempts, int64(1))
	_, err = s.Claim(ctx, row.DueAt, row.ID, 1)
	check(t, err, app.ErrConflict)
	order(t, h.list, h.id)
	switch name {
	case "delivery":
		check(t, s.Deliver(ctx, claimed.DueAt, claimed.ID, 1, Now()), app.ErrConflict)
		check(t, s.Deliver(ctx, claimed.DueAt, claimed.ID, claimed.Version, Now()), nil)
		m := h.get()
		equal(t, m.Notification.Status, "delivered")
		equal(t, *m.Notification.NotifiedAt, Now())
		check(t, s.Enqueue(ctx, row, n, 1), nil)
		order(t, h.list, h.id)
	case "retry":
		next := Now().Add(time.Second)
		check(t, s.Retry(ctx, claimed.DueAt, claimed.ID, claimed.Version, next), nil)
		order(t, h.list, h.id)
		p, err := s.ListDue(ctx, next, 2, "")
		check(t, err, nil)
		equal(t, len(p.Items), 1)
		equal(t, p.Items[0].DueAt, next)
	case "uncertain":
		check(t, s.MarkUncertain(ctx, claimed.DueAt, claimed.ID, claimed.Version), nil)
		equal(t, h.get().Notification.Status, "uncertain")
		order(t, h.list, h.id)
	case "failure":
		check(t, s.Fail(ctx, claimed.DueAt, claimed.ID, 1, Now()), app.ErrConflict)
		check(t, s.Fail(ctx, claimed.DueAt, claimed.ID, claimed.Version, time.Time{}), app.ErrConflict)
		check(t, s.Fail(ctx, claimed.DueAt, claimed.ID, claimed.Version, Now()), nil)
		m := h.get()
		equal(t, m.Notification.Status, "failed")
		equal(t, *m.Notification.NotifiedAt, Now())
		equal(t, m.IntentID, new(row.ID))
		order(t, h.list, h.id)
		check(t, s.Enqueue(ctx, row, n, 1), nil)
		order(t, h.list, h.id)
		check(t, s.Fail(ctx, claimed.DueAt, claimed.ID, claimed.Version, Now()), app.ErrNotFound)
	}
}

func RunOutboxStore(t *testing.T, newStore func(*testing.T) app.OutboxStore) {
	for _, name := range []string{"order", "atomic enqueue", "delivery", "retry", "uncertain", "failure", "expired"} {
		t.Run(name, func(t *testing.T) {
			ctx, s := t.Context(), newStore(t)
			row, n := intent("a")
			check(t, s.PutMatch(ctx, match("a"), 0), nil)
			if name == "expired" {
				row.ExpiresAt = Now()
				n.ExpiresAt = Now()
				n.CreatedAt = Now().Add(-30 * 24 * time.Hour)
			}
			check(t, s.Enqueue(ctx, row, n, 1), nil)
			check(t, s.Enqueue(ctx, row, n, 1), nil)
			list := func(limit int, c string) (app.Page[candidates.NotificationOutbox], error) {
				return s.ListDue(ctx, Now(), limit, c)
			}
			id := func(v candidates.NotificationOutbox) string { return v.ID }
			get := func() candidates.JobMatch { m, err := s.GetMatch(ctx, "u", row.MatchKey); check(t, err, nil); return m }
			switch name {
			case "expired":
				order(t, list, id)
				m := get()
				if m.Notification != nil || m.IntentID == nil {
					t.Fatal(m)
				}
			case "order":
				outboxOrder(t, s, list, id)
			case "atomic enqueue":
				row.Payload = "different"
				check(t, s.Enqueue(ctx, row, n, 1), app.ErrConflict)
				r, other := intent("b")
				r.ID, other.ID = row.ID, row.ID
				check(t, s.PutMatch(ctx, match("b"), 0), nil)
				check(t, s.Enqueue(ctx, r, other, 1), app.ErrConflict)
				m, err := s.GetMatch(ctx, "u", r.MatchKey)
				check(t, err, nil)
				equal(t, m.IntentID, nil)
				equal(t, get().Version, int64(2))
				order(t, list, id, "a")
			default:
				outboxClaimed(t, s, name, row, n, outboxHelpers{list: list, id: id, get: get})
			}
		})
	}
}

func event(id string) events.Envelope {
	return events.Envelope{ID: id, Type: events.JobMatched, SchemaVersion: 1, OccurredAt: Now(), CorrelationID: id, IdempotencyKey: id, Payload: []byte("{}")}
}

func eventCap(t *testing.T, s app.EventStore, list func(int, string) (app.Page[events.Envelope], error)) {
	ctx := t.Context()
	for i := range 2 {
		check(t, s.AppendEvent(ctx, event(fmt.Sprintf("%05d", i))), nil)
	}
	start, err := list(1, "")
	check(t, err, nil)
	for i := 2; i < 10002; i++ {
		check(t, s.AppendEvent(ctx, event(fmt.Sprintf("%05d", i))), nil)
	}
	_, err = list(1, start.Cursor)
	check(t, err, app.ErrCursorGap)
	p, err := list(10001, "")
	check(t, err, nil)
	equal(t, len(p.Items), 10000)
	equal(t, p.Items[0].ID, "00002")
	_, err = s.ListEvents(ctx, "00000", 1, "")
	check(t, err, app.ErrCursorGap)
}

func RunEventStore(t *testing.T, newStore func(*testing.T) app.EventStore) {
	for _, name := range []string{"replay", "order", "expiry", "cap"} {
		t.Run(name, func(t *testing.T) {
			ctx, s := t.Context(), newStore(t)
			list := func(n int, c string) (app.Page[events.Envelope], error) { return s.ListEvents(ctx, "", n, c) }
			id := func(e events.Envelope) string { return e.ID }
			switch name {
			case "replay":
				e := event("a")
				check(t, s.AppendEvent(ctx, e), nil)
				check(t, s.AppendEvent(ctx, e), nil)
				e.Payload[0] = '['
				e.Payload[1] = ']'
				check(t, s.AppendEvent(ctx, e), app.ErrConflict)
				e.ID = "b"
				check(t, s.AppendEvent(ctx, e), app.ErrConflict)
				p, err := list(2, "")
				check(t, err, nil)
				equal(t, len(p.Items), 1)
				equal(t, string(p.Items[0].Payload), "{}")
			case "order":
				for _, v := range []string{"c", "b", "a"} {
					check(t, s.AppendEvent(ctx, event(v)), nil)
				}
				order(t, list, id, "a", "b", "c")
				p, err := list(1, "")
				check(t, err, nil)
				_, err = s.ListEvents(ctx, "a", 1, p.Cursor)
				check(t, err, app.ErrInvalidCursor)
				p, err = s.ListEvents(ctx, "b", 2, "")
				check(t, err, nil)
				equal(t, len(p.Items), 1)
				equal(t, p.Items[0].ID, "c")
			case "expiry":
				e := event("a")
				e.OccurredAt = Now().Add(-7 * 24 * time.Hour)
				check(t, s.AppendEvent(ctx, e), nil)
				check(t, s.AppendEvent(ctx, event("b")), nil)
				order(t, list, id, "b")
			case "cap":
				eventCap(t, s, list)
			}
		})
	}
}
