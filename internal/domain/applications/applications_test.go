package applications

import (
	"reflect"
	"slices"
	"testing"
	"time"
)

func TestTransition(t *testing.T) {
	allowed := map[State][]State{
		Discovered: {Saved, Ignored, Applied}, Saved: {Ignored, Applied, Discovered}, Ignored: {Saved, Discovered}, Applied: {Interview, Offer, Rejected, Withdrawn}, Interview: {Offer, Rejected, Withdrawn}, Offer: {Rejected, Withdrawn}, Rejected: nil, Withdrawn: nil,
	}
	at := time.Unix(100, 0).UTC()
	for from, next := range allowed {
		for to := range allowed {
			checkTransitionCase(t, from, to, next, at)
		}
	}
}

func checkTransitionCase(t *testing.T, from, to State, next []State, at time.Time) {
	t.Helper()
	a := Application{UserID: "u", JobID: "j", State: from, ChangedAt: at, History: make([]RecordedTransition, 0, 2)}
	when := at.Add(time.Second)
	got, err := Transition(a, to, when)
	switch {
	case from == to:
		if err != nil || !reflect.DeepEqual(a, got) {
			t.Errorf("replay %s", to)
		}
	case !slices.Contains(next, to):
		if err == nil {
			t.Errorf("accepted %s -> %s", from, to)
		}
	default:
		if err != nil || got.State != to || got.ChangedAt != when || len(got.History) != 1 {
			t.Errorf("%s -> %s: %+v %v", from, to, got, err)
			return
		}
		h := got.History[0]
		if h.From == nil || *h.From != from || h.To != to || h.At != when || h.Actor == "" || h.ActionID == "" || a.History[:1][0].To != "" {
			t.Errorf("history %+v", h)
		}
	}
}

func TestHistory(t *testing.T) {
	at := time.Unix(10, 0).UTC()
	a := Application{UserID: "u", JobID: "j", State: Discovered, ChangedAt: at, History: []RecordedTransition{{To: Discovered, At: at, Actor: "u", ActionID: "first"}}}
	for _, to := range []State{Saved, Applied, Offer} {
		at = at.Add(time.Second)
		next, err := Transition(a, to, at)
		if err != nil || next.Validate() != nil || len(next.History) != len(a.History)+1 {
			t.Fatalf("%+v %v", next, err)
		}
		a = next
	}
	for _, edit := range []func(*Application){func(a *Application) { a.UserID = "" }, func(a *Application) { a.JobID = "" }, func(a *Application) { a.State = "bad" }, func(a *Application) { a.History[1].From = new(Offer) }, func(a *Application) { a.History[1].ActionID = "first" }} {
		b := a
		b.History = slices.Clone(a.History)
		edit(&b)
		if b.Validate() == nil {
			t.Errorf("%+v", b)
		}
	}
	for _, to := range []State{"bad", ""} {
		if _, err := Transition(a, to, at); err == nil {
			t.Error(to)
		}
	}
}

func TestAction(t *testing.T) {
	at := time.Unix(100, 0).UTC()
	a, err := NewApplication("u", "j", at, "system", "first")
	if err != nil || len(a.History) != 1 || a.History[0].From != nil || a.State != Discovered {
		t.Fatalf("discovery %+v %v", a, err)
	}
	for _, c := range []struct {
		id   string
		when time.Time
		ok   bool
	}{
		{"first", at, false}, {"", at, false}, {"next", at.Add(-time.Second), false}, {"next", at, true},
	} {
		got, err := TransitionBy(a, Saved, c.when, "actor", c.id)
		if (err == nil) != c.ok {
			t.Errorf("%+v: %v", c, err)
		}
		if err != nil && !reflect.DeepEqual(a, got) {
			t.Error("failed change modified application")
		}
		if c.ok && err == nil {
			last := got.History[len(got.History)-1]
			if last.Actor != "actor" || last.ActionID != c.id {
				t.Errorf("action %+v", last)
			}
		}
	}
}
