package config

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/LESdylan/automate/internal/domain/candidates"
)

const (
	RoleAdmin  = "admin"
	RoleMember = "member"
	maxUsers   = 50

	defaultMatchesPerTick      = 200
	defaultNotificationsPerDay = 20
)

type Candidate struct {
	UserID                  string              `json:"user_id"`
	TelegramUserID          string              `json:"telegram_user_id"`
	ChatID                  string              `json:"chat_id"`
	Enabled                 bool                `json:"enabled"`
	AlertsEnabled           bool                `json:"alerts_enabled"`
	Threshold               float64             `json:"threshold"`
	AcceptedSeniorityLevels []string            `json:"accepted_seniority_levels"`
	Categories              []string            `json:"categories"`
	Titles                  []string            `json:"titles"`
	Skills                  []string            `json:"skills"`
	Languages               []string            `json:"languages"`
	Countries               []string            `json:"countries"`
	ExperienceYears         *float64            `json:"experience_years"`
	Seniority               string              `json:"seniority"`
	Locations               []string            `json:"locations"`
	RemotePolicies          []string            `json:"remote_policies"`
	EmploymentTypes         []string            `json:"employment_types"`
	AcceptsRelocation       bool                `json:"accepts_relocation"`
	RemoteEligibility       []string            `json:"remote_eligibility"`
	ExcludedCompanyIDs      []string            `json:"excluded_company_ids"`
	ExcludedTitleKeywords   []string            `json:"excluded_title_keywords"`
	SkillAliases            map[string][]string `json:"skill_aliases"`
}

type User struct {
	Candidate
	Role string `json:"role"`
}

func defaultCandidate() Candidate {
	return Candidate{AlertsEnabled: true, Threshold: 60}
}

func (k Candidate) configured() bool {
	if len(k.AcceptedSeniorityLevels) == 0 {
		k.AcceptedSeniorityLevels = nil
	}
	return !reflect.DeepEqual(k, defaultCandidate())
}

func (u *User) UnmarshalJSON(data []byte) error {
	type plain User
	decoded := plain{Candidate: defaultCandidate()}
	if err := decode(data, &decoded); err != nil {
		return fmt.Errorf("user: %w", err)
	}
	*u = User(decoded)
	return nil
}

func (c Config) EffectiveUsers() []User {
	if len(c.Users) == 0 {
		if c.Candidate.UserID == "" {
			return nil
		}
		return []User{{Candidate: c.Candidate, Role: RoleAdmin}}
	}
	users := slices.Clone(c.Users)
	for i := range users {
		if users[i].ChatID == "" {
			users[i].ChatID = users[i].TelegramUserID
		}
	}
	return users
}

func (c *Config) Derive() {
	users := c.EffectiveUsers()
	if len(c.Users) > 0 && c.Discovery.MaxMatchesPerUserPerTick == 0 {
		c.Discovery.MaxMatchesPerUserPerTick = defaultMatchesPerTick
	}
	if len(c.Users) > 0 && c.Telegram.MaxNotificationsPerUserPerDay == 0 {
		c.Telegram.MaxNotificationsPerUserPerDay = defaultNotificationsPerDay
	}
	c.deriveDiscoveryUsers(users)
	c.deriveTelegramUsers(users)
}

func (c *Config) deriveDiscoveryUsers(users []User) {
	if len(c.Discovery.UserIDs) != 0 {
		return
	}
	for _, u := range users {
		if strings.TrimSpace(u.UserID) != "" {
			c.Discovery.UserIDs = append(c.Discovery.UserIDs, u.UserID)
		}
	}
}

func (c *Config) deriveTelegramUsers(users []User) {
	deriveAllowed, deriveAdmins := len(c.Telegram.AllowedUserIDs) == 0, len(c.Telegram.AdminUserIDs) == 0
	for _, u := range users {
		id, err := strconv.ParseInt(u.TelegramUserID, 10, 64)
		if err != nil {
			continue
		}
		if deriveAllowed {
			c.Telegram.AllowedUserIDs = append(c.Telegram.AllowedUserIDs, id)
		}
		reachable := len(c.Users) > 0 || slices.Contains(c.Telegram.AllowedUserIDs, id)
		if deriveAdmins && u.Role == RoleAdmin && reachable {
			c.Telegram.AdminUserIDs = append(c.Telegram.AdminUserIDs, id)
		}
	}
}

func (c Config) validateUsers() error {
	if len(c.Users) == 0 {
		return nil
	}
	if c.Candidate.configured() {
		return errors.New("set either candidate or users, not both")
	}
	if len(c.Users) > maxUsers {
		return fmt.Errorf("at most %d users", maxUsers)
	}
	names, admins, err := c.validateUserEntries()
	if err != nil {
		return err
	}
	if err := c.validateChats(); err != nil {
		return err
	}
	for _, id := range c.Discovery.UserIDs {
		if !names[id] {
			return fmt.Errorf("discovery user %q is not a configured user", id)
		}
	}
	return c.validateAdminSet(admins)
}

func (c Config) validateUserEntries() (map[string]bool, map[int64]bool, error) {
	names, telegram := make(map[string]bool, len(c.Users)), make(map[int64]bool, len(c.Users))
	admins := make(map[int64]bool)
	for i, u := range c.Users {
		id, err := validateUserEntry(u, c.Discovery.NotifyThreshold)
		if err != nil {
			return nil, nil, fmt.Errorf("users[%d]: %w", i, err)
		}
		if names[u.UserID] {
			return nil, nil, fmt.Errorf("users[%d]: duplicate user ID", i)
		}
		if telegram[id] {
			return nil, nil, fmt.Errorf("users[%d]: duplicate Telegram user ID", i)
		}
		names[u.UserID], telegram[id] = true, true
		if u.Role == RoleAdmin {
			admins[id] = true
		}
	}
	return names, admins, nil
}

func validateUserEntry(u User, notifyThreshold int) (int64, error) {
	if strings.TrimSpace(u.UserID) == "" {
		return 0, errors.New("user ID required")
	}
	if u.Role != RoleAdmin && u.Role != RoleMember {
		return 0, fmt.Errorf("role must be %s or %s", RoleAdmin, RoleMember)
	}
	if err := u.validate(notifyThreshold); err != nil {
		return 0, err
	}
	id, err := strconv.ParseInt(u.TelegramUserID, 10, 64)
	if err != nil || strconv.FormatInt(id, 10) != u.TelegramUserID {
		return 0, errors.New("invalid Telegram user ID")
	}
	return id, nil
}

func (c Config) validateAdminSet(admins map[int64]bool) error {
	listed := make(map[int64]bool, len(c.Telegram.AdminUserIDs))
	for _, id := range c.Telegram.AdminUserIDs {
		listed[id] = true
	}
	if !reflect.DeepEqual(listed, admins) {
		return errors.New("telegram admin user IDs disagree with the users that have the admin role")
	}
	return nil
}

func (c Config) validateChats() error {
	owners := make(map[string]string, 2*len(c.Users))
	for _, u := range c.Users {
		owners[u.TelegramUserID] = u.UserID
	}
	for i, u := range c.EffectiveUsers() {
		if owner, taken := owners[u.ChatID]; taken && owner != u.UserID {
			return fmt.Errorf("users[%d]: chat ID belongs to another user", i)
		}
		owners[u.ChatID] = u.UserID
	}
	return nil
}

func (c Config) validateCandidate() error {
	k := c.Candidate
	if k.UserID == "" {
		if k.TelegramUserID != "" || k.ChatID != "" {
			return errors.New("candidate user ID required")
		}
		return nil
	}
	return k.validate(c.Discovery.NotifyThreshold)
}

func (k Candidate) validate(notifyThreshold int) error {
	id, err := strconv.ParseInt(k.TelegramUserID, 10, 64)
	if err != nil || id <= 0 {
		return errors.New("invalid candidate Telegram user ID")
	}
	if err := validateNonEmptyStrings(k.RemoteEligibility, "invalid remote eligibility"); err != nil {
		return err
	}
	if err := validateNonEmptyStrings(k.ExcludedTitleKeywords, "invalid excluded title keyword"); err != nil {
		return err
	}
	if err := validateSkillAliases(k.SkillAliases); err != nil {
		return err
	}
	if err := k.Profile().Validate(); err != nil {
		return fmt.Errorf("candidate profile: %w", err)
	}
	if err := k.Preferences(notifyThreshold).Validate(); err != nil {
		return fmt.Errorf("candidate preferences: %w", err)
	}
	return nil
}

func validateNonEmptyStrings(values []string, errMsg string) error {
	for _, v := range values {
		if strings.TrimSpace(v) == "" {
			return errors.New(errMsg)
		}
	}
	return nil
}

func validateSkillAliases(skillAliases map[string][]string) error {
	for skill, aliases := range skillAliases {
		if strings.TrimSpace(skill) == "" {
			return errors.New("invalid skill alias")
		}
		if err := validateNonEmptyStrings(aliases, "invalid skill alias"); err != nil {
			return err
		}
	}
	return nil
}

func (k Candidate) Account() candidates.User {
	user := candidates.User{UserID: k.UserID, TelegramUserID: k.TelegramUserID, Enabled: k.Enabled}
	if k.ChatID != "" {
		user.ChatID = new(k.ChatID)
	}
	return user
}

func (k Candidate) Profile() candidates.CandidateProfile {
	profile := candidates.CandidateProfile{UserID: k.UserID, AcceptedSeniorityLevels: slices.Clone(k.AcceptedSeniorityLevels)}
	for _, field := range []struct {
		values []string
		target **[]string
	}{
		{k.Categories, &profile.Categories},
		{k.Titles, &profile.Titles},
		{k.Skills, &profile.Skills},
		{k.Languages, &profile.Languages},
		{k.Countries, &profile.Countries},
		{k.RemoteEligibility, &profile.RemoteEligibility},
	} {
		if field.values != nil {
			*field.target = new(slices.Clone(field.values))
		}
	}
	if k.ExperienceYears != nil {
		profile.ExperienceYears = new(*k.ExperienceYears)
	}
	if k.Seniority != "" {
		profile.Seniority = new(k.Seniority)
	}
	if k.SkillAliases != nil {
		aliases := make(map[string][]string, len(k.SkillAliases))
		for skill, list := range k.SkillAliases {
			aliases[skill] = slices.Clone(list)
		}
		profile.SkillAliases = aliases
	}
	return profile
}

func (k Candidate) Preferences(notifyThreshold int) candidates.UserPreferences {
	threshold := k.Threshold
	if threshold == 0 {
		threshold = float64(notifyThreshold)
	}
	prefs := candidates.UserPreferences{UserID: k.UserID, AlertsEnabled: k.AlertsEnabled, Threshold: threshold,
		AcceptsRelocation: k.AcceptsRelocation, ExcludedCompanyIDs: slices.Clone(k.ExcludedCompanyIDs), ExcludedTitleKeywords: slices.Clone(k.ExcludedTitleKeywords)}
	for _, field := range []struct {
		values []string
		target **[]string
	}{
		{k.Locations, &prefs.Locations},
		{k.RemotePolicies, &prefs.RemotePolicies},
		{k.EmploymentTypes, &prefs.EmploymentTypes},
	} {
		if field.values != nil {
			*field.target = new(slices.Clone(field.values))
		}
	}
	return prefs
}

func (c Config) CandidateUser() candidates.User {
	return c.Candidate.Account()
}

func (c Config) CandidateProfile() candidates.CandidateProfile {
	return c.Candidate.Profile()
}

func (c Config) CandidatePreferences() candidates.UserPreferences {
	return c.Candidate.Preferences(c.Discovery.NotifyThreshold)
}
