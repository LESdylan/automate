package jobs

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"net/url"
	"strings"
	"time"
)

type EmploymentType string
type RemotePolicy string
type Seniority string
type SalaryPeriod string
type Status string

const (
	FullTime       EmploymentType = "full_time"
	PartTime       EmploymentType = "part_time"
	Contract       EmploymentType = "contract"
	Temporary      EmploymentType = "temporary"
	Internship     EmploymentType = "internship"
	Apprenticeship EmploymentType = "apprenticeship"
	Remote         RemotePolicy   = "remote"
	Hybrid         RemotePolicy   = "hybrid"
	Onsite         RemotePolicy   = "onsite"
	Intern         Seniority      = "intern"
	Entry          Seniority      = "entry"
	Junior         Seniority      = "junior"
	Associate      Seniority      = "associate"
	Mid            Seniority      = "mid"
	Senior         Seniority      = "senior"
	Lead           Seniority      = "lead"
	Staff          Seniority      = "staff"
	Principal      Seniority      = "principal"
	Manager        Seniority      = "manager"
	Director       Seniority      = "director"
	Executive      Seniority      = "executive"
	Hourly         SalaryPeriod   = "hourly"
	Daily          SalaryPeriod   = "daily"
	Weekly         SalaryPeriod   = "weekly"
	Monthly        SalaryPeriod   = "monthly"
	Yearly         SalaryPeriod   = "yearly"
	Active         Status         = "active"
	Expired        Status         = "expired"
)

type Posting struct {
	ExternalID                               string
	Title, ListingURL, ApplyURL, Description *string
	Company, CompanySlug                     *string
	Locations                                *[]string
	Remote, Listed, RelocationSupport        *bool
	WorkplaceType, EmploymentType, Language  *string
	Department, CountryCode                  *string
	PublishedAt, ProviderUpdatedAt           *time.Time
	Compensation                             json.RawMessage
}

type Salary struct {
	SalaryMin, SalaryMax, Currency *string
	SalaryPeriod                   *SalaryPeriod
}

type Job struct {
	JobID, ExternalID, SourceID, CompanyID, CompanyName  string
	OriginalApplicationURL, CanonicalURL, Title, Excerpt *string
	RequiredSkills, PreferredSkills                      *[]string
	ExperienceMinYears, ExperienceMaxYears               *float64
	Seniority                                            *Seniority
	EmploymentType                                       *EmploymentType
	Category                                             *string
	Languages, Location                                  *[]string
	Country                                              *string
	RemotePolicy                                         *RemotePolicy
	RelocationSupport                                    *bool
	RemoteEligibilityRestrictions                        *[]string
	Salary
	PublishedAt, ProviderUpdatedAt                 *time.Time
	FirstObservedAt, LastObservedAt, LastUpdatedAt time.Time
	ContentHash                                    string
	Status                                         Status
	ExpiredAt, ExpiresAt                           *time.Time
	RepostOf, PossibleDuplicateOf                  *string
	Version                                        int64
}

type DedupKey struct {
	Kind, Hash, JobID string
	Version           int64
}

func (k DedupKey) Validate() error {
	if (k.Kind != "U" && k.Kind != "K") || strings.TrimSpace(k.Hash) == "" || strings.TrimSpace(k.JobID) == "" {
		return errors.New("invalid dedup key")
	}
	return nil
}

func validateURL(raw *string) error {
	if raw == nil {
		return nil
	}
	u, err := url.Parse(*raw)
	if err != nil {
		return fmt.Errorf("parse job URL: %w", err)
	}
	if u.Scheme != "https" || u.Hostname() == "" {
		return errors.New("job URL must be absolute HTTPS")
	}
	return nil
}

func (p Posting) Validate() error {
	if strings.TrimSpace(p.ExternalID) == "" {
		return errors.New("missing external ID")
	}
	if err := validateURL(p.ListingURL); err != nil {
		return fmt.Errorf("listing: %w", err)
	}
	return validateURL(p.ApplyURL)
}

func (s Salary) Validate() error {
	if s.SalaryPeriod != nil {
		switch *s.SalaryPeriod {
		case Hourly, Daily, Weekly, Monthly, Yearly:
		default:
			return errors.New("invalid salary period")
		}
	}
	var minValue *big.Rat
	for _, raw := range []*string{s.SalaryMin, s.SalaryMax} {
		if raw == nil {
			continue
		}
		if strings.Trim(*raw, "0123456789.") != "" {
			return errors.New("expected nonnegative decimal salary")
		}
		value, ok := new(big.Rat).SetString(*raw)
		if !ok {
			return errors.New("invalid decimal salary")
		}
		if minValue != nil && value.Cmp(minValue) < 0 {
			return errors.New("salary maximum below minimum")
		}
		minValue = value
	}
	return nil
}

func (j Job) PostedAt() time.Time {
	if j.PublishedAt != nil {
		return *j.PublishedAt
	}
	return j.FirstObservedAt
}

func (j Job) PostedWithin(now time.Time, maxDays int) bool {
	return maxDays <= 0 || DaysSince(j.PostedAt(), now) <= maxDays
}

func DaysSince(t, now time.Time) int {
	day := func(v time.Time) time.Time {
		y, m, d := v.UTC().Date()
		return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	}
	return int(day(now).Sub(day(t)) / (24 * time.Hour))
}

func (j Job) Validate() error {
	if err := validateJobIDs(j); err != nil {
		return err
	}
	if j.FirstObservedAt.IsZero() || j.LastObservedAt.Before(j.FirstObservedAt) || j.LastUpdatedAt.Before(j.FirstObservedAt) {
		return errors.New("invalid observation or update time")
	}
	if j.Status != Active && j.Status != Expired {
		return errors.New("invalid job status")
	}
	if j.Excerpt != nil && len(*j.Excerpt) > 1024 {
		return errors.New("excerpt exceeds 1 KB")
	}
	if err := validateJobEnums(j); err != nil {
		return err
	}
	if err := validateJobExperience(j.ExperienceMinYears, j.ExperienceMaxYears); err != nil {
		return err
	}
	for _, raw := range []*string{j.OriginalApplicationURL, j.CanonicalURL} {
		if err := validateURL(raw); err != nil {
			return fmt.Errorf("application: %w", err)
		}
	}
	return j.Salary.Validate()
}

func validateJobIDs(j Job) error {
	for _, id := range []string{j.JobID, j.ExternalID, j.SourceID, j.CompanyID, j.ContentHash} {
		if strings.TrimSpace(id) == "" {
			return errors.New("missing job identity or hash")
		}
	}
	for _, id := range []*string{j.RepostOf, j.PossibleDuplicateOf} {
		if id != nil && strings.TrimSpace(*id) == "" {
			return errors.New("empty related job ID")
		}
	}
	return nil
}

func validateJobEnums(j Job) error {
	if j.EmploymentType != nil {
		switch *j.EmploymentType {
		case FullTime, PartTime, Contract, Temporary, Internship, Apprenticeship:
		default:
			return errors.New("invalid employment type")
		}
	}
	if j.RemotePolicy != nil {
		switch *j.RemotePolicy {
		case Remote, Hybrid, Onsite:
		default:
			return errors.New("invalid remote policy")
		}
	}
	if j.Seniority != nil {
		switch *j.Seniority {
		case Intern, Entry, Junior, Associate, Mid, Senior, Lead, Staff, Principal, Manager, Director, Executive:
		default:
			return errors.New("invalid seniority")
		}
	}
	return nil
}

func validateJobExperience(minYears, maxYears *float64) error {
	for _, years := range []*float64{minYears, maxYears} {
		if years != nil && (*years < 0 || math.IsNaN(*years) || math.IsInf(*years, 0)) {
			return errors.New("invalid experience")
		}
	}
	if minYears != nil && maxYears != nil && *minYears > *maxYears {
		return errors.New("experience maximum below minimum")
	}
	return nil
}
