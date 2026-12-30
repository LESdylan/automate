package rss

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"time"

	"github.com/LESdylan/automate/internal/domain/jobs"
	"github.com/LESdylan/automate/internal/infrastructure/httpfetch"
	"github.com/LESdylan/automate/internal/infrastructure/providers/fetcherr"
)

const maxItems = 500

type elementText string

func (e *elementText) UnmarshalXML(d *xml.Decoder, _ xml.StartElement) error {
	var text strings.Builder
	depth := 0
	for {
		tok, err := d.Token()
		if err != nil {
			return err
		}
		switch t := tok.(type) {
		case xml.CharData:
			_, _ = text.Write(t)
		case xml.StartElement:
			depth++
		case xml.EndElement:
			if depth == 0 {
				*e = elementText(text.String())
				return nil
			}
			depth--
		}
	}
}

type rssItem struct {
	GUID        string      `xml:"guid"`
	Link        string      `xml:"link"`
	Title       elementText `xml:"title"`
	Description elementText `xml:"description"`
	Encoded     elementText `xml:"encoded"`
	PubDate     string      `xml:"pubDate"`
}

type atomEntry struct {
	ID        string      `xml:"id"`
	Title     elementText `xml:"title"`
	Links     []atomLink  `xml:"link"`
	Content   elementText `xml:"content"`
	Summary   elementText `xml:"summary"`
	Published string      `xml:"published"`
	Updated   string      `xml:"updated"`
}

type atomLink struct {
	Rel  string `xml:"rel,attr"`
	Href string `xml:"href,attr"`
}

func decode(body []byte) ([]jobs.Posting, error) {
	d := xml.NewDecoder(bytes.NewReader(body))
	root, err := rootElement(d)
	if err != nil {
		return nil, err
	}
	switch root.Name.Local {
	case "rss":
		if _, err := childElement(d, "channel"); err != nil {
			return nil, err
		}
		return items(d, "item", projectRSS)
	case "feed":
		return items(d, "entry", projectAtom)
	default:
		return nil, malformed(fmt.Errorf("root element %q is neither rss nor feed", root.Name.Local))
	}
}

func rootElement(d *xml.Decoder) (xml.StartElement, error) {
	for {
		tok, err := d.Token()
		if err != nil {
			return xml.StartElement{}, parseError(err)
		}
		switch t := tok.(type) {
		case xml.Directive:
			return xml.StartElement{}, malformed(errors.New("document type declarations are not accepted"))
		case xml.StartElement:
			return t, nil
		}
	}
}

func childElement(d *xml.Decoder, name string) (xml.StartElement, error) {
	for {
		tok, err := d.Token()
		if err != nil {
			return xml.StartElement{}, parseError(err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Local == name {
				return t, nil
			}
			if err := d.Skip(); err != nil {
				return xml.StartElement{}, parseError(err)
			}
		case xml.EndElement:
			return xml.StartElement{}, malformed(fmt.Errorf("document has no %s element", name))
		}
	}
}

func items(d *xml.Decoder, name string, project func(*xml.Decoder, xml.StartElement) (jobs.Posting, error)) ([]jobs.Posting, error) {
	postings := []jobs.Posting{}
	seen := make(map[string]struct{})
	read := 0
	for {
		tok, err := d.Token()
		if err != nil {
			return nil, parseError(err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			posting, ok, err := decodeItem(d, t, name, &read, project)
			if err != nil {
				return nil, err
			}
			if ok {
				postings = appendUniquePosting(postings, seen, posting)
			}
		case xml.EndElement:
			return postings, nil
		}
	}
}

func decodeItem(d *xml.Decoder, start xml.StartElement, name string, read *int, project func(*xml.Decoder, xml.StartElement) (jobs.Posting, error)) (jobs.Posting, bool, error) {
	if start.Name.Local != name {
		if err := d.Skip(); err != nil {
			return jobs.Posting{}, false, parseError(err)
		}
		return jobs.Posting{}, false, nil
	}
	if *read == maxItems {
		return jobs.Posting{}, false, &fetcherr.Error{
			Provider: "rss",
			Kind:     httpfetch.TooLarge,
			Err:      fmt.Errorf("feed carries more than %d items", maxItems),
		}
	}
	*read++
	posting, err := project(d, start)
	if err != nil {
		return jobs.Posting{}, false, err
	}
	return posting, true, nil
}

func appendUniquePosting(postings []jobs.Posting, seen map[string]struct{}, posting jobs.Posting) []jobs.Posting {
	if posting.ExternalID == "" {
		return postings
	}
	if _, duplicate := seen[posting.ExternalID]; duplicate {
		return postings
	}
	seen[posting.ExternalID] = struct{}{}
	return append(postings, posting)
}

func projectRSS(d *xml.Decoder, start xml.StartElement) (jobs.Posting, error) {
	var item rssItem
	if err := d.DecodeElement(&item, &start); err != nil {
		return jobs.Posting{}, parseError(err)
	}
	return item.posting(), nil
}

func projectAtom(d *xml.Decoder, start xml.StartElement) (jobs.Posting, error) {
	var entry atomEntry
	if err := d.DecodeElement(&entry, &start); err != nil {
		return jobs.Posting{}, parseError(err)
	}
	return entry.posting(), nil
}

func (w rssItem) posting() jobs.Posting {
	id := strings.TrimSpace(w.GUID)
	if id == "" {
		id = strings.TrimSpace(w.Link)
	}
	if id == "" {
		return jobs.Posting{}
	}
	description := w.Description
	if strings.TrimSpace(string(w.Encoded)) != "" {
		description = w.Encoded
	}
	return jobs.Posting{
		ExternalID:  id,
		Title:       text(string(w.Title)),
		ListingURL:  listingURL(w.Link),
		Description: text(string(description)),
		PublishedAt: rssTime(w.PubDate),
	}
}

func (w atomEntry) posting() jobs.Posting {
	id := strings.TrimSpace(w.ID)
	if id == "" {
		return jobs.Posting{}
	}
	description := w.Summary
	if strings.TrimSpace(string(w.Content)) != "" {
		description = w.Content
	}
	return jobs.Posting{
		ExternalID:  id,
		Title:       text(string(w.Title)),
		ListingURL:  listingURL(w.alternate()),
		Description: text(string(description)),
		PublishedAt: atomTime(w.Published, w.Updated),
	}
}

func (w atomEntry) alternate() string {
	for _, link := range w.Links {
		if link.Rel == "" || link.Rel == "alternate" {
			return link.Href
		}
	}
	return ""
}

func parseError(err error) error {
	if errors.Is(err, io.EOF) {
		return malformed(errors.New("unexpected end of document"))
	}
	return malformed(fmt.Errorf("parse feed: %w", err))
}

func malformed(err error) *fetcherr.Error {
	return fetcherr.Malformed("rss", err)
}

func text(value string) *string {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	return &value
}

func listingURL(raw string) *string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return nil
	}
	if (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" {
		return nil
	}
	return &trimmed
}

func rssTime(raw string) *time.Time {
	value := strings.TrimSpace(raw)
	if value == "" {
		return nil
	}
	for _, layout := range []string{time.RFC1123Z, time.RFC1123, time.RFC822Z, time.RFC822} {
		if parsed, err := time.Parse(layout, value); err == nil {
			return utc(parsed)
		}
	}
	return nil
}

func atomTime(published, updated string) *time.Time {
	value := strings.TrimSpace(published)
	if value == "" {
		value = strings.TrimSpace(updated)
	}
	if value == "" {
		return nil
	}
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return nil
	}
	return utc(parsed)
}

func utc(parsed time.Time) *time.Time {
	value := parsed.UTC()
	return &value
}
