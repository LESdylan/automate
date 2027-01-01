package runtime

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/config"
	"github.com/LESdylan/automate/internal/domain/candidates"
)

func noticeChat(c config.Config) int64 {
	recipients := c.Telegram.AllowedUserIDs
	if len(c.Users) > 0 {
		recipients = c.Telegram.AdminUserIDs
	}
	if c.Telegram.ChatID != 0 || len(recipients) == 0 {
		return c.Telegram.ChatID
	}
	return recipients[0]
}

func primaryUser(c config.Config) string {
	for _, u := range c.EffectiveUsers() {
		if u.Role == config.RoleAdmin {
			return u.UserID
		}
	}
	return ""
}

func matchedUsers(c config.Config) []string {
	disabled := make(map[string]bool)
	for _, u := range c.EffectiveUsers() {
		disabled[u.UserID] = !u.Enabled
	}
	return slices.DeleteFunc(slices.Clone(c.Discovery.UserIDs), func(id string) bool { return disabled[id] })
}

func configuredUsers(c config.Config) []string {
	ids := slices.Clone(c.Discovery.UserIDs)
	for _, u := range c.EffectiveUsers() {
		if !slices.Contains(ids, u.UserID) {
			ids = append(ids, u.UserID)
		}
	}
	return ids
}

func seedUsers(ctx context.Context, store app.MatchStore, c config.Config) error {
	for _, u := range c.EffectiveUsers() {
		if err := seedUser(ctx, store, u, c.Discovery.NotifyThreshold); err != nil {
			return fmt.Errorf("user %q: %w", u.UserID, err)
		}
	}
	return nil
}

func seedUser(ctx context.Context, store app.MatchStore, u config.User, notifyThreshold int) error {
	user := u.Account()
	if err := seedUserAccount(ctx, store, user); err != nil {
		return err
	}
	if err := seedUserProfile(ctx, store, u.Profile(), user.UserID); err != nil {
		return err
	}
	return seedUserPreferences(ctx, store, u.Preferences(notifyThreshold), user.UserID)
}

func seedUserAccount(ctx context.Context, store app.MatchStore, user candidates.User) error {
	stored, err := store.GetUser(ctx, user.UserID)
	if err != nil && !errors.Is(err, app.ErrNotFound) {
		return fmt.Errorf("read user: %w", err)
	}
	user.Version = stored.Version
	if err != nil || !reflect.DeepEqual(user, stored) {
		if err := store.PutUser(ctx, user, stored.Version); err != nil {
			return fmt.Errorf("seed user: %w", err)
		}
	}
	return nil
}

func seedUserProfile(ctx context.Context, store app.MatchStore, profile candidates.CandidateProfile, userID string) error {
	storedProfile, err := store.GetProfile(ctx, userID)
	if err != nil && !errors.Is(err, app.ErrNotFound) {
		return fmt.Errorf("read profile: %w", err)
	}
	if err == nil {
		for _, k := range storedProfile.ChatKeys {
			if candidates.IsProfileKey(k) {
				profile, _, _ = candidates.CopyKey(profile, candidates.UserPreferences{}, storedProfile, candidates.UserPreferences{}, k)
			}
		}
		profile.ChatKeys = slices.Clone(storedProfile.ChatKeys)
	}
	profile.Version = storedProfile.Version
	if err != nil || !reflect.DeepEqual(comparableProfile(profile), comparableProfile(storedProfile)) {
		if err := store.PutProfile(ctx, profile, storedProfile.Version); err != nil {
			return fmt.Errorf("seed profile: %w", err)
		}
	}
	return nil
}

func seedUserPreferences(ctx context.Context, store app.MatchStore, prefs candidates.UserPreferences, userID string) error {
	storedPrefs, err := store.GetPreferences(ctx, userID)
	if err != nil && !errors.Is(err, app.ErrNotFound) {
		return fmt.Errorf("read preferences: %w", err)
	}
	if err == nil {
		for _, k := range storedPrefs.ChatKeys {
			if candidates.IsSearchKey(k) && !candidates.IsProfileKey(k) {
				_, prefs, _ = candidates.CopyKey(candidates.CandidateProfile{}, prefs, candidates.CandidateProfile{}, storedPrefs, k)
			}
		}
		prefs.ChatKeys = slices.Clone(storedPrefs.ChatKeys)
	}
	prefs.Version = storedPrefs.Version
	if err != nil || !reflect.DeepEqual(comparablePreferences(prefs), comparablePreferences(storedPrefs)) {
		if err := store.PutPreferences(ctx, prefs, storedPrefs.Version); err != nil {
			return fmt.Errorf("seed preferences: %w", err)
		}
	}
	return nil
}

func comparableProfile(p candidates.CandidateProfile) candidates.CandidateProfile {
	if len(p.AcceptedSeniorityLevels) == 0 {
		p.AcceptedSeniorityLevels = nil
	}
	if len(p.SkillAliases) == 0 {
		p.SkillAliases = nil
	}
	if len(p.ChatKeys) == 0 {
		p.ChatKeys = nil
	}
	return p
}

func comparablePreferences(p candidates.UserPreferences) candidates.UserPreferences {
	for _, list := range []*[]string{&p.ExcludedCompanyIDs, &p.ExcludedTitleKeywords, &p.CompanyIDs, &p.HardDimensions, &p.ChatKeys} {
		if len(*list) == 0 {
			*list = nil
		}
	}
	if len(p.Weights) == 0 {
		p.Weights = nil
	}
	return p
}
