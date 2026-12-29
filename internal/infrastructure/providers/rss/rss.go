package rss

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strings"

	app "github.com/univers42/jobRadar42/internal/application"
	"github.com/univers42/jobRadar42/internal/domain/jobs"
	"github.com/univers42/jobRadar42/internal/domain/sources"
	"github.com/univers42/jobRadar42/internal/infrastructure/httpfetch"
	"github.com/univers42/jobRadar42/internal/infrastructure/providers/fetcherr"
)

type Adapter struct {
	client *httpfetch.Client
	feeds  map[string]string
}

var _ app.Provider = (*Adapter)(nil)

func New(client *httpfetch.Client, feeds map[string]string) (*Adapter, error) {
	if client == nil {
		return nil, errors.New("rss: nil fetch client")
	}
	registry := make(map[string]string, len(feeds))
	for token, feed := range feeds {
		if _, err := sources.NewID(sources.RSS, token); err != nil {
			return nil, fmt.Errorf("rss: feed %q: %w", token, err)
		}
		if err := validateFeed(feed); err != nil {
			return nil, fmt.Errorf("rss: feed %q: %w", token, err)
		}
		key := strings.ToLower(token)
		if _, exists := registry[key]; exists {
			return nil, fmt.Errorf("rss: feed %q is registered twice", key)
		}
		registry[key] = feed
	}
	return &Adapter{client: client, feeds: registry}, nil
}

func (a *Adapter) Fetch(ctx context.Context, source sources.Source, cache sources.CacheState) ([]jobs.Posting, sources.CacheState, bool, app.FetchStats, error) {
	var stats app.FetchStats
	if err := ctx.Err(); err != nil {
		return nil, cache, false, stats, fmt.Errorf("rss: %w", err)
	}
	if err := validateSource(source); err != nil {
		return nil, cache, false, stats, err
	}
	feed, registered := a.feeds[strings.ToLower(source.Token)]
	if !registered {
		return nil, cache, false, stats, &fetcherr.Error{
			Provider: "rss",
			Kind:     httpfetch.NotFound,
			Err:      fmt.Errorf("board token %q has no registered feed", source.Token),
		}
	}
	page := cache.Pages[feed]
	resp, err := a.client.Get(ctx, httpfetch.Request{
		URL:          feed,
		ETag:         value(page.ETag),
		LastModified: value(page.LastModified),
	})
	stats = app.FetchStats{Requests: int64(resp.Attempts), BytesIn: resp.Bytes, BytesOut: resp.Sent}
	if err != nil {
		return nil, cache, false, stats, fetcherr.Classify("rss", err)
	}
	if resp.NotModified {
		return nil, cache, true, stats, nil
	}
	postings, err := decode(resp.Body)
	if err != nil {
		return nil, cache, false, stats, err
	}
	hash := bodyHash(resp.Body)
	if resp.ETag == "" && resp.LastModified == "" && page.BodyHash != nil && *page.BodyHash == hash {
		return nil, cache, true, stats, nil
	}
	next := sources.CacheState{
		Pages:        map[string]sources.PageCache{feed: newPage(resp, hash)},
		SnapshotHash: &hash,
	}
	return postings, next, false, stats, nil
}

func validateSource(source sources.Source) error {
	if source.Provider != sources.RSS {
		return forbidden(fmt.Errorf("provider %q is not rss", source.Provider))
	}
	id, err := sources.NewID(sources.RSS, source.Token)
	if err != nil {
		return forbidden(fmt.Errorf("source identity: %w", err))
	}
	if id != source.SourceID {
		return forbidden(fmt.Errorf("source ID %q does not match %q", source.SourceID, id))
	}
	return nil
}

func validateFeed(feed string) error {
	parsed, err := url.Parse(feed)
	if err != nil {
		return fmt.Errorf("parse feed URL: %w", err)
	}
	if parsed.Scheme != "https" && parsed.Scheme != "http" {
		return fmt.Errorf("feed URL scheme %q is not https or http", parsed.Scheme)
	}
	if parsed.User != nil {
		return errors.New("feed URL carries user info")
	}
	if parsed.Host == "" {
		return errors.New("feed URL has no host")
	}
	return nil
}

func forbidden(err error) *fetcherr.Error {
	return &fetcherr.Error{Provider: "rss", Kind: httpfetch.Forbidden, Err: err}
}

func newPage(resp httpfetch.Response, hash string) sources.PageCache {
	var page sources.PageCache
	if resp.ETag != "" {
		page.ETag = &resp.ETag
	}
	if resp.LastModified != "" {
		page.LastModified = &resp.LastModified
	}
	if page.ETag == nil && page.LastModified == nil {
		page.BodyHash = &hash
	}
	return page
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
