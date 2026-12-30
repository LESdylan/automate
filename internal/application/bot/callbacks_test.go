package bot_test

import (
	"strings"
	"testing"
	"time"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/domain/applications"
	"github.com/LESdylan/automate/internal/domain/candidates"
)

const jobC = "cccccccccccccccccccccccccccccccc"

func callbackFixture(t *testing.T) botFixture {
	t.Helper()
	f := newBotFixture(t)
	seedJob(t, f.store, jobC, "Data Engineer", epoch().Add(-3*time.Hour))
	return f
}

func (f botFixture) press(t *testing.T, id int64, data string) {
	t.Helper()
	f.messenger.updates = []app.Update{{ID: id, UserID: allowedUser, ChatID: allowedUser, Callback: data, CallbackID: "cb-" + data}}
	f.run(t)
}

func TestButtons(t *testing.T) {
	for _, tc := range []struct {
		name      string
		data      string
		wantState applications.State
		wantHist  int
		wantPref  candidates.Preference
	}{
		{name: "save", data: "save:" + jobC, wantState: applications.Saved, wantHist: 2},
		{name: "ignore", data: "ignore:" + jobC, wantState: applications.Ignored, wantHist: 2},
		{name: "applied", data: "applied:" + jobC, wantState: applications.Applied, wantHist: 2},
		{name: "more", data: "more:" + jobC, wantPref: candidates.More},
		{name: "less", data: "less:" + jobC, wantPref: candidates.Less},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := callbackFixture(t)
			f.press(t, 20, tc.data)
			acks := f.messenger.acknowledgements()
			if len(acks) != 1 || acks[0].id != "cb-"+tc.data {
				t.Fatalf("acknowledgements = %+v", acks)
			}
			if len(f.messenger.messages()) != 0 {
				t.Errorf("a button sent a message: %+v", f.messenger.messages())
			}
			if tc.wantState != "" {
				assertApplicationButton(t, f, tc.wantState, tc.wantHist)
				return
			}
			assertFeedbackButton(t, f, tc.wantPref)
		})
	}
}

func assertApplicationButton(t *testing.T, f botFixture, wantState applications.State, wantHist int) {
	t.Helper()
	got, err := f.store.GetApplication(t.Context(), domainUser, jobC)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != wantState || len(got.History) != wantHist {
		t.Errorf("application = %+v, want %s with %d records", got, wantState, wantHist)
	}
	if got.History[0].To != applications.Discovered || got.History[0].From != nil {
		t.Errorf("first record = %+v, want an initial discovery", got.History[0])
	}
	last := got.History[len(got.History)-1]
	if last.Actor != "1001" || last.ActionID == "" {
		t.Errorf("last record = %+v", last)
	}
}

func assertFeedbackButton(t *testing.T, f botFixture, wantPref candidates.Preference) {
	t.Helper()
	got, err := f.store.GetFeedback(t.Context(), domainUser, jobC)
	if err != nil {
		t.Fatal(err)
	}
	if got.Preference != wantPref || got.ActionID == "" || got.ChangedAt.IsZero() {
		t.Errorf("feedback = %+v, want %s", got, wantPref)
	}
	if _, err := f.store.GetApplication(t.Context(), domainUser, jobC); err == nil {
		t.Error("a preference button created an application")
	}
}

func TestRepeatedPressIsANoOp(t *testing.T) {
	for _, action := range []string{"save", "ignore", "applied"} {
		t.Run(action, func(t *testing.T) {
			f := callbackFixture(t)
			f.press(t, 20, action+":"+jobC)
			first, err := f.store.GetApplication(t.Context(), domainUser, jobC)
			if err != nil {
				t.Fatal(err)
			}
			f.press(t, 21, action+":"+jobC)
			second, err := f.store.GetApplication(t.Context(), domainUser, jobC)
			if err != nil {
				t.Fatal(err)
			}
			if first.State != second.State || len(first.History) != len(second.History) || first.Version != second.Version {
				t.Errorf("repeat changed the application: %+v -> %+v", first, second)
			}
			acks := f.messenger.acknowledgements()
			if len(acks) != 2 || acks[1].text == "" {
				t.Errorf("acknowledgements = %+v", acks)
			}
		})
	}
}

func TestRepeatedFeedbackKeepsOneRecord(t *testing.T) {
	f := callbackFixture(t)
	f.press(t, 20, "more:"+jobC)
	first, err := f.store.GetFeedback(t.Context(), domainUser, jobC)
	if err != nil {
		t.Fatal(err)
	}
	f.press(t, 20, "more:"+jobC)
	second, err := f.store.GetFeedback(t.Context(), domainUser, jobC)
	if err != nil {
		t.Fatal(err)
	}
	if first.Version != second.Version || first.ActionID != second.ActionID {
		t.Errorf("replayed feedback changed: %+v -> %+v", first, second)
	}
	page, err := f.store.ListFeedback(t.Context(), domainUser, 100, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 {
		t.Errorf("feedback records = %d, want one per user and job", len(page.Items))
	}
}

func TestLatestFeedbackWins(t *testing.T) {
	f := callbackFixture(t)
	f.press(t, 20, "more:"+jobC)
	f.clock.advance(time.Minute)
	f.press(t, 21, "less:"+jobC)
	got, err := f.store.GetFeedback(t.Context(), domainUser, jobC)
	if err != nil {
		t.Fatal(err)
	}
	if got.Preference != candidates.Less {
		t.Errorf("preference = %s, want less", got.Preference)
	}
	page, err := f.store.ListFeedback(t.Context(), domainUser, 100, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 {
		t.Errorf("feedback records = %d, want one", len(page.Items))
	}
}

func TestForbiddenTransitionIsAcknowledgedNotApplied(t *testing.T) {
	f := newBotFixture(t)
	before, err := f.store.GetApplication(t.Context(), domainUser, jobB)
	if err != nil {
		t.Fatal(err)
	}
	f.press(t, 20, "save:"+jobB)
	after, err := f.store.GetApplication(t.Context(), domainUser, jobB)
	if err != nil {
		t.Fatal(err)
	}
	if after.State != applications.Applied || len(after.History) != len(before.History) || after.Version != before.Version {
		t.Errorf("application changed: %+v -> %+v", before, after)
	}
	acks := f.messenger.acknowledgements()
	if len(acks) != 1 || acks[0].text == "" {
		t.Errorf("acknowledgements = %+v", acks)
	}
}

func TestMalformedCallbacksAreAcknowledgedAndIgnored(t *testing.T) {
	for _, data := range []string{
		"",
		"save",
		"save:",
		":" + jobC,
		"unknown:" + jobC,
		"SAVE:" + jobC,
		"save:" + jobC + ":extra",
		"save " + jobC,
		strings.Repeat("x", 70),
		"more:",
	} {
		t.Run(data, func(t *testing.T) {
			assertMalformedCallbackIgnored(t, callbackFixture(t), data, 30)
		})
	}
}

func assertMalformedCallbackIgnored(t *testing.T, f botFixture, data string, updateID int64) {
	t.Helper()
	f.press(t, updateID, data)
	acks := f.messenger.acknowledgements()
	if len(acks) != 1 || acks[0].id != "cb-"+data {
		t.Fatalf("acknowledgements = %+v", acks)
	}
	if len(f.messenger.messages()) != 0 {
		t.Errorf("malformed callback sent a message: %+v", f.messenger.messages())
	}
	if _, err := f.store.GetApplication(t.Context(), domainUser, jobC); err == nil {
		t.Error("malformed callback created an application")
	}
	if _, err := f.store.GetFeedback(t.Context(), domainUser, jobC); err == nil {
		t.Error("malformed callback stored feedback")
	}
	offset, err := f.store.GetTelegramOffset(t.Context())
	if err != nil || offset.NextUpdateID == nil || *offset.NextUpdateID != updateID+1 {
		t.Errorf("offset = %+v %v, want %d", offset, err, updateID+1)
	}
}

func TestButtonsNeverSubmitAnApplication(t *testing.T) {
	f := callbackFixture(t)
	for i, action := range []string{"save", "applied", "more", "less", "ignore"} {
		f.press(t, int64(40+i), action+":"+jobC)
	}
	got, err := f.store.GetApplication(t.Context(), domainUser, jobC)
	if err != nil {
		t.Fatal(err)
	}
	for _, record := range got.History {
		if record.To != applications.Discovered && record.To != applications.Saved && record.To != applications.Applied && record.To != applications.Ignored {
			t.Errorf("unexpected state %s", record.To)
		}
	}
	for _, message := range f.messenger.messages() {
		if strings.Contains(strings.ToLower(message.Text), "submitted") || strings.Contains(strings.ToLower(message.Text), "recruiter") {
			t.Errorf("message suggests a submission: %q", message.Text)
		}
	}
}
