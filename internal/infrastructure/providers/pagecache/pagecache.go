package pagecache

import (
	"crypto/sha256"
	"encoding/hex"
	"maps"

	"github.com/LESdylan/automate/internal/domain/sources"
	"github.com/LESdylan/automate/internal/infrastructure/httpfetch"
)

func Unchanged(page sources.PageCache, response httpfetch.Response) bool {
	if response.ETag != "" || response.LastModified != "" {
		return false
	}
	return page.BodyHash != nil && *page.BodyHash == BodyHash(response.Body)
}

func Next(cache sources.CacheState, requestURL string, response httpfetch.Response) sources.CacheState {
	hash := BodyHash(response.Body)
	page := sources.PageCache{ETag: optional(response.ETag), LastModified: optional(response.LastModified)}
	if page.ETag == nil && page.LastModified == nil {
		page.BodyHash = new(hash)
	}
	pages := make(map[string]sources.PageCache, len(cache.Pages)+1)
	maps.Copy(pages, cache.Pages)
	pages[requestURL] = page
	return sources.CacheState{Pages: pages, SnapshotHash: new(hash)}
}

func BodyHash(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

func HeaderValue(pointer *string) string {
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
