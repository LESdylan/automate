package events

import (
	"math"
	"reflect"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/univers42/jobRadar42/internal/domain"
	"github.com/univers42/jobRadar42/internal/domain/candidates"
	"github.com/univers42/jobRadar42/internal/domain/jobs"
)

const (
	maxTitle    = 512
	maxURL      = 2048
	maxExcerpt  = 1024
	maxPlaces   = 32
	maxPlace    = 128
	maxIdentity = 64
	maxSkills   = 100
	maxSkill    = 64
	maxEvidence = 512
	maxReasons  = 4096
	maxUnit     = 32
	maxScore    = 100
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

func JobMatchedPayload(match candidates.JobMatch, threshold int, notified bool) (map[string]any, bool) {
	score := int(math.Round(match.Score))
	if match.Rejected || match.UserID == "" || len(match.UserID) > maxIdentity || score < 0 || score > maxScore || threshold < 0 || threshold > maxScore {
		return nil, false
	}
	verdicts := make(map[string]any, len(match.Verdicts))
	for _, name := range []string{"category", "seniority", "employment_type", "geography", "skills", "experience", "languages"} {
		verdict, ok := match.Verdicts[name]
		if !ok {
			return nil, false
		}
		entry := map[string]any{"result": string(verdict.Result), "score": verdict.Score}
		if verdict.Evidence != nil {
			entry["evidence"] = Clip(*verdict.Evidence, maxEvidence)
		}
		verdicts[name] = entry
	}
	return map[string]any{
		"job_id": match.JobID, "score": score, "threshold": threshold, "verdicts": verdicts,
		"matched_skills": clipAll(match.MatchedSkills, maxSkills, maxSkill), "missing_skills": clipAll(match.MissingSkills, maxSkills, maxSkill),
		"explanation": Clip(match.Explanation, maxReasons), "notified": notified,
	}, true
}

func QuotaWarningPayload(quota domain.ResourceQuota, forecast int64, mode string) (map[string]any, bool) {
	if quota.Name == "" || len(quota.Name) > maxIdentity || quota.Unit == "" || len(quota.Unit) > maxUnit || quota.Limit < 1 || quota.Used < 0 {
		return nil, false
	}
	return map[string]any{
		"name": quota.Name, "unit": quota.Unit, "period": quota.Period, "used": quota.Used, "claimed": quota.Claimed,
		"limit": quota.Limit, "cutoff": quota.Cutoff, "utilization": math.Round(10000*float64(quota.Used)/float64(quota.Limit)) / 100,
		"forecast": forecast, "mode": mode,
	}, true
}

func QuotaCriticalPayload(quota domain.ResourceQuota, forecast int64, mode string) (map[string]any, bool) {
	payload, ok := QuotaWarningPayload(quota, forecast, mode)
	if !ok {
		return nil, false
	}
	payload["emergency_pool_remaining"] = max(0, quota.EmergencyCutoff-quota.Claimed)
	return payload, true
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
	return clipAll(*values, maxPlaces, maxPlace)
}

func clipAll(values []string, count, limit int) []string {
	out := []string{}
	for _, v := range values {
		if v != "" && len(out) < count {
			out = append(out, Clip(v, limit))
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
