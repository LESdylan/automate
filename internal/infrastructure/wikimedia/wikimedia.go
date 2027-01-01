package wikimedia

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strings"
	"sync"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/infrastructure/httpfetch"
)

const (
	defaultBaseURL  = "https://en.wikipedia.org"
	maxCacheEntries = 64
	thumbWidth      = "960"
)

type cacheEntry struct {
	photo app.PlacePhoto
	ok    bool
}

type Adapter struct {
	client  *httpfetch.Client
	baseURL string
	mu      sync.Mutex
	cache   map[string]cacheEntry
	order   []string
}

var _ app.PlacePhotos = (*Adapter)(nil)

func New(client *httpfetch.Client, baseURL string) *Adapter {
	return &Adapter{
		client:  client,
		baseURL: strings.TrimRight(cmp.Or(baseURL, defaultBaseURL), "/"),
		cache:   make(map[string]cacheEntry),
	}
}

func (a *Adapter) Photo(ctx context.Context, place string) (app.PlacePhoto, bool) {
	if a == nil || a.client == nil || place == "" {
		return app.PlacePhoto{}, false
	}
	a.mu.Lock()
	entry, cached := a.cache[place]
	a.mu.Unlock()
	if cached {
		return entry.photo, entry.ok
	}

	photo, ok, err := a.lookup(ctx, place)
	if err != nil {
		return app.PlacePhoto{}, false
	}
	a.storeCache(place, photo, ok)
	return photo, ok
}

func (a *Adapter) lookup(ctx context.Context, place string) (app.PlacePhoto, bool, error) {
	file, err := a.lookupPage(ctx, place)
	if err != nil || file == "" {
		return app.PlacePhoto{}, false, err
	}
	return a.lookupImage(ctx, file)
}

func (a *Adapter) query(ctx context.Context, q url.Values, into any) error {
	resp, err := a.client.Get(ctx, httpfetch.Request{URL: a.baseURL + "/w/api.php?" + q.Encode()})
	if err != nil {
		return fmt.Errorf("wikimedia query: %w", err)
	}
	if resp.Status != http.StatusOK {
		return fmt.Errorf("wikimedia query: status %d", resp.Status)
	}
	if err := json.Unmarshal(resp.Body, into); err != nil {
		return fmt.Errorf("wikimedia query: %w", err)
	}
	return nil
}

func wikimediaLink(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.User == nil && strings.HasSuffix(u.Hostname(), ".wikimedia.org")
}

func (a *Adapter) storeCache(place string, photo app.PlacePhoto, ok bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, exists := a.cache[place]; !exists {
		if len(a.cache) >= maxCacheEntries {
			oldest := a.order[0]
			a.order = a.order[1:]
			delete(a.cache, oldest)
		}
		a.order = append(a.order, place)
	}
	a.cache[place] = cacheEntry{photo: photo, ok: ok}
}

func (a *Adapter) lookupPage(ctx context.Context, place string) (string, error) {
	q := url.Values{
		"action":        {"query"},
		"format":        {"json"},
		"formatversion": {"2"},
		"redirects":     {"1"},
		"titles":        {place},
		"prop":          {"pageimages|coordinates|pageprops"},
		"piprop":        {"name"},
		"pilicense":     {"free"},
		"ppprop":        {"disambiguation"},
	}
	var payload struct {
		Query struct {
			Pages []struct {
				Missing     bool              `json:"missing"`
				PageImage   string            `json:"pageimage"`
				Coordinates []json.RawMessage `json:"coordinates"`
				PageProps   map[string]any    `json:"pageprops"`
			} `json:"pages"`
		} `json:"query"`
	}
	if err := a.query(ctx, q, &payload); err != nil || len(payload.Query.Pages) == 0 {
		return "", err
	}
	page := payload.Query.Pages[0]
	if _, disambiguation := page.PageProps["disambiguation"]; disambiguation || page.Missing || len(page.Coordinates) == 0 {
		return "", nil
	}
	return strings.TrimSpace(page.PageImage), nil
}

func (a *Adapter) lookupImage(ctx context.Context, file string) (app.PlacePhoto, bool, error) {
	q := url.Values{
		"action":              {"query"},
		"format":              {"json"},
		"formatversion":       {"2"},
		"titles":              {"File:" + file},
		"prop":                {"imageinfo"},
		"iiprop":              {"url|extmetadata"},
		"iiurlwidth":          {thumbWidth},
		"iiextmetadatafilter": {"Artist|LicenseShortName|LicenseUrl"},
	}
	var payload struct {
		Query struct {
			Pages []struct {
				ImageRepository string `json:"imagerepository"`
				ImageInfo       []struct {
					ThumbURL       string `json:"thumburl"`
					DescriptionURL string `json:"descriptionurl"`
					ExtMetadata    struct {
						Artist struct {
							Value string `json:"value"`
						} `json:"Artist"`
						LicenseShortName struct {
							Value string `json:"value"`
						} `json:"LicenseShortName"`
					} `json:"extmetadata"`
				} `json:"imageinfo"`
			} `json:"pages"`
		} `json:"query"`
	}
	if err := a.query(ctx, q, &payload); err != nil || len(payload.Query.Pages) == 0 {
		return app.PlacePhoto{}, false, err
	}
	page := payload.Query.Pages[0]
	if page.ImageRepository != "shared" || len(page.ImageInfo) == 0 {
		return app.PlacePhoto{}, false, nil
	}
	info := page.ImageInfo[0]
	thumbURL := strings.TrimSpace(info.ThumbURL)
	pageURL := strings.TrimSpace(info.DescriptionURL)
	license := strings.TrimSpace(info.ExtMetadata.LicenseShortName.Value)
	if !wikimediaLink(thumbURL) || !wikimediaLink(pageURL) || license == "" {
		return app.PlacePhoto{}, false, nil
	}
	credit := license
	if artist := stripHTML(info.ExtMetadata.Artist.Value); artist != "" {
		credit = artist + ", " + license
	}
	return app.PlacePhoto{URL: thumbURL, PageURL: pageURL, Credit: credit}, true, nil
}

func stripHTML(s string) string {
	var b strings.Builder
	inTag := false
	for _, r := range s {
		switch {
		case r == '<':
			inTag = true
		case r == '>':
			inTag = false
		case !inTag:
			b.WriteRune(r)
		}
	}
	return strings.Join(strings.Fields(html.UnescapeString(b.String())), " ")
}
