package lever

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	app "github.com/univers42/jobRadar42/internal/application"
	"github.com/univers42/jobRadar42/internal/domain/jobs"
	"github.com/univers42/jobRadar42/internal/domain/sources"
	"github.com/univers42/jobRadar42/internal/infrastructure/httpfetch"
	"github.com/univers42/jobRadar42/internal/infrastructure/providers/fetcherr"
)

const (
	productionBase = "https://api.lever.co"
	euBase         = "https://api.eu.lever.co"
	euHost         = "api.eu.lever.co"
	pageLimit      = 100
	maxPages       = 10
)

type Adapter struct {
	client  *httpfetch.Client
	baseURL string
}

var _ app.Provider = (*Adapter)(nil)

func New(client *httpfetch.Client, baseURL string) *Adapter {
	return &Adapter{client: client, baseURL: strings.TrimRight(baseURL, "/")}
}

func (a *Adapter) Fetch(ctx context.Context, source sources.Source, cache sources.CacheState) ([]jobs.Posting, sources.CacheState, bool, app.FetchStats, error) {
	var stats app.FetchStats
	if err := ctx.Err(); err != nil {
		return nil, cache, false, stats, fmt.Errorf("lever: %w", err)
	}
	if err := validateSource(source); err != nil {
		return nil, cache, false, stats, err
	}
	base := a.baseURL
	if base == "" {
		base = productionBase
		if strings.EqualFold(strings.TrimSpace(source.Host), euHost) {
			base = euBase
		}
	}
	fail := func(err error) ([]jobs.Posting, sources.CacheState, bool, app.FetchStats, error) {
		return nil, cache, false, stats, err
	}
	get := func(raw string, cached sources.PageCache, conditional bool) (httpfetch.Response, error) {
		req := httpfetch.Request{URL: raw}
		if conditional {
			if cached.ETag != nil {
				req.ETag = *cached.ETag
			}
			if cached.LastModified != nil {
				req.LastModified = *cached.LastModified
			}
		}
		resp, err := a.client.Get(ctx, req)
		stats.Requests += int64(resp.Attempts)
		stats.BytesIn += resp.Bytes
		stats.BytesOut += resp.Sent
		if err != nil {
			return httpfetch.Response{}, fmt.Errorf("lever: get %s: %w", raw, fetcherr.Classify("lever", err))
		}
		return resp, nil
	}
	urlFor := func(skip int) string {
		return fmt.Sprintf("%s/v0/postings/%s?mode=json&skip=%d&limit=%d", base, source.Token, skip, pageLimit)
	}

	firstURL := urlFor(0)
	resp, err := get(firstURL, cache.Pages[firstURL], true)
	if err != nil {
		return fail(err)
	}
	if pageUnchanged(resp, cache.Pages[firstURL]) && completeBaseline(cache) {
		unchanged, err := boardUnchanged(cache, firstURL, base, source.Token, get)
		if err != nil {
			return fail(err)
		}
		if unchanged {
			return nil, cache, true, stats, nil
		}
	}
	if resp.NotModified {
		resp, err = get(firstURL, sources.PageCache{}, false)
		if err != nil {
			return fail(err)
		}
	}

	postings := []jobs.Posting{}
	seen := make(map[string]jobs.Posting)
	pages := make(map[string]sources.PageCache)
	var bodies [][]byte
	raw := firstURL
	skip := 0
	complete := false
	for page := range maxPages {
		items, err := decodePage(resp.Body)
		if err != nil {
			return fail(fmt.Errorf("lever: page %d: %w", page, fetcherr.Malformed("lever", err)))
		}
		added := 0
		for _, item := range items {
			posting, err := item.posting()
			if err != nil {
				return fail(fmt.Errorf("lever: page %d: %w", page, fetcherr.Malformed("lever", err)))
			}
			if previous, ok := seen[posting.ExternalID]; ok {
				if reflect.DeepEqual(previous, posting) {
					continue
				}
				return fail(fmt.Errorf("lever: page %d: %w", page, fetcherr.Malformed("lever", fmt.Errorf("conflicting postings for id %q", posting.ExternalID))))
			}
			seen[posting.ExternalID] = posting
			postings = append(postings, posting)
			added++
		}
		if len(items) > 0 && added == 0 {
			return fail(fmt.Errorf("lever: page %d: %w", page, fetcherr.Malformed("lever", errors.New("repeated page without new postings"))))
		}
		pages[raw] = pageCache(resp)
		bodies = append(bodies, resp.Body)
		if len(items) < pageLimit {
			complete = true
			break
		}
		if page+1 >= maxPages {
			break
		}
		skip += len(items)
		raw = urlFor(skip)
		resp, err = get(raw, cache.Pages[raw], true)
		if err != nil {
			return fail(err)
		}
		if resp.NotModified {
			resp, err = get(raw, sources.PageCache{}, false)
			if err != nil {
				return fail(err)
			}
		}
	}
	if !complete {
		return fail(&fetcherr.Error{
			Provider: "lever",
			Kind:     httpfetch.TooLarge,
			Err:      fmt.Errorf("board did not finish within %d pages of %d postings", maxPages, pageLimit),
		})
	}
	hash := snapshotHash(bodies)
	next := sources.CacheState{Pages: pages, SnapshotHash: &hash}
	return postings, next, false, stats, nil
}

func validateSource(source sources.Source) error {
	if source.Provider != sources.Lever {
		return forbidden(fmt.Errorf("provider %q is not lever", source.Provider))
	}
	id, err := sources.NewID(sources.Lever, source.Token)
	if err != nil {
		return forbidden(err)
	}
	if source.SourceID != id {
		return forbidden(fmt.Errorf("source ID %q does not match %q", source.SourceID, id))
	}
	return nil
}

func forbidden(err error) *fetcherr.Error {
	return &fetcherr.Error{Provider: "lever", Kind: httpfetch.Forbidden, Err: err}
}

func boardUnchanged(cache sources.CacheState, firstURL, base, token string, get func(string, sources.PageCache, bool) (httpfetch.Response, error)) (bool, error) {
	prefix := base + "/v0/postings/" + token + "?"
	type pageKey struct {
		skip int
		raw  string
	}
	var keys []pageKey
	for raw := range cache.Pages {
		if raw == firstURL || !strings.HasPrefix(raw, prefix) {
			continue
		}
		parsed, err := url.Parse(raw)
		if err != nil {
			continue
		}
		skip, err := strconv.Atoi(parsed.Query().Get("skip"))
		if err != nil || skip < 0 {
			continue
		}
		keys = append(keys, pageKey{skip: skip, raw: raw})
	}
	slices.SortFunc(keys, func(a, b pageKey) int { return a.skip - b.skip })
	for _, key := range keys {
		resp, err := get(key.raw, cache.Pages[key.raw], true)
		if err != nil {
			return false, err
		}
		if !pageUnchanged(resp, cache.Pages[key.raw]) {
			return false, nil
		}
	}
	return true, nil
}

func pageUnchanged(resp httpfetch.Response, cached sources.PageCache) bool {
	if resp.NotModified {
		return true
	}
	return resp.ETag == "" && resp.LastModified == "" &&
		cached.BodyHash != nil && *cached.BodyHash == bodyHash(resp.Body)
}

func completeBaseline(cache sources.CacheState) bool {
	return cache.SnapshotHash != nil && len(cache.Pages) > 0
}

type wirePosting struct {
	ID               string          `json:"id"`
	Text             string          `json:"text"`
	HostedURL        string          `json:"hostedUrl"`
	ApplyURL         string          `json:"applyUrl"`
	WorkplaceType    string          `json:"workplaceType"`
	DescriptionPlain string          `json:"descriptionPlain"`
	AdditionalPlain  string          `json:"additionalPlain"`
	Lists            []wireList      `json:"lists"`
	Categories       wireCategories  `json:"categories"`
	Country          string          `json:"country"`
	SalaryRange      *wireSalary     `json:"salaryRange"`
	CreatedAt        json.RawMessage `json:"createdAt"`
}

type wireList struct {
	Text    string `json:"text"`
	Content string `json:"content"`
}

type wireCategories struct {
	AllLocations []string `json:"allLocations"`
	Location     string   `json:"location"`
	Commitment   string   `json:"commitment"`
	Department   string   `json:"department"`
	Team         string   `json:"team"`
}

type wireSalary struct {
	Currency string       `json:"currency"`
	Interval string       `json:"interval"`
	Min      *json.Number `json:"min"`
	Max      *json.Number `json:"max"`
}

func decodePage(body []byte) ([]wirePosting, error) {
	var items []wirePosting
	if err := json.Unmarshal(body, &items); err != nil {
		return nil, fmt.Errorf("decode postings: %w", err)
	}
	if items == nil {
		return nil, errors.New("decode postings: expected an array")
	}
	return items, nil
}

func (w wirePosting) posting() (jobs.Posting, error) {
	if strings.TrimSpace(w.ID) == "" {
		return jobs.Posting{}, errors.New("posting has no usable id")
	}
	posting := jobs.Posting{
		ExternalID:     w.ID,
		Title:          textPtr(w.Text),
		ListingURL:     textPtr(w.HostedURL),
		ApplyURL:       textPtr(w.ApplyURL),
		Description:    w.description(),
		Locations:      w.locations(),
		WorkplaceType:  workplacePtr(w.WorkplaceType),
		EmploymentType: textPtr(w.Categories.Commitment),
		Department:     departmentPtr(w.Categories),
		CountryCode:    textPtr(w.Country),
		Compensation:   w.salary(),
	}
	if ms, ok := epochMillis(w.CreatedAt); ok {
		published := time.UnixMilli(ms).UTC()
		posting.PublishedAt = &published
	}
	return posting, nil
}

func (w wirePosting) description() *string {
	parts := []string{w.DescriptionPlain}
	for _, list := range w.Lists {
		parts = append(parts, list.Text, list.Content)
	}
	parts = append(parts, w.AdditionalPlain)
	var kept []string
	for _, part := range parts {
		if strings.TrimSpace(part) != "" {
			kept = append(kept, part)
		}
	}
	if len(kept) == 0 {
		return nil
	}
	return new(strings.Join(kept, "\n\n"))
}

func (w wirePosting) locations() *[]string {
	if len(w.Categories.AllLocations) > 0 {
		return new(slices.Clone(w.Categories.AllLocations))
	}
	if location := textPtr(w.Categories.Location); location != nil {
		return new([]string{*location})
	}
	return nil
}

func (w wirePosting) salary() json.RawMessage {
	if w.SalaryRange == nil {
		return nil
	}
	var disclosed jobs.Salary
	if w.SalaryRange.Min != nil {
		disclosed.SalaryMin = textPtr(w.SalaryRange.Min.String())
	}
	if w.SalaryRange.Max != nil {
		disclosed.SalaryMax = textPtr(w.SalaryRange.Max.String())
	}
	disclosed.Currency = textPtr(w.SalaryRange.Currency)
	if w.SalaryRange.Interval == "per-year-salary" {
		disclosed.SalaryPeriod = new(jobs.Yearly)
	}
	if disclosed == (jobs.Salary{}) {
		return nil
	}
	raw, err := json.Marshal(disclosed)
	if err != nil {
		return nil
	}
	return raw
}

func workplacePtr(value string) *string {
	if strings.EqualFold(strings.TrimSpace(value), "unspecified") {
		return nil
	}
	return textPtr(value)
}

func departmentPtr(categories wireCategories) *string {
	if department := textPtr(categories.Department); department != nil {
		return department
	}
	return textPtr(categories.Team)
}

func textPtr(value string) *string {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	return &value
}

func epochMillis(raw json.RawMessage) (int64, bool) {
	ms, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
	if err != nil {
		return 0, false
	}
	return ms, true
}

func pageCache(resp httpfetch.Response) sources.PageCache {
	var cached sources.PageCache
	if resp.ETag != "" {
		cached.ETag = &resp.ETag
	}
	if resp.LastModified != "" {
		cached.LastModified = &resp.LastModified
	}
	if cached.ETag == nil && cached.LastModified == nil {
		hash := bodyHash(resp.Body)
		cached.BodyHash = &hash
	}
	return cached
}

func bodyHash(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

func snapshotHash(bodies [][]byte) string {
	hash := sha256.New()
	for _, body := range bodies {
		_, _ = hash.Write(body)
	}
	return hex.EncodeToString(hash.Sum(nil))
}
