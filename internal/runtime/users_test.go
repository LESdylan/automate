package runtime

import (
	"log/slog"
	"path/filepath"
	"slices"
	"testing"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/config"
	"github.com/LESdylan/automate/internal/domain/candidates"
)

func exampleUser(id, telegram, role string) config.User {
	return config.User{Candidate: config.Candidate{UserID: id, TelegramUserID: telegram, Enabled: true, AlertsEnabled: true, Threshold: 60}, Role: role}
}

func multiUserConfig(t *testing.T) config.Config {
	t.Helper()
	c := config.Default()
	c.Storage.Driver, c.Storage.Path = "sqlite", filepath.Join(t.TempDir(), "jobradar.db")
	c.Users = []config.User{exampleUser("u1", "1001", config.RoleAdmin), exampleUser("u2", "1002", config.RoleMember), exampleUser("u3", "1003", config.RoleMember)}
	c.Users[0].AcceptedSeniorityLevels = []string{"junior"}
	c.Users[1].AcceptedSeniorityLevels = []string{}
	c.Users[1].Titles = []string{}
	c.Users[1].SkillAliases = map[string][]string{}
	c.Users[1].ExcludedCompanyIDs = []string{}
	c.Users[2].Countries = []string{"FR"}
	c.Users[2].ChatID = "3003"
	return c
}

func userVersions(t *testing.T, store app.MatchStore, id string) [3]int64 {
	t.Helper()
	user, err := store.GetUser(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	profile, err := store.GetProfile(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	prefs, err := store.GetPreferences(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return [3]int64{user.Version, profile.Version, prefs.Version}
}

func TestUserSeedingWritesOnlyChanges(t *testing.T) {
	c := multiUserConfig(t)
	start := func(want map[string][3]int64) {
		t.Helper()
		r, err := New(t.Context(), c, slog.New(slog.DiscardHandler))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = r.Close() }()
		for id, versions := range want {
			if got := userVersions(t, r.matches, id); got != versions {
				t.Errorf("%s versions = %v, want %v", id, got, versions)
			}
		}
	}
	created := map[string][3]int64{"u1": {1, 1, 1}, "u2": {1, 1, 1}, "u3": {1, 1, 1}}
	start(created)
	start(created)
	c.Users[0].Enabled = false
	c.Users[1].Skills = []string{"go"}
	c.Users[2].Threshold = 80
	changed := map[string][3]int64{"u1": {2, 1, 1}, "u2": {1, 2, 1}, "u3": {1, 1, 2}}
	start(changed)
	start(changed)
}

func TestSeededUserRecords(t *testing.T) {
	c := multiUserConfig(t)
	r, err := New(t.Context(), c, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	for id, chat := range map[string]string{"u1": "1001", "u2": "1002", "u3": "3003"} {
		user, err := r.matches.GetUser(t.Context(), id)
		if err != nil || user.ChatID == nil || *user.ChatID != chat {
			t.Errorf("%s = %+v %v", id, user, err)
		}
	}
}

func TestSystemNoticesGoToAnAdmin(t *testing.T) {
	c := multiUserConfig(t)
	c.Users[0].Role, c.Users[2].Role = config.RoleMember, config.RoleAdmin
	c.Derive()
	if got := noticeChat(c); got != 1003 {
		t.Errorf("notice chat = %d", got)
	}
	c.Telegram.ChatID = 77
	if got := noticeChat(c); got != 77 {
		t.Errorf("explicit notice chat = %d", got)
	}
	single := config.Default()
	single.Telegram.AllowedUserIDs = []int64{1005, 1006}
	if got := noticeChat(single); got != 1005 {
		t.Errorf("single-user notice chat = %d", got)
	}
}

func TestAISkipsDisabledUsers(t *testing.T) {
	srv, rec := aiServer(t)
	c := aiConfig(t, srv.URL)
	c.AI.MaxPerTick = 1
	r := newWiredRuntime(t, c)
	runTick(t, r)
	publishTitledJob(t, srv.URL, "3", "Junior Go Engineer")
	publishTitledJob(t, srv.URL, "4", "Junior Go Engineer")
	redueSource(t, r, "greenhouse:orbit")
	runTick(t, r)
	enable := func(enabled bool) {
		t.Helper()
		user, err := r.matches.GetUser(t.Context(), "u1")
		if err != nil {
			t.Fatal(err)
		}
		user.Enabled = enabled
		if err := r.matches.PutUser(t.Context(), user, user.Version); err != nil {
			t.Fatal(err)
		}
		runTick(t, r)
	}
	before := rec.calls.Load()
	enable(false)
	if got := rec.calls.Load(); got != before {
		t.Errorf("a disabled user cost %d inference calls", got-before)
	}
	enable(true)
	if got := rec.calls.Load(); got != before+1 {
		t.Errorf("the enabled user made %d inference calls, want 1", got-before)
	}
}

func TestAutomationIgnoresDisabledUsers(t *testing.T) {
	c := multiUserConfig(t)
	c.Users[1].Enabled = false
	c.Derive()
	if got := matchedUsers(c); !slices.Equal(got, []string{"u1", "u3"}) {
		t.Errorf("matched users = %v", got)
	}
	if got := primaryUser(c); got != "u1" {
		t.Errorf("primary user = %q", got)
	}
}

func withUserRecords(t *testing.T, c config.Config, id string, use func(*Runtime, candidates.CandidateProfile, candidates.UserPreferences)) {
	t.Helper()
	r, err := New(t.Context(), c, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := r.Close(); err != nil {
			t.Fatal(err)
		}
	}()
	profile, err := r.matches.GetProfile(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	prefs, err := r.matches.GetPreferences(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	use(r, profile, prefs)
}

func loadUserProfileAndPrefs(t *testing.T, c config.Config, id string) (profile candidates.CandidateProfile, prefs candidates.UserPreferences) {
	t.Helper()
	withUserRecords(t, c, id, func(_ *Runtime, p candidates.CandidateProfile, pr candidates.UserPreferences) { profile, prefs = p, pr })
	return profile, prefs
}

func mutateUserRecords(t *testing.T, c config.Config, id string, mutate func(candidates.CandidateProfile, candidates.UserPreferences) (candidates.CandidateProfile, candidates.UserPreferences)) {
	t.Helper()
	withUserRecords(t, c, id, func(r *Runtime, profile candidates.CandidateProfile, prefs candidates.UserPreferences) {
		nextProfile, nextPrefs := mutate(profile, prefs)
		if err := r.matches.PutProfile(t.Context(), nextProfile, profile.Version); err != nil {
			t.Fatal(err)
		}
		if err := r.matches.PutPreferences(t.Context(), nextPrefs, prefs.Version); err != nil {
			t.Fatal(err)
		}
	})
}

func TestChatKeysSurviveSeedingAndResetRestoresConfig(t *testing.T) {
	c := multiUserConfig(t)
	c.Users[0].Titles = []string{"Backend Engineer"}
	c.Users[0].Skills = []string{"go"}
	c.Users[0].Threshold = 60

	mutateUserRecords(t, c, "u1", func(p candidates.CandidateProfile, pr candidates.UserPreferences) (candidates.CandidateProfile, candidates.UserPreferences) {
		var err error
		p, pr, err = candidates.ApplyKey(p, pr, "titles", "add", []string{"QA Engineer"})
		if err != nil {
			t.Fatal(err)
		}
		p, pr, err = candidates.ApplyKey(p, pr, "threshold", "set", []string{"75"})
		if err != nil {
			t.Fatal(err)
		}
		return p, pr
	})

	c.Users[0].Titles = []string{"Platform Engineer"}
	c.Users[0].Skills = []string{"rust"}
	c.Users[0].Threshold = 50
	gotProfile, gotPrefs := loadUserProfileAndPrefs(t, c, "u1")
	if gotProfile.Titles == nil || !slices.Equal(*gotProfile.Titles, []string{"Backend Engineer", "QA Engineer"}) {
		t.Errorf("chat-set titles overwritten on restart: %v", gotProfile.Titles)
	}
	if gotProfile.Skills == nil || !slices.Equal(*gotProfile.Skills, []string{"rust"}) {
		t.Errorf("unmodified skills not updated from config: %v", gotProfile.Skills)
	}
	if gotPrefs.Threshold != 75 {
		t.Errorf("chat-set threshold = %v, want 75", gotPrefs.Threshold)
	}

	mutateUserRecords(t, c, "u1", func(p candidates.CandidateProfile, pr candidates.UserPreferences) (candidates.CandidateProfile, candidates.UserPreferences) {
		var err error
		p, pr, err = candidates.ResetKey(p, pr, c.Users[0].Profile(), c.Users[0].Preferences(c.Discovery.NotifyThreshold), "titles")
		if err != nil {
			t.Fatal(err)
		}
		return p, pr
	})

	finalProfile, _ := loadUserProfileAndPrefs(t, c, "u1")
	if finalProfile.Titles == nil || !slices.Equal(*finalProfile.Titles, []string{"Platform Engineer"}) {
		t.Errorf("titles after reset = %v, want [Platform Engineer]", finalProfile.Titles)
	}
	if slices.Contains(finalProfile.ChatKeys, "titles") {
		t.Errorf("ChatKeys still contains titles: %v", finalProfile.ChatKeys)
	}
}
