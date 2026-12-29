package contracts

import (
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	app "github.com/univers42/jobRadar42/internal/application"
	"github.com/univers42/jobRadar42/internal/domain"
	"github.com/univers42/jobRadar42/internal/domain/jobs"
	"github.com/univers42/jobRadar42/internal/domain/sources"
)

func Now() time.Time { return time.Unix(0, 0).UTC() }

func check(t *testing.T, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("got %v, want %v", err, want)
	}
}

func equal[T any](t *testing.T, got, want T) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func compete(t *testing.T, write func(string) error) {
	t.Helper()
	result := make(chan error, 2)
	for _, v := range []string{"a", "b"} {
		go func() { result <- write(v) }()
	}
	first, second := <-result, <-result
	if first != nil {
		first, second = second, first
	}
	check(t, first, nil)
	check(t, second, app.ErrConflict)
}

func order[T any](t *testing.T, list func(int, string) (app.Page[T], error), id func(T) string, want ...string) {
	t.Helper()
	for _, limit := range []int{1, 2, 3, 10} {
		var got []string
		cursor := ""
		for pages := 0; ; pages++ {
			if pages > 100 {
				t.Fatal("pagination did not terminate")
			}
			p, err := list(limit, cursor)
			check(t, err, nil)
			if len(p.Items) > limit {
				t.Fatalf("page size %d > %d", len(p.Items), limit)
			}
			for _, item := range p.Items {
				got = append(got, id(item))
			}
			if p.Cursor == "" {
				break
			}
			if p.Cursor == cursor {
				t.Fatal("cursor did not advance")
			}
			cursor = p.Cursor
		}
		if !slices.Equal(got, want) {
			t.Fatalf("limit %d got %v, want %v", limit, got, want)
		}
	}
	_, err := list(0, "")
	check(t, err, app.ErrInvalidCursor)
	_, err = list(1, "!")
	check(t, err, app.ErrInvalidCursor)
}

func source(token string) sources.Source {
	return sources.Source{SourceID: "lever:" + token, Token: token, Provider: sources.Lever, CompanyID: "company", State: sources.Active, Priority: sources.Normal}
}

func RunSourceStore(t *testing.T, newStore func(*testing.T) app.SourceStore) {
	for _, name := range []string{"conditional", "pages", "company", "cache isolation"} {
		t.Run(name, func(t *testing.T) {
			ctx, s := t.Context(), newStore(t)
			src := source("b")
			_, err := s.GetSource(ctx, src.SourceID)
			check(t, err, app.ErrNotFound)
			switch name {
			case "conditional":
				for v := int64(0); v < 2; v++ {
					compete(t, func(label string) error { row := src; row.CompanyName = label; return s.PutSource(ctx, row, v) })
					got, err := s.GetSource(ctx, src.SourceID)
					check(t, err, nil)
					equal(t, got.Version, v+1)
				}
			case "pages":
				for _, key := range []string{"c", "b", "d"} {
					check(t, s.PutSource(ctx, source(key), 0), nil)
				}
				list := func(n int, c string) (app.Page[sources.Source], error) { return s.ListSources(ctx, n, c) }
				order(t, list, func(v sources.Source) string { return v.SourceID }, "lever:b", "lever:c", "lever:d")
				p, err := list(1, "")
				check(t, err, nil)
				check(t, s.PutSource(ctx, source("a"), 0), nil)
				next, err := list(10, p.Cursor)
				check(t, err, nil)
				equal(t, len(next.Items), 2)
				equal(t, next.Items[0].SourceID, "lever:c")
			case "company":
				co := sources.Company{CompanyID: "company", Countries: new([]string{})}
				_, err := s.GetCompany(ctx, co.CompanyID)
				check(t, err, app.ErrNotFound)
				check(t, s.PutCompany(ctx, co, 0), nil)
				check(t, s.PutCompany(ctx, co, 0), app.ErrConflict)
				got, err := s.GetCompany(ctx, co.CompanyID)
				check(t, err, nil)
				co.Version = 1
				equal(t, got, co)
			case "cache isolation":
				src.Cache.Pages = map[string]sources.PageCache{"p": {ETag: new("tag")}}
				check(t, s.PutSource(ctx, src, 0), nil)
				*src.Cache.Pages["p"].ETag = "changed"
				for range 2 {
					got, err := s.GetSource(ctx, src.SourceID)
					check(t, err, nil)
					equal(t, *got.Cache.Pages["p"].ETag, "tag")
					delete(got.Cache.Pages, "p")
				}
			}
		})
	}
}

func delta(id string) app.JobDelta {
	j := jobs.Job{SourceID: "board", ExternalID: id, JobID: id, CompanyID: "company", ContentHash: "hash", Status: jobs.Active, FirstObservedAt: Now(), LastUpdatedAt: Now(), LastObservedAt: Now()}
	return app.JobDelta{Job: j, Member: sources.Membership{SourceID: j.SourceID, ExternalID: id, JobID: id, State: "active", ContentHash: "hash", PendingMatch: true}, Add: []jobs.DedupKey{{Kind: "U", Hash: "url", JobID: id}}}
}

func RunJobStore(t *testing.T, newStore func(*testing.T) app.JobStore) {
	for _, name := range []string{"relocation", "rollback", "order and removal", "expiry", "unchanged", "pending", "job memberships", "membership move"} {
		t.Run(name, func(t *testing.T) {
			ctx, s := t.Context(), newStore(t)
			d := delta("b")
			if name == "relocation" {
				d.Job.RelocationSupport = new(true)
			}
			_, err := s.GetJob(ctx, "b")
			check(t, err, app.ErrNotFound)
			check(t, s.ApplyDelta(ctx, d), nil)
			members := func(n int, c string) (app.Page[sources.Membership], error) {
				return s.ListMemberships(ctx, "board", n, c)
			}
			keys := func(n int, c string) (app.Page[jobs.DedupKey], error) { return s.ListDedup(ctx, "U", "url", n, c) }
			switch name {
			case "relocation":
				for i, support := range []*bool{d.Job.RelocationSupport, new(false), new(true), nil} {
					if i > 0 {
						d.Job.RelocationSupport = support
						check(t, s.PutJob(ctx, d.Job, int64(i)), nil)
					}
					got, err := s.GetJob(ctx, "b")
					check(t, err, nil)
					equal(t, got.FirstObservedAt, Now())
					equal(t, got.RelocationSupport, support)
					if support != nil {
						*support = !*support
						again, err := s.GetJob(ctx, "b")
						check(t, err, nil)
						equal(t, again.RelocationSupport, new(!*support))
					}
				}
			case "rollback":
				stale := d
				stale.Add = []jobs.DedupKey{{Kind: "K", Hash: "new", JobID: "b"}}
				check(t, s.ApplyDelta(ctx, stale), app.ErrConflict)
				d.Job.Version = 1
				d.Job.Title = new("updated")
				d.Remove = []jobs.DedupKey{{Kind: "U", Hash: "url", JobID: "b", Version: 1}}
				d.Add = []jobs.DedupKey{{Kind: "K", Hash: "new", JobID: "b"}}
				check(t, s.ApplyDelta(ctx, d), app.ErrConflict)
				got, err := s.GetJob(ctx, "b")
				check(t, err, nil)
				equal(t, got.Title, nil)
				p, err := s.ListDedup(ctx, "K", "new", 1, "")
				check(t, err, nil)
				equal(t, len(p.Items), 0)
				order(t, keys, func(k jobs.DedupKey) string { return k.JobID }, "b")
				d.Member.Version = 1
				check(t, s.ApplyDelta(ctx, d), nil)
				order(t, keys, func(k jobs.DedupKey) string { return k.JobID })
			case "order and removal":
				for _, id := range []string{"c", "a"} {
					check(t, s.ApplyDelta(ctx, delta(id)), nil)
				}
				order(t, members, func(m sources.Membership) string { return m.ExternalID }, "a", "b", "c")
				order(t, keys, func(k jobs.DedupKey) string { return k.JobID }, "a", "b", "c")
				p, err := members(1, "")
				check(t, err, nil)
				_, err = s.ListMemberships(ctx, "other", 1, p.Cursor)
				check(t, err, app.ErrInvalidCursor)
				bucket, err := keys(1, "")
				check(t, err, nil)
				check(t, s.DeleteDedup(ctx, bucket.Items[0], 2), app.ErrConflict)
				check(t, s.DeleteDedup(ctx, bucket.Items[0], 1), nil)
				next, err := keys(2, bucket.Cursor)
				check(t, err, nil)
				equal(t, next.Items[0].JobID, "b")
			case "expiry":
				a := delta("a")
				a.Job.ExpiresAt = new(Now())
				a.Job.Status = jobs.Expired
				a.Member.EndedAt = new(Now().Add(-90 * 24 * time.Hour))
				a.Member.State = "expired"
				check(t, s.ApplyDelta(ctx, a), nil)
				_, err := s.GetJob(ctx, "a")
				check(t, err, app.ErrNotFound)
				p, err := members(1, "")
				check(t, err, nil)
				if len(p.Items) != 0 || p.Cursor == "" {
					t.Fatal(p)
				}
				order(t, members, func(m sources.Membership) string { return m.ExternalID }, "b")
				order(t, keys, func(k jobs.DedupKey) string { return k.JobID }, "b")
			case "unchanged":
				check(t, s.ApplyDelta(ctx, d), nil)
				check(t, s.PutJob(ctx, d.Job, 0), nil)
				got, err := s.GetJob(ctx, "b")
				check(t, err, nil)
				d.Job.Version = 1
				equal(t, got, d.Job)
				d.Job.Title = new("new")
				check(t, s.PutJob(ctx, d.Job, 0), app.ErrConflict)
				check(t, s.PutJob(ctx, d.Job, 1), nil)
			case "pending":
				d.Member.PendingMatch = false
				check(t, s.PutMembership(ctx, d.Member, 0), app.ErrConflict)
				check(t, s.PutMembership(ctx, d.Member, 1), nil)
				p, err := members(1, "")
				check(t, err, nil)
				equal(t, p.Items[0].PendingMatch, false)
				equal(t, p.Items[0].Version, int64(2))
			case "job memberships":
				alias := sources.Membership{SourceID: "other", ExternalID: "z", JobID: "b", ContentHash: "hash", State: "active", AliasOf: new("b")}
				check(t, s.PutMembership(ctx, alias, 0), nil)
				closed := sources.Membership{SourceID: "third", ExternalID: "y", JobID: "b", ContentHash: "hash", State: "expired", EndedAt: new(Now())}
				check(t, s.PutMembership(ctx, closed, 0), nil)
				check(t, s.ApplyDelta(ctx, delta("c")), nil)
				byJob := func(n int, c string) (app.Page[sources.Membership], error) {
					return s.ListJobMemberships(ctx, "b", n, c)
				}
				order(t, byJob, func(m sources.Membership) string { return m.SourceID + "/" + m.ExternalID }, "board/b", "other/z", "third/y")
				p, err := byJob(1, "")
				check(t, err, nil)
				_, err = s.ListJobMemberships(ctx, "c", 1, p.Cursor)
				check(t, err, app.ErrInvalidCursor)
				empty, err := s.ListJobMemberships(ctx, "missing", 10, "")
				check(t, err, nil)
				equal(t, len(empty.Items), 0)
				alias.State, alias.EndedAt = "expired", new(Now())
				check(t, s.PutMembership(ctx, alias, 1), nil)
				closed.State, closed.EndedAt = "active", nil
				check(t, s.PutMembership(ctx, closed, 1), nil)
				order(t, byJob, func(m sources.Membership) string { return m.SourceID + "/" + m.ExternalID }, "board/b", "other/z", "third/y")
				reopened, err := s.ListJobMemberships(ctx, "b", 10, "")
				check(t, err, nil)
				for _, m := range reopened.Items {
					if m.SourceID == "third" && (m.State != "active" || m.EndedAt != nil) {
						t.Fatalf("reopened membership: %+v", m)
					}
				}
			case "membership move":
				check(t, s.ApplyDelta(ctx, delta("c")), nil)
				alias := sources.Membership{SourceID: "other", ExternalID: "z", JobID: "b", ContentHash: "hash", State: "active", AliasOf: new("b")}
				check(t, s.PutMembership(ctx, alias, 0), nil)
				moved := alias
				moved.JobID, moved.AliasOf = "c", new("c")
				check(t, s.PutMembership(ctx, moved, 1), nil)
				oldPage, err := s.ListJobMemberships(ctx, "b", 10, "")
				check(t, err, nil)
				for _, m := range oldPage.Items {
					if m.SourceID == "other" && m.ExternalID == "z" {
						t.Fatalf("stale pointer: %+v", m)
					}
				}
				newPage, err := s.ListJobMemberships(ctx, "c", 10, "")
				check(t, err, nil)
				found := false
				for _, m := range newPage.Items {
					if m.SourceID == "other" && m.ExternalID == "z" {
						found = true
						equal(t, m.Version, int64(2))
						equal(t, m.JobID, "c")
					}
				}
				if !found {
					t.Fatal("moved pointer missing")
				}
				own := sources.Membership{SourceID: "third", ExternalID: "y", JobID: "b", ContentHash: "hash", State: "active", AliasOf: new("b")}
				check(t, s.PutMembership(ctx, own, 0), nil)
				dy := delta("y")
				dy.Job.SourceID, dy.Job.ExternalID = "third", "y"
				dy.Member.SourceID, dy.Member.ExternalID, dy.Member.JobID = "third", "y", "y"
				dy.Member.AliasOf = nil
				dy.Member.Version = 1
				check(t, s.ApplyDelta(ctx, dy), nil)
				oldPage, err = s.ListJobMemberships(ctx, "b", 10, "")
				check(t, err, nil)
				for _, m := range oldPage.Items {
					if m.SourceID == "third" && m.ExternalID == "y" {
						t.Fatalf("stale pointer: %+v", m)
					}
				}
				newPage, err = s.ListJobMemberships(ctx, "y", 10, "")
				check(t, err, nil)
				found = false
				for _, m := range newPage.Items {
					if m.SourceID == "third" && m.ExternalID == "y" {
						found = true
						equal(t, m.Version, int64(2))
					}
				}
				if !found {
					t.Fatal("delta pointer missing")
				}
			}
		})
	}
}

func RunStateStore(t *testing.T, newStore func(*testing.T) app.StateStore) {
	for _, name := range []string{"state", "lease", "cursor", "offset"} {
		t.Run(name, func(t *testing.T) {
			ctx, s := t.Context(), newStore(t)
			switch name {
			case "state":
				_, err := s.GetState(ctx)
				check(t, err, app.ErrNotFound)
				for v := int64(0); v < 2; v++ {
					compete(t, func(label string) error { return s.PutState(ctx, domain.SystemState{Mode: "NORMAL", Actor: &label}, v) })
					got, err := s.GetState(ctx)
					check(t, err, nil)
					equal(t, got.Version, v+1)
				}
			case "lease":
				compete(t, func(owner string) error { _, err := s.AcquireLease(ctx, "tick", owner, time.Second, Now()); return err })
				first, err := s.GetLease(ctx, "tick")
				check(t, err, nil)
				_, err = s.AcquireLease(ctx, "tick", *first.Owner, time.Second, Now())
				check(t, err, app.ErrConflict)
				forged := first
				forged.Owner = new("wrong")
				check(t, s.ReleaseLease(ctx, forged), app.ErrConflict)
				second, err := s.AcquireLease(ctx, "tick", "next", time.Second, first.ValidUntil)
				check(t, err, nil)
				if second.Fence <= first.Fence {
					t.Fatal(second)
				}
				check(t, s.ReleaseLease(ctx, first), app.ErrConflict)
				_, err = s.RenewLease(ctx, first, time.Second, first.ValidUntil)
				check(t, err, app.ErrConflict)
				check(t, s.PutState(app.WithLease(ctx, first), domain.SystemState{Mode: "NORMAL"}, 0), app.ErrConflict)
				check(t, s.ReleaseLease(ctx, second), nil)
				third, err := s.AcquireLease(ctx, "tick", "next", time.Second, first.ValidUntil)
				check(t, err, nil)
				check(t, s.ReleaseLease(ctx, second), app.ErrConflict)
				check(t, s.ReleaseLease(ctx, third), nil)
			case "cursor":
				_, err := s.GetCursor(ctx, "consumer")
				check(t, err, app.ErrNotFound)
				check(t, s.AdvanceCursor(ctx, "consumer", "b", 0), nil)
				check(t, s.AdvanceCursor(ctx, "consumer", "c", 0), app.ErrConflict)
				check(t, s.AdvanceCursor(ctx, "consumer", "a", 1), app.ErrConflict)
				check(t, s.AdvanceCursor(ctx, "consumer", "c", 1), nil)
				c, err := s.GetCursor(ctx, "consumer")
				check(t, err, nil)
				equal(t, *c.After, "c")
				_, err = s.GetCursor(ctx, "other")
				check(t, err, app.ErrNotFound)
			case "offset":
				_, err := s.GetTelegramOffset(ctx)
				check(t, err, app.ErrNotFound)
				check(t, s.AdvanceTelegramOffset(ctx, 0, nil), nil)
				check(t, s.AdvanceTelegramOffset(ctx, 4, nil), app.ErrConflict)
				check(t, s.AdvanceTelegramOffset(ctx, 4, new(int64(0))), nil)
				check(t, s.AdvanceTelegramOffset(ctx, 2, new(int64(4))), app.ErrConflict)
				offset, err := s.GetTelegramOffset(ctx)
				check(t, err, nil)
				equal(t, *offset.NextUpdateID, int64(4))
			}
		})
	}
}
