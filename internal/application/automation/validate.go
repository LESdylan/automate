package automation

import (
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

var (
	consumerPattern = regexp.MustCompile(`^[a-z0-9_-]{1,64}$`)
	sourceIDPattern = regexp.MustCompile(`^(greenhouse|lever|ashby):[a-z0-9_-]{1,64}$`)
	jobIDPattern    = regexp.MustCompile(`^[0-9a-f]{32}$`)
	tokenPattern    = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	currencyPattern = regexp.MustCompile(`^[A-Z]{3}$`)
	salaryPattern   = regexp.MustCompile(`^[0-9.]+$`)
)

var (
	applicationStates = []string{"discovered", "saved", "ignored", "applied", "interview", "offer", "rejected", "withdrawn"}
	providers         = []string{"greenhouse", "lever", "ashby"}
	seniorities       = []string{"intern", "entry", "junior", "associate", "mid", "senior", "lead", "staff", "principal", "manager", "director", "executive"}
	employmentTypes   = []string{"full_time", "part_time", "contract", "temporary", "internship", "apprenticeship"}
	remotePolicies    = []string{"remote", "hybrid", "onsite"}
	salaryPeriods     = []string{"hourly", "daily", "weekly", "monthly", "yearly"}
)

type validation struct {
	prefix string
	errors []FieldError
}

func (v *validation) fail(path, reason string) {
	v.errors = append(v.errors, FieldError{Path: v.prefix + path, Reason: reason})
}

func (v *validation) text(path, value string, minLen, maxLen int) {
	if !utf8.ValidString(value) || strings.ContainsRune(value, 0) {
		v.fail(path, "must be valid UTF-8 without NUL")
		return
	}
	if len(value) < minLen || len(value) > maxLen {
		v.fail(path, fmt.Sprintf("length must be between %d and %d bytes", minLen, maxLen))
	}
}

func (v *validation) optionalText(path string, value *string, minLen, maxLen int) {
	if value != nil {
		v.text(path, *value, minLen, maxLen)
	}
}

func (v *validation) enum(path, value string, allowed []string) {
	for _, a := range allowed {
		if value == a {
			return
		}
	}
	v.fail(path, "must be one of "+strings.Join(allowed, ", "))
}

func (v *validation) optionalEnum(path string, value *string, allowed []string) {
	if value != nil {
		v.enum(path, *value, allowed)
	}
}

func (v *validation) pattern(path, value string, re *regexp.Regexp) {
	if !re.MatchString(value) {
		v.fail(path, "must match "+re.String())
	}
}

func (v *validation) optionalPattern(path string, value *string, re *regexp.Regexp) {
	if value != nil {
		v.pattern(path, *value, re)
	}
}

func (v *validation) strings(path string, values *[]string, maxItems, itemMin, itemMax int) {
	if values == nil {
		return
	}
	if len(*values) > maxItems {
		v.fail(path, fmt.Sprintf("must have at most %d items", maxItems))
	}
	for i, value := range *values {
		v.text(fmt.Sprintf("%s/%d", path, i), value, itemMin, itemMax)
	}
}

func (v *validation) instant(path string, value *string) *time.Time {
	if value == nil {
		return nil
	}
	parsed, err := time.Parse(time.RFC3339, *value)
	if err != nil {
		v.fail(path, "must be an RFC 3339 timestamp")
		return nil
	}
	return new(parsed.UTC())
}

func (v *validation) result() error {
	if len(v.errors) == 0 {
		return nil
	}
	return invalidFields(v.errors)
}

func validateAck(req AckRequest) error {
	v := &validation{}
	v.pattern("/consumer", req.Consumer, consumerPattern)
	v.text("/after", req.After, 1, 128)
	return v.result()
}

func validateApplicationStatus(req ApplicationStatusRequest) error {
	v := &validation{}
	if req.UserID != "" {
		v.text("/user_id", req.UserID, 1, 64)
	}
	v.pattern("/job_id", req.JobID, jobIDPattern)
	v.enum("/to", req.To, applicationStates)
	v.text("/actor", req.Actor, 1, 128)
	v.optionalText("/note", req.Note, 0, 1024)
	return v.result()
}

func validateIngest(req IngestRequest) error {
	v := &validation{}
	v.pattern("/source_id", req.SourceID, sourceIDPattern)
	if len(req.Postings) < 1 || len(req.Postings) > 50 {
		v.fail("/postings", "must have between 1 and 50 items")
	}
	for i, p := range req.Postings {
		prefix := fmt.Sprintf("/postings/%d", i)
		v.text(prefix+"/external_id", p.ExternalID, 1, 128)
		v.text(prefix+"/title", p.Title, 1, 512)
		v.optionalPattern(prefix+"/listing_url", p.ListingURL, httpsPattern)
		v.optionalText(prefix+"/listing_url", p.ListingURL, 0, 2048)
		v.optionalPattern(prefix+"/apply_url", p.ApplyURL, httpsPattern)
		v.optionalText(prefix+"/apply_url", p.ApplyURL, 0, 2048)
		v.optionalText(prefix+"/excerpt", p.Excerpt, 0, 1024)
		v.strings(prefix+"/locations", p.Locations, 32, 1, 128)
		v.optionalText(prefix+"/workplace_type", p.WorkplaceType, 0, 32)
		v.optionalEnum(prefix+"/employment_type", p.EmploymentType, employmentTypes)
		v.optionalText(prefix+"/language", p.Language, 0, 32)
		v.instant(prefix+"/published_at", p.PublishedAt)
		v.instant(prefix+"/provider_updated_at", p.ProviderUpdatedAt)
		v.optionalPattern(prefix+"/salary_min", p.SalaryMin, salaryPattern)
		v.optionalText(prefix+"/salary_min", p.SalaryMin, 0, 32)
		v.optionalPattern(prefix+"/salary_max", p.SalaryMax, salaryPattern)
		v.optionalText(prefix+"/salary_max", p.SalaryMax, 0, 32)
		v.optionalPattern(prefix+"/currency", p.Currency, currencyPattern)
		v.optionalEnum(prefix+"/salary_period", p.SalaryPeriod, salaryPeriods)
	}
	return v.result()
}

var httpsPattern = regexp.MustCompile(`^https://`)

func validateCandidates(req SourceCandidatesRequest) error {
	v := &validation{}
	if len(req.Candidates) < 1 || len(req.Candidates) > 25 {
		v.fail("/candidates", "must have between 1 and 25 items")
	}
	for i, c := range req.Candidates {
		prefix := fmt.Sprintf("/candidates/%d", i)
		v.enum(prefix+"/provider", c.Provider, providers)
		v.pattern(prefix+"/token", c.Token, tokenPattern)
		if c.CompanyName != "" {
			v.text(prefix+"/company_name", c.CompanyName, 1, 256)
		}
	}
	return v.result()
}

func validateEnrichment(req EnrichmentRequest) error {
	v := &validation{}
	v.pattern("/job_id", req.JobID, jobIDPattern)
	v.text("/model", req.Model, 1, 128)
	if req.SchemaVersion < 1 {
		v.fail("/schema_version", "must be at least 1")
	}
	f := req.Fields
	empty := f.Title == nil && f.Seniority == nil && f.EmploymentType == nil && f.RemotePolicy == nil &&
		f.RequiredSkills == nil && f.PreferredSkills == nil && f.ExperienceMinYears == nil && f.ExperienceMaxYears == nil &&
		f.Languages == nil && f.Location == nil
	if empty {
		v.fail("/fields", "must set at least one field")
	}
	v.optionalText("/fields/title", f.Title, 1, 512)
	v.optionalEnum("/fields/seniority", f.Seniority, seniorities)
	v.optionalEnum("/fields/employment_type", f.EmploymentType, employmentTypes)
	v.optionalEnum("/fields/remote_policy", f.RemotePolicy, remotePolicies)
	v.strings("/fields/required_skills", f.RequiredSkills, 100, 1, 64)
	v.strings("/fields/preferred_skills", f.PreferredSkills, 100, 1, 64)
	v.strings("/fields/languages", f.Languages, 32, 1, 32)
	v.strings("/fields/location", f.Location, 32, 1, 128)
	if f.ExperienceMinYears != nil && *f.ExperienceMinYears < 0 {
		v.fail("/fields/experience_min_years", "must be non-negative")
	}
	if f.ExperienceMaxYears != nil && *f.ExperienceMaxYears < 0 {
		v.fail("/fields/experience_max_years", "must be non-negative")
	}
	return v.result()
}

func validateRun(req RunRequest) error {
	v := &validation{}
	if req.Reason != "" {
		v.text("/reason", req.Reason, 1, 200)
	}
	return v.result()
}
