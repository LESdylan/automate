package candidates

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
)

type User struct {
	UserID, TelegramUserID string
	ChatID                 *string
	Enabled                bool
	Version                int64
}

type CandidateProfile struct {
	UserID                                  string
	AcceptedSeniorityLevels                 []string
	SkillAliases                            map[string][]string
	Categories, Titles, Skills              *[]string
	ExperienceYears                         *float64
	Seniority                               *string
	Languages, Countries, RemoteEligibility *[]string
	ChatKeys                                []string
	Version                                 int64
}

type UserPreferences struct {
	UserID                                     string
	ExcludedCompanyIDs, ExcludedTitleKeywords  []string
	AcceptsRelocation                          bool
	CompanyIDs                                 []string
	EmploymentTypes, Locations, RemotePolicies *[]string
	HardDimensions                             []string
	Weights                                    map[string]float64
	Threshold                                  float64
	AlertsEnabled                              bool
	ChatKeys                                   []string
	Version                                    int64
}

type Result string

const (
	Compatible   Result = "compatible"
	Incompatible Result = "incompatible"
	Unknown      Result = "unknown"
)

type Verdict struct {
	Result   Result
	Score    float64
	Evidence *string
}

type JobMatch struct {
	UserID, JobID                      string
	MatchedAt                          time.Time
	JobHash                            string
	ProfileVersion, PreferencesVersion int64
	Verdicts                           map[string]Verdict
	Score                              float64
	Rejected                           bool
	Explanation                        string
	MatchedSkills, MissingSkills       []string
	IntentID                           *string
	Notification                       *Notification
	Version                            int64
}

type Preference string

const (
	More Preference = "more"
	Less Preference = "less"
)

type UserFeedback struct {
	UserID, JobID string
	Preference    Preference
	ChangedAt     time.Time
	ActionID      string
	Version       int64
}

type Notification struct {
	ID, UserID, JobID, ChatID string
	CreatedAt                 time.Time
	NotifiedAt                *time.Time
	Status                    string
	ExpiresAt                 time.Time
	Version                   int64
}

type NotificationOutbox struct {
	ID, UserID, JobID, MatchKey string
	DueAt                       time.Time
	Attempts                    int64
	DispatchState, Payload      string
	ExpiresAt                   time.Time
	Version                     int64
}

func (p UserPreferences) NotifyThreshold(fallback int) int {
	if p.Threshold <= 0 {
		return fallback
	}
	return int(math.Ceil(p.Threshold))
}

func missing(ids ...string) bool {
	for _, id := range ids {
		if strings.TrimSpace(id) == "" {
			return true
		}
	}
	return false
}

func dimension(key string) bool {
	switch key {
	case "category", "title", "seniority", "employment_type", "geography", "remote_eligibility", "skills", "experience", "languages":
		return true
	}
	return false
}

func nonnegative(n float64) bool { return n >= 0 && !math.IsInf(n, 0) }

func (u User) Validate() error {
	if missing(u.UserID, u.TelegramUserID) || u.ChatID != nil && missing(*u.ChatID) {
		return errors.New("missing user identifier")
	}
	return nil
}

func (p CandidateProfile) Validate() error {
	if missing(p.UserID) {
		return errors.New("missing profile user")
	}
	if p.ExperienceYears != nil && !nonnegative(*p.ExperienceYears) {
		return errors.New("invalid experience")
	}
	levels := p.AcceptedSeniorityLevels
	if p.Seniority != nil {
		levels = append([]string{*p.Seniority}, levels...)
	}
	for _, level := range levels {
		switch level {
		case "intern", "entry", "junior", "associate", "mid", "senior", "lead", "staff", "principal", "manager", "director", "executive":
		default:
			return errors.New("invalid seniority")
		}
	}
	return validateChatKeys(p.ChatKeys, true)
}

func validEmploymentType(e string) bool {
	switch e {
	case "full_time", "part_time", "contract", "temporary", "internship", "apprenticeship":
		return true
	default:
		return false
	}
}

func validRemotePolicy(r string) bool {
	switch r {
	case "remote", "hybrid", "onsite":
		return true
	default:
		return false
	}
}

func validateOptionSlice(values *[]string, valid func(string) bool, errMsg string) error {
	if values == nil {
		return nil
	}
	for _, v := range *values {
		if !valid(v) {
			return errors.New(errMsg)
		}
	}
	return nil
}

func (p UserPreferences) Validate() error {
	if missing(p.UserID) || missing(p.CompanyIDs...) || missing(p.ExcludedCompanyIDs...) {
		return errors.New("missing preference identifier")
	}
	if err := validateOptionSlice(p.EmploymentTypes, validEmploymentType, "invalid employment type"); err != nil {
		return err
	}
	if err := validateOptionSlice(p.RemotePolicies, validRemotePolicy, "invalid remote policy"); err != nil {
		return err
	}
	for _, d := range p.HardDimensions {
		if !dimension(d) {
			return fmt.Errorf("invalid hard dimension %q", d)
		}
	}
	for d, w := range p.Weights {
		if !dimension(d) || !nonnegative(w) {
			return fmt.Errorf("invalid weight for %q", d)
		}
	}
	if !nonnegative(p.Threshold) || p.Threshold > 100 {
		return errors.New("invalid threshold")
	}
	return validateChatKeys(p.ChatKeys, false)
}

func (v Verdict) Validate() error {
	switch v.Result {
	case Compatible, Incompatible:
	case Unknown:
		if v.Score != 0.5 {
			return errors.New("unknown verdict requires score 0.5")
		}
	default:
		return errors.New("invalid verdict")
	}
	if !nonnegative(v.Score) || v.Score > 1 {
		return errors.New("invalid verdict score")
	}
	return nil
}

func (m JobMatch) Validate() error {
	if missing(m.UserID, m.JobID, m.JobHash) || m.IntentID != nil && missing(*m.IntentID) || m.MatchedAt.IsZero() {
		return errors.New("incomplete match")
	}
	if !nonnegative(m.Score) || m.Score > 100 {
		return errors.New("invalid match score")
	}
	for d, v := range m.Verdicts {
		if !dimension(d) {
			return fmt.Errorf("invalid dimension %q", d)
		}
		if err := v.Validate(); err != nil {
			return fmt.Errorf("%s: %w", d, err)
		}
	}
	if n := m.Notification; n != nil {
		if n.UserID != m.UserID || n.JobID != m.JobID {
			return errors.New("notification does not belong to match")
		}
		return n.Validate()
	}
	return nil
}

func (f UserFeedback) Validate() error {
	if missing(f.UserID, f.JobID, f.ActionID) || f.ChangedAt.IsZero() {
		return errors.New("incomplete feedback")
	}
	if f.Preference != More && f.Preference != Less {
		return errors.New("invalid feedback preference")
	}
	return nil
}

func (n Notification) Validate() error {
	if missing(n.ID, n.UserID, n.JobID, n.ChatID) || n.CreatedAt.IsZero() || n.ExpiresAt.IsZero() {
		return errors.New("incomplete notification")
	}
	switch n.Status {
	case "pending", "delivered", "uncertain", "failed", "expired":
	default:
		return errors.New("invalid delivery status")
	}
	terminal := n.Status == "delivered" || n.Status == "failed"
	if terminal != (n.NotifiedAt != nil) {
		return errors.New("inconsistent delivery time")
	}
	return nil
}

func (n NotificationOutbox) Validate() error {
	if missing(n.ID, n.UserID, n.JobID, n.MatchKey) || n.DueAt.IsZero() || n.ExpiresAt.IsZero() || n.Attempts < 0 {
		return errors.New("invalid outbox item")
	}
	switch n.DispatchState {
	case "pending", "in_flight", "uncertain":
	default:
		return errors.New("invalid dispatch state")
	}
	return nil
}
