package ashby

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"strings"

	"github.com/univers42/jobRadar42/internal/application"
	"github.com/univers42/jobRadar42/internal/domain/jobs"
	"github.com/univers42/jobRadar42/internal/domain/sources"
	"github.com/univers42/jobRadar42/internal/infrastructure/httpfetch"
	"github.com/univers42/jobRadar42/internal/infrastructure/providers/fetcherr"
)

const defaultBaseURL = "https://api.ashbyhq.com"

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

func (a *Adapter) Fetch(ctx context.Context, source sources.Source, cache sources.CacheState) (postings []jobs.Posting, next sources.CacheState, notModified bool, stats application.FetchStats, err error) {
	if err := validateSource(source); err != nil {
		return nil, cache, false, application.FetchStats{}, err
	}
	requestURL := a.baseURL + "/posting-api/job-board/" + source.Token + "?includeCompensation=true"
	page := cache.Pages[requestURL]
	response, err := a.client.Get(ctx, httpfetch.Request{
		URL:          requestURL,
		ETag:         value(page.ETag),
		LastModified: value(page.LastModified),
	})
	stats = application.FetchStats{Requests: int64(response.Attempts), BytesIn: response.Bytes, BytesOut: response.Sent}
	if err != nil {
		return nil, cache, false, stats, fetcherr.Classify("ashby", err)
	}
	if response.NotModified || unchanged(page, response) {
		return nil, cache, true, stats, nil
	}
	postings, err = decode(response.Body)
	if err != nil {
		return nil, cache, false, stats, err
	}
	return postings, nextCache(cache, requestURL, response), false, stats, nil
}

func validateSource(source sources.Source) error {
	if source.Provider != sources.Ashby {
		return forbidden(fmt.Errorf("provider %q is not ashby", source.Provider))
	}
	id, err := sources.NewID(sources.Ashby, source.Token)
	if err != nil {
		return forbidden(fmt.Errorf("board token: %w", err))
	}
	if id != source.SourceID {
		return forbidden(fmt.Errorf("source ID %q does not match %q", source.SourceID, id))
	}
	return nil
}

func unchanged(page sources.PageCache, response httpfetch.Response) bool {
	if response.ETag != "" || response.LastModified != "" {
		return false
	}
	return page.BodyHash != nil && *page.BodyHash == bodyHash(response.Body)
}

func nextCache(cache sources.CacheState, requestURL string, response httpfetch.Response) sources.CacheState {
	hash := bodyHash(response.Body)
	page := sources.PageCache{ETag: optional(response.ETag), LastModified: optional(response.LastModified)}
	if page.ETag == nil && page.LastModified == nil {
		page.BodyHash = new(hash)
	}
	pages := make(map[string]sources.PageCache, len(cache.Pages)+1)
	maps.Copy(pages, cache.Pages)
	pages[requestURL] = page
	return sources.CacheState{Pages: pages, SnapshotHash: new(hash)}
}

func bodyHash(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

func value(pointer *string) string {
	if pointer == nil {
		return ""
	}
	return *pointer
}

func optional(text string) *string {
	if text == "" {
		return nil
	}
	return &text
}
