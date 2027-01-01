package ashby

import (
	"context"
	"fmt"
	"strings"

	"github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/domain/jobs"
	"github.com/LESdylan/automate/internal/domain/sources"
	"github.com/LESdylan/automate/internal/infrastructure/httpfetch"
	"github.com/LESdylan/automate/internal/infrastructure/providers/fetcherr"
	"github.com/LESdylan/automate/internal/infrastructure/providers/pagecache"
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
		ETag:         pagecache.HeaderValue(page.ETag),
		LastModified: pagecache.HeaderValue(page.LastModified),
	})
	stats = application.FetchStats{Requests: int64(response.Attempts), BytesIn: response.Bytes, BytesOut: response.Sent}
	if err != nil {
		return nil, cache, false, stats, fetcherr.Classify("ashby", err)
	}
	if response.NotModified || pagecache.Unchanged(page, response) {
		return nil, cache, true, stats, nil
	}
	postings, err = decode(response.Body)
	if err != nil {
		return nil, cache, false, stats, err
	}
	return postings, pagecache.Next(cache, requestURL, response), false, stats, nil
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
