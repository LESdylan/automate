package bot_test

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/domain/candidates"
	"github.com/LESdylan/automate/internal/domain/sources"
)

func commandAs(t *testing.T, f botFixture, userID int64, text string) string {
	t.Helper()
	before := len(f.messenger.messages())
	f.messenger.updates = []app.Update{{ID: int64(before + 1), UserID: userID, ChatID: userID, Text: text}}
	f.run(t)
	messages := f.messenger.messages()
	if len(messages) != before+1 {
		t.Fatalf("new messages = %d, want one: %+v", len(messages)-before, messages)
	}
	return messages[len(messages)-1].Text
}

func TestKeysSyntaxTable(t *testing.T) {
	configured := func(userID string) (candidates.CandidateProfile, candidates.UserPreferences, bool) {
		if userID != domainUser {
			return candidates.CandidateProfile{}, candidates.UserPreferences{}, false
		}
		return candidates.CandidateProfile{
			UserID:                  domainUser,
			Titles:                  new([]string{"Backend Engineer"}),
			AcceptedSeniorityLevels: []string{"junior"},
		}, candidates.UserPreferences{
			UserID:         domainUser,
			AlertsEnabled:  true,
			Threshold:      60,
			Locations:      new([]string{"paris"}),
			RemotePolicies: new([]string{"remote"}),
		}, true
	}

	t.Run("list all keys", func(t *testing.T) {
		f := newBotFixture(t)
		f.cfg.Configured = configured
		got := f.command(t, "/keys")
		assertReplyMatches(t, got, []string{
			"titles: none",
			"levels: junior",
			"skills: none",
			"countries: none",
			"places: paris",
			"remote: remote",
			"exclude: none",
			"threshold: 60",
			"Set from chat: none",
			"Usage: /keys &lt;key&gt;",
		}, nil)
	})

	t.Run("show one key", func(t *testing.T) {
		f := newBotFixture(t)
		f.cfg.Configured = configured
		got := f.command(t, "/keys levels")
		assertReplyMatches(t, got, []string{"levels: junior"}, nil)
	})

	t.Run("add multiple comma-separated values and ignore duplicates", func(t *testing.T) {
		f := newBotFixture(t)
		f.cfg.Configured = configured
		got := f.command(t, "/keys titles add QA Engineer, Data Engineer")
		assertReplyMatches(t, got, []string{
			"titles: QA Engineer, Data Engineer",
			"Stored jobs are checked against the new keys within a few minutes. Send /top to see the result.",
		}, nil)
		got2 := f.command(t, "/keys titles add qa engineer, ML Engineer")
		assertReplyMatches(t, got2, []string{"titles: QA Engineer, Data Engineer, ML Engineer"}, nil)
		gotAll := f.command(t, "/keys")
		assertReplyMatches(t, gotAll, []string{"Set from chat: titles"}, nil)
	})

	t.Run("remove value", func(t *testing.T) {
		f := newBotFixture(t)
		f.cfg.Configured = configured
		f.command(t, "/keys titles add QA Engineer, Data Engineer")
		got := f.command(t, "/keys titles remove qa engineer")
		assertReplyMatches(t, got, []string{
			"titles: Data Engineer",
			"Stored jobs are checked against the new keys within a few minutes. Send /top to see the result.",
		}, []string{"QA Engineer"})
	})

	t.Run("set replaces list", func(t *testing.T) {
		f := newBotFixture(t)
		f.cfg.Configured = configured
		got := f.command(t, "/keys levels set intern, junior")
		assertReplyMatches(t, got, []string{
			"levels: intern, junior",
			"Stored jobs are checked against the new keys within a few minutes. Send /top to see the result.",
		}, nil)
	})

	t.Run("threshold set", func(t *testing.T) {
		f := newBotFixture(t)
		f.cfg.Configured = configured
		got := f.command(t, "/keys threshold set 55")
		assertReplyMatches(t, got, []string{
			"threshold: 55",
			"Stored jobs are checked against the new keys within a few minutes. Send /top to see the result.",
		}, nil)
	})

	t.Run("reset restores configured value and clears ChatKeys", func(t *testing.T) {
		f := newBotFixture(t)
		f.cfg.Configured = configured
		f.command(t, "/keys titles add QA Engineer")
		got := f.command(t, "/keys titles reset")
		assertReplyMatches(t, got, []string{
			"titles: Backend Engineer",
			"Stored jobs are checked against the new keys within a few minutes. Send /top to see the result.",
		}, nil)
		p, err := f.store.GetProfile(t.Context(), domainUser)
		if err != nil {
			t.Fatal(err)
		}
		if slices.Contains(p.ChatKeys, "titles") {
			t.Errorf("ChatKeys still contains titles: %v", p.ChatKeys)
		}
	})
}

func TestKeysMemberIsolation(t *testing.T) {
	f := newBotFixture(t)
	ctx := t.Context()
	const secondUser = "user-2"
	const secondTelegram = int64(2002)
	f.cfg.AllowedUserIDs = append(f.cfg.AllowedUserIDs, secondTelegram)
	f.cfg.UserIDs = []string{domainUser, secondUser}
	if err := f.store.PutUser(ctx, candidates.User{UserID: secondUser, TelegramUserID: "2002", ChatID: ptr("2002"), Enabled: true}, 0); err != nil {
		t.Fatal(err)
	}
	if err := f.store.PutProfile(ctx, candidates.CandidateProfile{UserID: secondUser, AcceptedSeniorityLevels: []string{"senior"}}, 0); err != nil {
		t.Fatal(err)
	}
	if err := f.store.PutPreferences(ctx, candidates.UserPreferences{UserID: secondUser, AlertsEnabled: true, Threshold: 60}, 0); err != nil {
		t.Fatal(err)
	}

	got := commandAs(t, f, secondTelegram, "/keys titles add Staff Engineer")
	if !strings.Contains(got, "titles: Staff Engineer") {
		t.Fatalf("member reply = %q", got)
	}
	firstProfile, err := f.store.GetProfile(ctx, domainUser)
	if err != nil {
		t.Fatal(err)
	}
	if firstProfile.Titles != nil || len(firstProfile.ChatKeys) != 0 {
		t.Errorf("other user profile was modified: %+v", firstProfile)
	}
}

func TestKeysBadInputChangesNothing(t *testing.T) {
	for _, tc := range []struct {
		name string
		text string
	}{
		{name: "unknown key", text: "/keys salary set 100"},
		{name: "unknown verb", text: "/keys titles clear"},
		{name: "missing values", text: "/keys titles add"},
		{name: "bad seniority", text: "/keys levels add wizard"},
		{name: "bad remote", text: "/keys remote set mars"},
		{name: "bad threshold verb", text: "/keys threshold add 50"},
		{name: "bad threshold value", text: "/keys threshold set 150"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newBotFixture(t)
			beforeProfile, _ := f.store.GetProfile(t.Context(), domainUser)
			beforePrefs, _ := f.store.GetPreferences(t.Context(), domainUser)
			beforeSource, _ := f.store.GetSource(t.Context(), sourceID)

			got := f.command(t, tc.text)
			if strings.Contains(got, "Stored jobs are checked") {
				t.Fatalf("bad input reported success: %q", got)
			}
			afterProfile, _ := f.store.GetProfile(t.Context(), domainUser)
			afterPrefs, _ := f.store.GetPreferences(t.Context(), domainUser)
			afterSource, _ := f.store.GetSource(t.Context(), sourceID)
			if afterProfile.Version != beforeProfile.Version || afterPrefs.Version != beforePrefs.Version || afterSource.Version != beforeSource.Version {
				t.Errorf("bad input mutated records: profile %d->%d, prefs %d->%d, source %d->%d",
					beforeProfile.Version, afterProfile.Version, beforePrefs.Version, afterPrefs.Version, beforeSource.Version, afterSource.Version)
			}
		})
	}
}

func assertRematchRequest(t *testing.T, f botFixture, id string, wantRematch, wantDueNow bool) {
	t.Helper()
	got, err := f.store.GetSource(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if rematch := got.RematchAfter != nil && *got.RematchAfter == ""; rematch != wantRematch {
		t.Errorf("%s rematch requested = %v, want %v", id, rematch, wantRematch)
	}
	if dueNow := got.NextScheduledAt != nil && !got.NextScheduledAt.After(f.clock.Now()); dueNow != wantDueNow {
		t.Errorf("%s due now = %v, want %v", id, dueNow, wantDueNow)
	}
}

func TestKeysChangeAsksEveryTrackedSourceForARematch(t *testing.T) {
	f := newBotFixture(t)
	ctx := t.Context()
	future := f.clock.Now().Add(2 * time.Hour)
	active, err := f.store.GetSource(ctx, sourceID)
	if err != nil {
		t.Fatal(err)
	}
	active.Cache = sources.CacheState{SnapshotHash: new("abc")}
	active.NextScheduledAt = &future
	if err := f.store.PutSource(ctx, active, active.Version); err != nil {
		t.Fatal(err)
	}
	for id, state := range map[string]sources.State{"lever:waiting": sources.Backoff, "lever:disabled": sources.Disabled} {
		_, token, _ := strings.Cut(id, ":")
		src := sources.Source{
			SourceID: id, CompanyID: companyID, CompanyName: companyLabel, Provider: sources.Lever, Token: token, Host: "api.lever.co",
			Enabled: state != sources.Disabled, Priority: sources.Normal, State: state, NextScheduledAt: &future,
		}
		if err := f.store.PutSource(ctx, src, 0); err != nil {
			t.Fatal(err)
		}
	}

	if got := f.command(t, "/keys titles add Go Developer"); !strings.Contains(got, "Send /top to see the result.") {
		t.Fatalf("unexpected reply: %q", got)
	}
	assertRematchRequest(t, f, sourceID, true, true)
	assertRematchRequest(t, f, "lever:waiting", true, false)
	assertRematchRequest(t, f, "lever:disabled", false, false)
	if kept, _ := f.store.GetSource(ctx, sourceID); kept.Cache.SnapshotHash == nil {
		t.Error("the fetch cache of a source must be left alone")
	}
}

type racingSources struct {
	app.SourceStore
	t     *testing.T
	raced bool
}

func (r *racingSources) PutSource(ctx context.Context, src sources.Source, expected int64) error {
	if !r.raced {
		r.raced = true
		stored, err := r.GetSource(ctx, src.SourceID)
		if err != nil {
			r.t.Fatal(err)
		}
		stored.FailureCount++
		if err := r.SourceStore.PutSource(ctx, stored, stored.Version); err != nil {
			r.t.Fatal(err)
		}
	}
	return r.SourceStore.PutSource(ctx, src, expected)
}

func TestKeysChangeRetriesARematchRequestThatLostARace(t *testing.T) {
	f := newBotFixture(t)
	f.deps.Sources = &racingSources{SourceStore: f.store, t: t}
	if got := f.command(t, "/keys titles add Go Developer"); !strings.Contains(got, "Send /top to see the result.") {
		t.Fatalf("unexpected reply: %q", got)
	}
	assertRematchRequest(t, f, sourceID, true, true)
	if got, _ := f.store.GetSource(t.Context(), sourceID); got.FailureCount != 1 {
		t.Errorf("failure count = %d, want the concurrent write to be kept", got.FailureCount)
	}
}
