package himalayas

import (
	"net/url"
	"strings"
	"time"

	"github.com/LESdylan/automate/internal/domain/jobs"
)

const (
	maxRestrictions = 10
	listingPrefix   = "https://himalayas.app/companies/"
)

type wireJob struct {
	Title                string   `json:"title"`
	CompanyName          string   `json:"companyName"`
	CompanySlug          string   `json:"companySlug"`
	EmploymentType       string   `json:"employmentType"`
	LocationRestrictions []string `json:"locationRestrictions"`
	Description          string   `json:"description"`
	PubDate              int64    `json:"pubDate"`
	ApplicationLink      string   `json:"applicationLink"`
	GUID                 string   `json:"guid"`
}

func project(raw wireJob, country string) (jobs.Posting, bool) {
	externalID, ok := extractExternalID(raw.GUID)
	if !ok {
		return jobs.Posting{}, false
	}
	if !isHTTPS(raw.ApplicationLink) {
		return jobs.Posting{}, false
	}
	title := strings.TrimSpace(raw.Title)
	if title == "" {
		return jobs.Posting{}, false
	}
	return jobs.Posting{
		ExternalID:     externalID,
		Title:          new(title),
		ListingURL:     new(raw.GUID),
		ApplyURL:       new(raw.ApplicationLink),
		Description:    optionalText(raw.Description),
		Company:        optionalTrimmed(raw.CompanyName),
		CompanySlug:    optionalTrimmed(raw.CompanySlug),
		Locations:      extractLocations(raw.LocationRestrictions, country),
		Remote:         new(true),
		EmploymentType: optionalTrimmed(raw.EmploymentType),
		PublishedAt:    publishedAt(raw.PubDate),
	}, true
}

func extractExternalID(guid string) (string, bool) {
	rest, ok := strings.CutPrefix(guid, listingPrefix)
	parts := strings.Split(rest, "/")
	if !ok || len(parts) != 3 || parts[0] == "" || parts[1] != "jobs" || parts[2] == "" {
		return "", false
	}
	return parts[0] + "/" + parts[2], true
}

func isHTTPS(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && strings.EqualFold(u.Scheme, "https") && u.Hostname() != ""
}

func extractLocations(restrictions []string, country string) *[]string {
	if len(restrictions) == 0 {
		return nil
	}
	if len(restrictions) > maxRestrictions {
		if country == "" {
			return nil
		}
		out := []string{country}
		return &out
	}
	out := make([]string, 0, len(restrictions))
	for _, r := range restrictions {
		if trimmed := strings.TrimSpace(r); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return &out
}

func publishedAt(unixSeconds int64) *time.Time {
	if unixSeconds <= 0 {
		return nil
	}
	return new(time.Unix(unixSeconds, 0).UTC())
}

func optionalText(raw string) *string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	return new(raw)
}

func optionalTrimmed(raw string) *string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	return new(trimmed)
}
