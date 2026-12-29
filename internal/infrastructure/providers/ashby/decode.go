package ashby

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"strings"
	"time"

	"github.com/univers42/jobRadar42/internal/domain/jobs"
	"github.com/univers42/jobRadar42/internal/infrastructure/providers/fetcherr"
)

type board struct {
	Jobs *[]wireJob `json:"jobs"`
}

type wireJob struct {
	ID               *string         `json:"id"`
	Title            *string         `json:"title"`
	JobURL           *string         `json:"jobUrl"`
	ApplyURL         *string         `json:"applyUrl"`
	Location         *string         `json:"location"`
	IsListed         *bool           `json:"isListed"`
	IsRemote         *bool           `json:"isRemote"`
	WorkplaceType    *string         `json:"workplaceType"`
	EmploymentType   *string         `json:"employmentType"`
	DescriptionPlain *string         `json:"descriptionPlain"`
	PublishedAt      json.RawMessage `json:"publishedAt"`
	Compensation     json.RawMessage `json:"compensation"`
}

func decode(body []byte) ([]jobs.Posting, error) {
	var payload board
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fetcherr.Malformed("ashby", fmt.Errorf("decode board: %w", err))
	}
	if payload.Jobs == nil {
		return nil, fetcherr.Malformed("ashby", errors.New("board carries no jobs array"))
	}
	postings := make([]jobs.Posting, 0, len(*payload.Jobs))
	seen := make(map[string]int, len(*payload.Jobs))
	for _, raw := range *payload.Jobs {
		if raw.IsListed != nil && !*raw.IsListed {
			continue
		}
		posting, err := project(raw)
		if err != nil {
			return nil, err
		}
		if at, ok := seen[posting.ExternalID]; ok {
			if !reflect.DeepEqual(postings[at], posting) {
				return nil, fetcherr.Malformed("ashby", fmt.Errorf("conflicting postings for external ID %q", posting.ExternalID))
			}
			continue
		}
		seen[posting.ExternalID] = len(postings)
		postings = append(postings, posting)
	}
	return postings, nil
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
		PublishedAt:    publication(raw.PublishedAt),
		Compensation:   compensation(raw.Compensation),
	}
	if raw.Location != nil && strings.TrimSpace(*raw.Location) != "" {
		posting.Locations = &[]string{*raw.Location}
	}
	return posting, nil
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
	return raw
}
