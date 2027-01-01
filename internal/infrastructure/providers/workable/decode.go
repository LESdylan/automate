package workable

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/LESdylan/automate/internal/domain/jobs"
	"github.com/LESdylan/automate/internal/infrastructure/providers/fetcherr"
)

type board struct {
	Jobs *[]wireJob `json:"jobs"`
}

type wireJob struct {
	Title          *string        `json:"title"`
	Shortcode      *string        `json:"shortcode"`
	EmploymentType *string        `json:"employment_type"`
	Telecommuting  *bool          `json:"telecommuting"`
	Department     *string        `json:"department"`
	URL            *string        `json:"url"`
	ApplicationURL *string        `json:"application_url"`
	PublishedOn    *string        `json:"published_on"`
	Country        *string        `json:"country"`
	City           *string        `json:"city"`
	State          *string        `json:"state"`
	Description    *string        `json:"description"`
	Locations      []wireLocation `json:"locations"`
}

type wireLocation struct {
	Country     *string `json:"country"`
	CountryCode *string `json:"countryCode"`
	City        *string `json:"city"`
	Region      *string `json:"region"`
	Hidden      bool    `json:"hidden"`
}

func decode(body []byte) ([]jobs.Posting, error) {
	var payload board
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fetcherr.Malformed("workable", fmt.Errorf("decode board: %w", err))
	}
	if payload.Jobs == nil {
		return nil, fetcherr.Malformed("workable", errors.New("board carries no jobs array"))
	}
	postings := make([]jobs.Posting, 0, len(*payload.Jobs))
	seen := make(map[string]int, len(*payload.Jobs))
	for _, raw := range *payload.Jobs {
		posting, ok := project(raw)
		if !ok {
			continue
		}
		if at, exists := seen[posting.ExternalID]; exists {
			if !reflect.DeepEqual(postings[at], posting) {
				return nil, fetcherr.Malformed("workable", fmt.Errorf("conflicting postings for external ID %q", posting.ExternalID))
			}
			continue
		}
		seen[posting.ExternalID] = len(postings)
		postings = append(postings, posting)
	}
	return postings, nil
}

func project(raw wireJob) (jobs.Posting, bool) {
	shortcode := trimmed(raw.Shortcode)
	title := trimmed(raw.Title)
	if shortcode == "" || title == "" {
		return jobs.Posting{}, false
	}
	locs, countryCode := extractLocations(raw)
	return jobs.Posting{
		ExternalID:     shortcode,
		Title:          new(title),
		ListingURL:     optionalText(raw.URL),
		ApplyURL:       optionalText(raw.ApplicationURL),
		Description:    optionalText(raw.Description),
		Locations:      locs,
		Remote:         raw.Telecommuting,
		EmploymentType: optionalText(raw.EmploymentType),
		Department:     optionalText(raw.Department),
		CountryCode:    countryCode,
		PublishedAt:    publication(raw.PublishedOn),
	}, true
}

func extractLocations(raw wireJob) (*[]string, *string) {
	var out []string
	seen := make(map[string]bool)
	codes := make(map[string]bool)
	for _, loc := range raw.Locations {
		if loc.Hidden {
			continue
		}
		if label := joinParts(loc.City, loc.Region, loc.Country); label != "" && !seen[label] {
			seen[label] = true
			out = append(out, label)
		}
		if code := strings.ToUpper(trimmed(loc.CountryCode)); code != "" {
			codes[code] = true
		}
	}
	if len(out) == 0 {
		if label := joinParts(raw.City, raw.State, raw.Country); label != "" {
			out = append(out, label)
		}
	}
	var locs *[]string
	if len(out) > 0 {
		locs = &out
	}
	var countryCode *string
	if len(codes) == 1 {
		for code := range codes {
			countryCode = new(code)
		}
	}
	return locs, countryCode
}

func joinParts(parts ...*string) string {
	var nonEmpty []string
	for _, part := range parts {
		if s := trimmed(part); s != "" {
			nonEmpty = append(nonEmpty, s)
		}
	}
	return strings.Join(nonEmpty, ", ")
}

func publication(raw *string) *time.Time {
	text := trimmed(raw)
	if text == "" {
		return nil
	}
	parsed, err := time.Parse("2006-01-02", text)
	if err != nil {
		return nil
	}
	t := parsed.UTC()
	return &t
}

func trimmed(raw *string) string {
	if raw == nil {
		return ""
	}
	return strings.TrimSpace(*raw)
}

func optionalText(raw *string) *string {
	if s := trimmed(raw); s != "" {
		return new(s)
	}
	return nil
}
