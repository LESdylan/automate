package snapshot

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"

	"github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/domain/jobs"
	"github.com/LESdylan/automate/internal/domain/sources"
	"github.com/LESdylan/automate/internal/infrastructure/httpfetch"
	"github.com/LESdylan/automate/internal/infrastructure/providers/fetcherr"
)

type Board struct {
	Provider sources.Provider
	Name     string
	URL      func(token string) string
	Decode   func(body []byte) ([]jobs.Posting, error)
}

func Fetch(ctx context.Context, client *httpfetch.Client, board Board, source sources.Source, cache sources.CacheState) (postings []jobs.Posting, next sources.CacheState, notModified bool, stats application.FetchStats, err error) {
	if err := validateSource(board, source); err != nil {
		return nil, cache, false, application.FetchStats{}, err
	}
	requestURL := board.URL(source.Token)
	page := cache.Pages[requestURL]
	response, err := client.Get(ctx, httpfetch.Request{
		URL:          requestURL,
		ETag:         headerValue(page.ETag),
		LastModified: headerValue(page.LastModified),
	})
	stats = application.FetchStats{Requests: int64(response.Attempts), BytesIn: response.Bytes, BytesOut: response.Sent}
	if err != nil {
		return nil, cache, false, stats, fetcherr.Classify(board.Name, err)
	}
	if response.NotModified || unchanged(page, response) {
		return nil, cache, true, stats, nil
	}
	postings, err = board.Decode(response.Body)
	if err != nil {
		return nil, cache, false, stats, err
	}
	return postings, nextState(cache, requestURL, response), false, stats, nil
}

func DecodeBoard[T any](provider string, body []byte, project func(T) (jobs.Posting, bool, error)) ([]jobs.Posting, error) {
	var payload struct {
		Jobs *[]T `json:"jobs"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fetcherr.Malformed(provider, fmt.Errorf("decode board: %w", err))
	}
	if payload.Jobs == nil {
		return nil, fetcherr.Malformed(provider, errors.New("board carries no jobs array"))
	}
	postings := make([]jobs.Posting, 0, len(*payload.Jobs))
	seen := make(map[string]int, len(*payload.Jobs))
	for _, raw := range *payload.Jobs {
		posting, keep, err := project(raw)
		if err != nil {
			return nil, err
		}
		if !keep {
			continue
		}
		if at, ok := seen[posting.ExternalID]; ok {
			if !reflect.DeepEqual(postings[at], posting) {
				return nil, fetcherr.Malformed(provider, fmt.Errorf("conflicting postings for external ID %q", posting.ExternalID))
			}
			continue
		}
		seen[posting.ExternalID] = len(postings)
		postings = append(postings, posting)
	}
	return postings, nil
}

func validateSource(board Board, source sources.Source) error {
	if source.Provider != board.Provider {
		return fetcherr.Forbidden(board.Name, fmt.Errorf("provider %q is not %s", source.Provider, board.Name))
	}
	id, err := sources.NewID(board.Provider, source.Token)
	if err != nil {
		return fetcherr.Forbidden(board.Name, fmt.Errorf("board token: %w", err))
	}
	if id != source.SourceID {
		return fetcherr.Forbidden(board.Name, fmt.Errorf("source ID %q does not match %q", source.SourceID, id))
	}
	return nil
}

func unchanged(page sources.PageCache, response httpfetch.Response) bool {
	if response.ETag != "" || response.LastModified != "" {
		return false
	}
	return page.BodyHash != nil && *page.BodyHash == bodyHash(response.Body)
}

func nextState(cache sources.CacheState, requestURL string, response httpfetch.Response) sources.CacheState {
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

func headerValue(pointer *string) string {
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
