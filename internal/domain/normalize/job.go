package normalize

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/univers42/jobRadar42/internal/domain/jobs"
	"github.com/univers42/jobRadar42/internal/domain/sources"
)

func Job(lexicon Lexicon, source sources.Source, posting jobs.Posting, observedAt time.Time) (jobs.Job, error) {
	if err := posting.Validate(); err != nil {
		return jobs.Job{}, fmt.Errorf("normalize posting: %w", err)
	}
	if strings.TrimSpace(source.SourceID) == "" || strings.TrimSpace(source.CompanyID) == "" {
		return jobs.Job{}, errors.New("normalize: missing source or company ID")
	}
	if observedAt.IsZero() {
		return jobs.Job{}, errors.New("normalize: missing observation time")
	}
	langs := lexicon.Languages
	if posting.Language != nil {
		if lang, ok := langs[languageCode(*posting.Language)]; ok {
			langs = map[string]Language{languageCode(*posting.Language): lang}
		}
	}
	j := jobs.Job{
		JobID:             jobs.NewID(source.SourceID, posting.ExternalID),
		ExternalID:        posting.ExternalID,
		SourceID:          source.SourceID,
		CompanyID:         source.CompanyID,
		CompanyName:       source.CompanyName,
		FirstObservedAt:   observedAt,
		LastObservedAt:    observedAt,
		LastUpdatedAt:     observedAt,
		Status:            jobs.Active,
		PublishedAt:       posting.PublishedAt,
		ProviderUpdatedAt: posting.ProviderUpdatedAt,
	}
	j.Title = optionalText(posting.Title)
	j.Location = normalizedLocations(posting.Locations)
	j.Category = optionalText(posting.Department)
	original := posting.ApplyURL
	if original == nil {
		original = posting.ListingURL
	}
	listed := posting.ListingURL
	if listed == nil {
		listed = original
	}
	if original != nil {
		canonical, err := CanonicalURL(*listed)
		if err != nil {
			return jobs.Job{}, fmt.Errorf("normalize application URL: %w", err)
		}
		j.OriginalApplicationURL = original
		j.CanonicalURL = new(canonical)
	}
	title, desc := "", ""
	if j.Title != nil {
		title = *j.Title
	}
	if posting.Description != nil {
		desc = Text(*posting.Description)
		j.Excerpt = new(Excerpt(*posting.Description, DefaultExcerptLimit))
	}
	text := strings.TrimSpace(title + " " + desc)
	sec := buildSections(text, langs)
	j.Seniority = seniority(title, langs)
	j.EmploymentType = employment(posting.EmploymentType, text, langs)
	j.RelocationSupport = posting.RelocationSupport
	if j.RelocationSupport == nil {
		j.RelocationSupport = relocationSupport(text, langs)
	}
	j.RemotePolicy = remotePolicy(posting.Remote, posting.WorkplaceType, text, langs)
	if j.RemotePolicy != nil && *j.RemotePolicy == jobs.Remote && j.Location != nil {
		j.RemoteEligibilityRestrictions = remoteRestrictions(*j.Location, lexicon.Regions)
	}
	j.ExperienceMinYears, j.ExperienceMaxYears = experience(text, langs)
	j.Languages = languages(text, langs, sec)
	j.RequiredSkills, j.PreferredSkills = skills(text, langs, sec)
	locationText := ""
	if j.Location != nil {
		locationText = strings.Join(*j.Location, " ")
	}
	j.Country = countryCode(posting.CountryCode)
	if j.Country == nil {
		j.Country = country(strings.TrimSpace(title + " " + locationText))
	}
	j.Salary = salary(posting.Compensation)
	j.ContentHash = jobs.ContentHash(j)
	return j, nil
}

func languageCode(raw string) string {
	code := strings.ToLower(strings.TrimSpace(raw))
	if i := strings.IndexAny(code, "-_"); i >= 0 {
		code = code[:i]
	}
	switch code {
	case "english":
		return "en"
	case "french", "francais":
		return "fr"
	case "spanish", "espanol":
		return "es"
	}
	return code
}

func countryCode(raw *string) *string {
	if raw == nil {
		return nil
	}
	code := strings.ToUpper(strings.TrimSpace(*raw))
	if code == "" {
		return nil
	}
	return new(code)
}

func optionalText(raw *string) *string {
	if raw == nil {
		return nil
	}
	t := Text(*raw)
	if t == "" {
		return nil
	}
	return new(t)
}

func normalizedLocations(raw *[]string) *[]string {
	if raw == nil {
		return nil
	}
	out := []string{}
	seen := map[string]bool{}
	for _, value := range *raw {
		t := Text(value)
		if t == "" || seen[t] {
			continue
		}
		seen[t] = true
		out = append(out, t)
	}
	return &out
}

func salary(raw json.RawMessage) jobs.Salary {
	var disclosed jobs.Salary
	if len(raw) == 0 || json.Unmarshal(raw, &disclosed) != nil {
		return jobs.Salary{}
	}
	var out jobs.Salary
	if (jobs.Salary{SalaryMin: disclosed.SalaryMin}).Validate() == nil {
		out.SalaryMin = disclosed.SalaryMin
	}
	if (jobs.Salary{SalaryMax: disclosed.SalaryMax}).Validate() == nil {
		out.SalaryMax = disclosed.SalaryMax
	}
	if out.SalaryMin != nil && out.SalaryMax != nil &&
		(jobs.Salary{SalaryMin: out.SalaryMin, SalaryMax: out.SalaryMax}).Validate() != nil {
		out.SalaryMin, out.SalaryMax = nil, nil
	}
	if (jobs.Salary{SalaryPeriod: disclosed.SalaryPeriod}).Validate() == nil {
		out.SalaryPeriod = disclosed.SalaryPeriod
	}
	if disclosed.Currency != nil && strings.TrimSpace(*disclosed.Currency) != "" {
		out.Currency = new(strings.TrimSpace(*disclosed.Currency))
	}
	return out
}
