package greenhouse

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/univers42/jobRadar42/internal/application"
	"github.com/univers42/jobRadar42/internal/domain/jobs"
	"github.com/univers42/jobRadar42/internal/domain/sources"
	"github.com/univers42/jobRadar42/internal/infrastructure/httpfetch"
)

const defaultBaseURL = "https://boards-api.greenhouse.io"

var _ application.Provider = (*Adapter)(nil)

type Adapter struct {
	client  *httpfetch.Client
	baseURL string
}

func New(client *httpfetch.Client, baseURL string) *Adapter {
	if baseURL == "" {
		baseURL = defaultBaseURL
	}
	return &Adapter{client: client, baseURL: strings.TrimRight(baseURL, "/")}
}

func (a *Adapter) boardURL(token string) string {
	return a.baseURL + "/v1/boards/" + token + "/jobs?content=true"
}

func (a *Adapter) Fetch(ctx context.Context, source sources.Source, cache sources.CacheState) ([]jobs.Posting, sources.CacheState, bool, application.FetchStats, error) {
	if err := validate(source); err != nil {
		return nil, cache, false, application.FetchStats{}, err
	}
	requestURL := a.boardURL(source.Token)
	page := cache.Pages[requestURL]
	resp, err := a.client.Get(ctx, httpfetch.Request{
		URL:          requestURL,
		ETag:         value(page.ETag),
		LastModified: value(page.LastModified),
	})
	stats := application.FetchStats{Requests: int64(resp.Attempts), BytesIn: resp.Bytes}
	if err != nil {
		return nil, cache, false, stats, transportError(err)
	}
	if resp.NotModified {
		return nil, cache, true, stats, nil
	}
	postings, err := decode(resp.Body)
	if err != nil {
		return nil, cache, false, stats, &fetchError{kind: "malformed", err: err}
	}
	hash := bodyHash(resp.Body)
	if resp.ETag == "" && resp.LastModified == "" && page.BodyHash != nil && *page.BodyHash == hash {
		return nil, cache, true, stats, nil
	}
	next := sources.CacheState{
		Pages:        map[string]sources.PageCache{requestURL: newPage(resp, hash)},
		SnapshotHash: &hash,
	}
	return postings, next, false, stats, nil
}

func validate(source sources.Source) error {
	if source.Provider != sources.Greenhouse {
		return &fetchError{kind: "forbidden", err: fmt.Errorf("provider %q is not greenhouse", source.Provider)}
	}
	id, err := sources.NewID(source.Provider, source.Token)
	if err != nil {
		return &fetchError{kind: "forbidden", err: fmt.Errorf("source identity: %w", err)}
	}
	if id != source.SourceID {
		return &fetchError{kind: "forbidden", err: fmt.Errorf("source ID %q does not match the token", source.SourceID)}
	}
	return nil
}

type board struct {
	Jobs *[]job `json:"jobs"`
}

type job struct {
	ID          int64   `json:"id"`
	Title       string  `json:"title"`
	UpdatedAt   string  `json:"updated_at"`
	AbsoluteURL string  `json:"absolute_url"`
	Language    string  `json:"language"`
	Location    *named  `json:"location"`
	Content     string  `json:"content"`
	Departments []named `json:"departments"`
	Offices     []named `json:"offices"`
}

type named struct {
	Name string `json:"name"`
}

func decode(body []byte) ([]jobs.Posting, error) {
	var b board
	if err := json.Unmarshal(body, &b); err != nil {
		return nil, fmt.Errorf("decode board: %w", err)
	}
	if b.Jobs == nil {
		return nil, errors.New("board response has no jobs list")
	}
	list := *b.Jobs
	postings := make([]jobs.Posting, 0, len(list))
	seen := make(map[int64]job, len(list))
	for _, j := range list {
		if j.ID <= 0 {
			return nil, fmt.Errorf("job %d has no usable identity", j.ID)
		}
		if prior, ok := seen[j.ID]; ok {
			if !reflect.DeepEqual(prior, j) {
				return nil, fmt.Errorf("conflicting copies of job %d", j.ID)
			}
			continue
		}
		seen[j.ID] = j
		postings = append(postings, toPosting(j))
	}
	return postings, nil
}

func toPosting(j job) jobs.Posting {
	p := jobs.Posting{
		ExternalID:        strconv.FormatInt(j.ID, 10),
		Title:             text(j.Title),
		ListingURL:        text(j.AbsoluteURL),
		ApplyURL:          text(j.AbsoluteURL),
		Language:          text(j.Language),
		ProviderUpdatedAt: timestamp(j.UpdatedAt),
		Description:       description(j),
	}
	if j.Location != nil && j.Location.Name != "" {
		p.Locations = &[]string{j.Location.Name}
	}
	return p
}

func description(j job) *string {
	var parts []string
	if j.Content != "" {
		parts = append(parts, j.Content)
	}
	for _, group := range [][]named{j.Departments, j.Offices} {
		for _, entry := range group {
			if entry.Name != "" {
				parts = append(parts, entry.Name)
			}
		}
	}
	if len(parts) == 0 {
		return nil
	}
	return new(strings.Join(parts, "\n"))
}

func timestamp(raw string) *time.Time {
	if raw == "" {
		return nil
	}
	parsed, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return nil
	}
	return &parsed
}

func text(raw string) *string {
	if raw == "" {
		return nil
	}
	return &raw
}

func value(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func bodyHash(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

func newPage(resp httpfetch.Response, hash string) sources.PageCache {
	var page sources.PageCache
	if resp.ETag != "" {
		page.ETag = &resp.ETag
	}
	if resp.LastModified != "" {
		page.LastModified = &resp.LastModified
	}
	if resp.ETag == "" && resp.LastModified == "" {
		page.BodyHash = &hash
	}
	return page
}

func transportError(err error) error {
	var failure httpfetch.Error
	if !errors.As(err, &failure) {
		return &fetchError{kind: "transient", err: err}
	}
	kind := string(failure.Kind)
	if failure.Kind == httpfetch.Blocked {
		kind = "forbidden"
	}
	classified := &fetchError{kind: kind, err: err}
	if failure.RetryAfter > 0 {
		classified.cooldown = new(time.Now().Add(failure.RetryAfter))
	}
	return classified
}

type fetchError struct {
	kind     string
	cooldown *time.Time
	err      error
}

func (e *fetchError) Error() string {
	return "greenhouse " + e.kind + ": " + e.err.Error()
}

func (e *fetchError) Kind() string { return e.kind }

func (e *fetchError) CooldownUntil() (time.Time, bool) {
	if e.cooldown == nil {
		return time.Time{}, false
	}
	return *e.cooldown, true
}

func (e *fetchError) Unwrap() error { return e.err }
