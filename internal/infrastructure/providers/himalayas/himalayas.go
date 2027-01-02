package himalayas

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/domain/jobs"
	"github.com/LESdylan/automate/internal/domain/sources"
	"github.com/LESdylan/automate/internal/infrastructure/httpfetch"
	"github.com/LESdylan/automate/internal/infrastructure/providers/fetcherr"
	"github.com/LESdylan/automate/internal/infrastructure/providers/snapshot"
)

const (
	defaultBaseURL = "https://himalayas.app"
	maxRequests    = 8
)

type Keys struct {
	Titles    []string
	Countries []string
	Levels    []jobs.Seniority
}

type Adapter struct {
	client  *httpfetch.Client
	baseURL string
	keys    func(context.Context) (Keys, error)
}

func New(client *httpfetch.Client, baseURL string, keys func(context.Context) (Keys, error)) *Adapter {
	return &Adapter{
		client:  client,
		baseURL: strings.TrimRight(cmp.Or(baseURL, defaultBaseURL), "/"),
		keys:    keys,
	}
}

func (a *Adapter) BaseURL() string { return a.baseURL }

func (a *Adapter) Fetch(ctx context.Context, source sources.Source, cache sources.CacheState) (postings []jobs.Posting, next sources.CacheState, notModified bool, stats application.FetchStats, err error) {
	if err := validateSource(source); err != nil {
		return nil, cache, false, application.FetchStats{}, err
	}
	if a.keys == nil {
		return nil, sources.CacheState{}, false, application.FetchStats{}, nil
	}
	keys, err := a.keys(ctx)
	if err != nil {
		return nil, cache, false, application.FetchStats{}, fmt.Errorf("himalayas keys: %w", err)
	}
	targets := buildTargets(keys)
	if len(targets) == 0 {
		return nil, sources.CacheState{}, false, application.FetchStats{}, nil
	}
	seniority := mapSeniority(keys.Levels)
	seen := make(map[string]bool)
	for _, target := range targets {
		page, pageStats, reqErr := a.fetchPage(ctx, target, seniority)
		stats.Requests += pageStats.Requests
		stats.BytesIn += pageStats.BytesIn
		stats.BytesOut += pageStats.BytesOut
		if reqErr != nil {
			return nil, cache, false, stats, reqErr
		}
		for _, p := range page {
			if !seen[p.ExternalID] {
				seen[p.ExternalID] = true
				postings = append(postings, p)
			}
		}
	}
	slices.SortFunc(postings, func(x, y jobs.Posting) int {
		return strings.Compare(x.ExternalID, y.ExternalID)
	})
	hash, err := hashPostings(postings)
	if err != nil {
		return nil, cache, false, stats, fmt.Errorf("hash himalayas postings: %w", err)
	}
	if cache.SnapshotHash != nil && *cache.SnapshotHash == hash {
		return nil, cache, true, stats, nil
	}
	return postings, sources.CacheState{SnapshotHash: new(hash)}, false, stats, nil
}

type searchTarget struct {
	title   string
	country string
}

func buildTargets(keys Keys) []searchTarget {
	titles := nonEmpty(keys.Titles)
	if len(titles) == 0 {
		return nil
	}
	countries := nonEmpty(keys.Countries)
	if len(countries) == 0 {
		countries = []string{""}
	}
	targets := make([]searchTarget, 0, min(len(titles)*len(countries), maxRequests))
	for _, title := range titles {
		for _, country := range countries {
			if len(targets) >= maxRequests {
				return targets
			}
			targets = append(targets, searchTarget{title: title, country: country})
		}
	}
	return targets
}

func (a *Adapter) fetchPage(ctx context.Context, target searchTarget, seniority string) ([]jobs.Posting, application.FetchStats, error) {
	reqURL := a.searchURL(target.title, target.country, seniority)
	resp, err := a.client.Get(ctx, httpfetch.Request{URL: reqURL})
	stats := application.FetchStats{Requests: int64(resp.Attempts), BytesIn: resp.Bytes, BytesOut: resp.Sent}
	if err != nil {
		return nil, stats, fetcherr.Classify(string(sources.Himalayas), err)
	}
	page, err := snapshot.DecodeBoard(string(sources.Himalayas), resp.Body, func(raw wireJob) (jobs.Posting, bool, error) {
		p, ok := project(raw, target.country)
		return p, ok, nil
	})
	if err != nil {
		return nil, stats, err
	}
	return page, stats, nil
}

func (a *Adapter) searchURL(title, country, seniority string) string {
	q := url.Values{}
	q.Set("q", title)
	q.Set("sort", "recent")
	if country != "" {
		q.Set("country", country)
	}
	if seniority != "" {
		q.Set("seniority", seniority)
	}
	return a.baseURL + "/jobs/api/search?" + q.Encode()
}

func validateSource(source sources.Source) error {
	name := string(sources.Himalayas)
	if source.Provider != sources.Himalayas {
		return fetcherr.Forbidden(name, fmt.Errorf("provider %q is not %s", source.Provider, name))
	}
	id, err := sources.NewID(sources.Himalayas, source.Token)
	if err != nil {
		return fetcherr.Forbidden(name, fmt.Errorf("board token: %w", err))
	}
	if id != source.SourceID {
		return fetcherr.Forbidden(name, fmt.Errorf("source ID %q does not match %q", source.SourceID, id))
	}
	return nil
}

func nonEmpty(values []string) []string {
	out := make([]string, 0, len(values))
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func mapSeniority(levels []jobs.Seniority) string {
	var selected [6]bool
	for _, level := range levels {
		switch jobs.Seniority(strings.ToLower(strings.TrimSpace(string(level)))) {
		case jobs.Intern, jobs.Entry, jobs.Junior, jobs.Associate:
			selected[0] = true
		case jobs.Mid:
			selected[1] = true
		case jobs.Senior, jobs.Lead, jobs.Staff, jobs.Principal:
			selected[2] = true
		case jobs.Manager:
			selected[3] = true
		case jobs.Director:
			selected[4] = true
		case jobs.Executive:
			selected[5] = true
		}
	}
	names := [6]string{"Entry-level", "Mid-level", "Senior", "Manager", "Director", "Executive"}
	var out []string
	for i, ok := range selected {
		if ok {
			out = append(out, names[i])
		}
	}
	return strings.Join(out, ",")
}

func hashPostings(postings []jobs.Posting) (string, error) {
	if postings == nil {
		postings = []jobs.Posting{}
	}
	data, err := json.Marshal(postings)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}
