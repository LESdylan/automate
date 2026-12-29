package events

import (
	"reflect"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/univers42/jobRadar42/internal/domain/jobs"
)

const (
	maxTitle    = 512
	maxURL      = 2048
	maxExcerpt  = 1024
	maxPlaces   = 32
	maxPlace    = 128
	maxIdentity = 64
)

func Clip(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(value[cut]) {
		cut--
	}
	return value[:cut]
}

func JobDiscoveredPayload(job jobs.Job, sourceID string) (map[string]any, bool) {
	if job.Title == nil || strings.TrimSpace(*job.Title) == "" || job.CanonicalURL == nil || *job.CanonicalURL == "" || len(*job.CanonicalURL) > maxURL {
		return nil, false
	}
	return map[string]any{
		"job_id": job.JobID, "source_id": sourceID, "company_id": Clip(job.CompanyID, maxIdentity),
		"title": Clip(*job.Title, maxTitle), "location": places(job.Location),
		"remote_policy": job.RemotePolicy, "employment_type": job.EmploymentType,
		"canonical_url": *job.CanonicalURL, "content_hash": job.ContentHash, "excerpt": excerpt(job.Excerpt),
		"published_at": optionalInstant(job.PublishedAt), "published_at_verified": job.PublishedAt != nil,
		"first_observed_at": instant(job.FirstObservedAt),
	}, true
}

func JobUpdatedPayload(previous, job jobs.Job, sourceID string) (map[string]any, bool) {
	changed := changedFields(previous, job)
	if len(changed) == 0 || previous.ContentHash == "" {
		return nil, false
	}
	return map[string]any{
		"job_id": job.JobID, "source_id": sourceID, "changed_fields": changed,
		"content_hash": job.ContentHash, "previous_content_hash": previous.ContentHash,
		"excerpt": excerpt(job.Excerpt), "last_observed_at": instant(job.LastObservedAt),
	}, true
}

func JobExpiredPayload(job jobs.Job, sourceID, reason string) (map[string]any, bool) {
	if job.ExpiredAt == nil {
		return nil, false
	}
	return map[string]any{
		"job_id": job.JobID, "source_id": sourceID, "reason": reason,
		"last_observed_at": instant(job.LastObservedAt), "expired_at": instant(*job.ExpiredAt),
	}, true
}

func changedFields(a, b jobs.Job) []string {
	var out []string
	for _, field := range []struct {
		name     string
		old, new any
	}{
		{"title", a.Title, b.Title},
		{"excerpt", a.Excerpt, b.Excerpt},
		{"category", a.Category, b.Category},
		{"country", a.Country, b.Country},
		{"location", a.Location, b.Location},
		{"required_skills", a.RequiredSkills, b.RequiredSkills},
		{"preferred_skills", a.PreferredSkills, b.PreferredSkills},
		{"languages", a.Languages, b.Languages},
		{"remote_eligibility_restrictions", a.RemoteEligibilityRestrictions, b.RemoteEligibilityRestrictions},
		{"experience_min_years", a.ExperienceMinYears, b.ExperienceMinYears},
		{"experience_max_years", a.ExperienceMaxYears, b.ExperienceMaxYears},
		{"original_application_url", a.OriginalApplicationURL, b.OriginalApplicationURL},
		{"canonical_url", a.CanonicalURL, b.CanonicalURL},
		{"salary_min", a.SalaryMin, b.SalaryMin},
		{"salary_max", a.SalaryMax, b.SalaryMax},
		{"salary_currency", a.Currency, b.Currency},
		{"salary_period", a.SalaryPeriod, b.SalaryPeriod},
		{"seniority", a.Seniority, b.Seniority},
		{"employment_type", a.EmploymentType, b.EmploymentType},
		{"remote_policy", a.RemotePolicy, b.RemotePolicy},
		{"relocation_support", a.RelocationSupport, b.RelocationSupport},
		{"status", a.Status, b.Status},
	} {
		if !reflect.DeepEqual(field.old, field.new) {
			out = append(out, field.name)
		}
	}
	return out
}

func places(values *[]string) []string {
	if values == nil {
		return nil
	}
	out := []string{}
	for _, v := range *values {
		if v != "" && len(out) < maxPlaces {
			out = append(out, Clip(v, maxPlace))
		}
	}
	return out
}

func excerpt(value *string) any {
	if value == nil {
		return nil
	}
	return Clip(*value, maxExcerpt)
}

func instant(at time.Time) string {
	return at.UTC().Format(time.RFC3339Nano)
}

func optionalInstant(at *time.Time) any {
	if at == nil {
		return nil
	}
	return instant(*at)
}
