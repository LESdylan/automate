package bot

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/domain/candidates"
	"github.com/LESdylan/automate/internal/domain/sources"
)

const (
	keysUsageAdd   = "Usage: /keys &lt;key&gt; add|remove|set &lt;values&gt;"
	keysUsageReset = "Usage: /keys &lt;key&gt; reset"
	keysRecheck    = "Stored jobs are checked against the new keys within a few minutes. Send /top to see the result."
)

func (s *Step) keys(ctx context.Context, r request) (string, error) {
	key, verb, rawValues, count := parseKeysCommand(r.update.Text)
	if count == 0 {
		profile, prefs, found, err := s.loadSearchRecords(ctx, r.user)
		if err != nil {
			return "", err
		}
		if !found {
			return noProfile, nil
		}
		return formatAllKeys(profile, prefs), nil
	}
	if !candidates.IsSearchKey(key) {
		return "Unknown key. Keys: " + strings.Join(candidates.SearchKeys(), ", ") + ".", nil
	}
	if count == 1 {
		profile, prefs, found, err := s.loadSearchRecords(ctx, r.user)
		if err != nil {
			return "", err
		}
		if !found {
			return noProfile, nil
		}
		vals, _ := candidates.ReadKey(profile, prefs, key)
		return key + ": " + joined(vals), nil
	}
	return s.mutateKey(ctx, r.user, key, verb, rawValues)
}

func (s *Step) mutateKey(ctx context.Context, userID, key, verb, rawValues string) (string, error) {
	profile, prefs, found, err := s.loadSearchRecords(ctx, userID)
	if err != nil {
		return "", err
	}
	if !found {
		return noProfile, nil
	}
	nextProfile, nextPrefs, msg, err := s.applyOrResetKey(userID, profile, prefs, key, verb, rawValues)
	if err != nil {
		return "", err
	}
	if msg != "" {
		return msg, nil
	}
	if err := s.saveSearchRecord(ctx, key, nextProfile, profile.Version, nextPrefs, prefs.Version); err != nil {
		return "", err
	}
	if err := s.requestRematch(ctx); err != nil {
		return "", err
	}
	vals, _ := candidates.ReadKey(nextProfile, nextPrefs, key)
	return key + ": " + joined(vals) + "\n" + keysRecheck, nil
}

func (s *Step) applyOrResetKey(userID string, profile candidates.CandidateProfile, prefs candidates.UserPreferences, key, verb, rawValues string) (candidates.CandidateProfile, candidates.UserPreferences, string, error) {
	var (
		nextProfile candidates.CandidateProfile
		nextPrefs   candidates.UserPreferences
		err         error
	)
	if verb == "reset" {
		if rawValues != "" {
			return profile, prefs, "reset takes no values. Usage: /keys " + key + " reset", nil
		}
		if s.cfg.Configured == nil {
			return profile, prefs, "Configured defaults are unavailable.", nil
		}
		cfgProfile, cfgPrefs, ok := s.cfg.Configured(userID)
		if !ok {
			return profile, prefs, "Configured defaults are unavailable for this user.", nil
		}
		nextProfile, nextPrefs, err = candidates.ResetKey(profile, prefs, cfgProfile, cfgPrefs, key)
	} else {
		var values []string
		if rawValues != "" {
			values = strings.Split(rawValues, ",")
		}
		nextProfile, nextPrefs, err = candidates.ApplyKey(profile, prefs, key, verb, values)
	}
	if err != nil {
		return profile, prefs, escape(err.Error()), nil
	}
	return nextProfile, nextPrefs, "", nil
}

func (s *Step) saveSearchRecord(ctx context.Context, key string, profile candidates.CandidateProfile, profileVer int64, prefs candidates.UserPreferences, prefsVer int64) error {
	if candidates.IsProfileKey(key) {
		if err := s.deps.Matches.PutProfile(ctx, profile, profileVer); err != nil {
			return fmt.Errorf("save profile: %w", err)
		}
		return nil
	}
	if err := s.deps.Matches.PutPreferences(ctx, prefs, prefsVer); err != nil {
		return fmt.Errorf("save preferences: %w", err)
	}
	return nil
}

func (s *Step) loadSearchRecords(ctx context.Context, userID string) (candidates.CandidateProfile, candidates.UserPreferences, bool, error) {
	profile, err := s.deps.Matches.GetProfile(ctx, userID)
	if errors.Is(err, app.ErrNotFound) {
		return candidates.CandidateProfile{}, candidates.UserPreferences{}, false, nil
	}
	if err != nil {
		return candidates.CandidateProfile{}, candidates.UserPreferences{}, false, fmt.Errorf("load profile: %w", err)
	}
	prefs, err := s.deps.Matches.GetPreferences(ctx, userID)
	if errors.Is(err, app.ErrNotFound) {
		return candidates.CandidateProfile{}, candidates.UserPreferences{}, false, nil
	}
	if err != nil {
		return candidates.CandidateProfile{}, candidates.UserPreferences{}, false, fmt.Errorf("load preferences: %w", err)
	}
	return profile, prefs, true, nil
}

func (s *Step) requestRematch(ctx context.Context) error {
	now := s.deps.Clock.Now()
	for cursor := ""; ; {
		page, err := s.deps.Sources.ListSources(ctx, pageSize, cursor)
		if err != nil {
			return fmt.Errorf("list sources: %w", err)
		}
		for _, src := range page.Items {
			if err := s.requestSourceRematch(ctx, src, now); err != nil {
				return err
			}
		}
		if cursor = page.Cursor; cursor == "" {
			return nil
		}
	}
}

func (s *Step) requestSourceRematch(ctx context.Context, src sources.Source, now time.Time) error {
	for attempt := 0; ; attempt++ {
		if !src.Enabled || src.State == sources.Disabled || src.State.IsCandidate() {
			return nil
		}
		src.RematchAfter = new("")
		if src.State == sources.Active {
			src.NextScheduledAt = &now
		}
		err := s.deps.Sources.PutSource(ctx, src, src.Version)
		if err == nil {
			return nil
		}
		if !errors.Is(err, app.ErrConflict) || attempt > 0 {
			return fmt.Errorf("request rematch of %s: %w", src.SourceID, err)
		}
		if src, err = s.deps.Sources.GetSource(ctx, src.SourceID); err != nil {
			return fmt.Errorf("reload source: %w", err)
		}
	}
}

func formatAllKeys(profile candidates.CandidateProfile, prefs candidates.UserPreferences) string {
	var b strings.Builder
	b.WriteString("Search keys")
	for _, k := range candidates.SearchKeys() {
		vals, _ := candidates.ReadKey(profile, prefs, k)
		b.WriteString("\n")
		b.WriteString(k)
		b.WriteString(": ")
		b.WriteString(joined(vals))
	}
	chatKeys := make([]string, 0, len(profile.ChatKeys)+len(prefs.ChatKeys))
	for _, k := range candidates.SearchKeys() {
		if slices.Contains(profile.ChatKeys, k) || slices.Contains(prefs.ChatKeys, k) {
			chatKeys = append(chatKeys, k)
		}
	}
	b.WriteString("\nSet from chat: ")
	b.WriteString(joined(chatKeys))
	b.WriteString("\n")
	b.WriteString(keysUsageAdd)
	b.WriteString("\n")
	b.WriteString(keysUsageReset)
	return b.String()
}

func parseKeysCommand(text string) (key, verb, rawValues string, tokenCount int) {
	_, rest := splitFirstToken(strings.TrimSpace(text))
	if rest == "" {
		return "", "", "", 0
	}
	keyToken, afterKey := splitFirstToken(rest)
	key = strings.ToLower(keyToken)
	if afterKey == "" {
		return key, "", "", 1
	}
	verbToken, afterVerb := splitFirstToken(afterKey)
	return key, strings.ToLower(verbToken), afterVerb, 2
}

func splitFirstToken(s string) (token, rest string) {
	s = strings.TrimLeftFunc(s, unicode.IsSpace)
	if s == "" {
		return "", ""
	}
	idx := strings.IndexFunc(s, unicode.IsSpace)
	if idx < 0 {
		return s, ""
	}
	return s[:idx], strings.TrimSpace(s[idx:])
}
