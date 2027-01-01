package ashby

import (
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/LESdylan/automate/internal/domain/jobs"
	"github.com/LESdylan/automate/internal/infrastructure/providers/fetcherr"
	"github.com/LESdylan/automate/internal/infrastructure/providers/snapshot"
)

type wireJob struct {
	ID                 *string         `json:"id"`
	Title              *string         `json:"title"`
	JobURL             *string         `json:"jobUrl"`
	ApplyURL           *string         `json:"applyUrl"`
	Location           *string         `json:"location"`
	SecondaryLocations []wireLocation  `json:"secondaryLocations"`
	Department         *string         `json:"department"`
	Team               *string         `json:"team"`
	IsListed           *bool           `json:"isListed"`
	IsRemote           *bool           `json:"isRemote"`
	WorkplaceType      *string         `json:"workplaceType"`
	EmploymentType     *string         `json:"employmentType"`
	DescriptionPlain   *string         `json:"descriptionPlain"`
	PublishedAt        json.RawMessage `json:"publishedAt"`
	Compensation       json.RawMessage `json:"compensation"`
}

type wireLocation struct {
	Location *string `json:"location"`
}

type wireCompensation struct {
	SummaryComponents []wireComponent `json:"summaryComponents"`
}

type wireComponent struct {
	CompensationType string       `json:"compensationType"`
	CurrencyCode     string       `json:"currencyCode"`
	Interval         string       `json:"interval"`
	MinValue         *json.Number `json:"minValue"`
	MaxValue         *json.Number `json:"maxValue"`
}

func decode(body []byte) ([]jobs.Posting, error) {
	return snapshot.DecodeBoard("ashby", body, func(raw wireJob) (jobs.Posting, bool, error) {
		if raw.IsListed != nil && !*raw.IsListed {
			return jobs.Posting{}, false, nil
		}
		posting, err := project(raw)
		if err != nil {
			return jobs.Posting{}, false, err
		}
		return posting, true, nil
	})
}

func project(raw wireJob) (jobs.Posting, error) {
	id := externalID(raw)
	if id == "" {
		return jobs.Posting{}, fetcherr.Malformed("ashby", errors.New("job carries neither a usable id nor a jobUrl path segment"))
	}
	posting := jobs.Posting{
		ExternalID:     id,
		Title:          raw.Title,
		ListingURL:     raw.JobURL,
		ApplyURL:       raw.ApplyURL,
		Description:    raw.DescriptionPlain,
		Remote:         raw.IsRemote,
		Listed:         raw.IsListed,
		WorkplaceType:  raw.WorkplaceType,
		EmploymentType: raw.EmploymentType,
		Department:     department(raw),
		Locations:      locations(raw),
		PublishedAt:    publication(raw.PublishedAt),
		Compensation:   compensation(raw.Compensation),
	}
	return posting, nil
}

func department(raw wireJob) *string {
	if raw.Department != nil && strings.TrimSpace(*raw.Department) != "" {
		return raw.Department
	}
	if raw.Team != nil && strings.TrimSpace(*raw.Team) != "" {
		return raw.Team
	}
	return nil
}

func locations(raw wireJob) *[]string {
	var out []string
	if raw.Location != nil && strings.TrimSpace(*raw.Location) != "" {
		out = append(out, *raw.Location)
	}
	for _, secondary := range raw.SecondaryLocations {
		if secondary.Location != nil && strings.TrimSpace(*secondary.Location) != "" {
			out = append(out, *secondary.Location)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return &out
}

func externalID(raw wireJob) string {
	if raw.ID != nil && strings.TrimSpace(*raw.ID) != "" {
		return *raw.ID
	}
	if raw.JobURL == nil {
		return ""
	}
	parsed, err := url.Parse(*raw.JobURL)
	if err != nil {
		return ""
	}
	segments := strings.Split(strings.Trim(parsed.Path, "/"), "/")
	return segments[len(segments)-1]
}

func publication(raw json.RawMessage) *time.Time {
	var text string
	if len(raw) == 0 || json.Unmarshal(raw, &text) != nil {
		return nil
	}
	parsed, err := time.Parse(time.RFC3339, text)
	if err != nil {
		return nil
	}
	return &parsed
}

func compensation(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var payload wireCompensation
	if json.Unmarshal(raw, &payload) != nil {
		return nil
	}
	for _, component := range payload.SummaryComponents {
		if encoded, ok := disclosedSalary(component); ok {
			return encoded
		}
	}
	return nil
}

func disclosedSalary(component wireComponent) (json.RawMessage, bool) {
	if component.CompensationType != "Salary" || strings.TrimSpace(component.CurrencyCode) == "" {
		return nil, false
	}
	if component.MinValue == nil && component.MaxValue == nil {
		return nil, false
	}
	var disclosed jobs.Salary
	if component.MinValue != nil {
		disclosed.SalaryMin = number(component.MinValue)
	}
	if component.MaxValue != nil {
		disclosed.SalaryMax = number(component.MaxValue)
	}
	disclosed.Currency = new(strings.TrimSpace(component.CurrencyCode))
	if component.Interval == "1 YEAR" {
		disclosed.SalaryPeriod = new(jobs.Yearly)
	}
	encoded, err := json.Marshal(disclosed)
	if err != nil {
		return nil, false
	}
	return encoded, true
}

func number(value *json.Number) *string {
	text := strings.TrimSpace(value.String())
	if text == "" {
		return nil
	}
	return new(text)
}
