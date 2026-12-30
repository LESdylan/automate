package rss

import (
	"reflect"
	"testing"
	"time"

	"github.com/LESdylan/automate/internal/domain/jobs"
	"github.com/LESdylan/automate/internal/infrastructure/httpfetch"
)

func rssFeed(items string) []byte {
	return []byte(`<rss version="2.0" xmlns:content="http://purl.org/rss/1.0/modules/content/"><channel><title>Aurora Widgets careers</title>` + items + `</channel></rss>`)
}

func atomFeed(entries string) []byte {
	return []byte(`<feed xmlns="http://www.w3.org/2005/Atom"><title>Aurora Widgets careers</title>` + entries + `</feed>`)
}

func decodeOne(t *testing.T, body []byte) jobs.Posting {
	t.Helper()
	postings, err := decode(body)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(postings) != 1 {
		t.Fatalf("postings = %d, want one", len(postings))
	}
	return postings[0]
}

func TestDecodeRSSIdentity(t *testing.T) {
	postings, err := decode(fixture(t, "rss_identity.xml"))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	want := []jobs.Posting{
		{ExternalID: "beacon-1", Title: sp("Guid and link"), ListingURL: sp("https://beacon.example/jobs/1")},
		{ExternalID: "https://beacon.example/jobs/2", Title: sp("Link only"), ListingURL: sp("https://beacon.example/jobs/2")},
		{ExternalID: "beacon-5", Title: sp("Non-http link")},
		{ExternalID: "beacon-6", Title: sp("Relative link")},
	}
	if !postingsEqual(postings, want) {
		t.Errorf("postings = %+v, want %+v", postings, want)
	}
}

func TestDecodeAtomLinkSelection(t *testing.T) {
	postings, err := decode(fixture(t, "atom_links.xml"))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	want := []jobs.Posting{
		{ExternalID: "link-1", ListingURL: sp("https://beacon.example/jobs/1")},
		{ExternalID: "link-2", ListingURL: sp("https://beacon.example/jobs/2")},
		{ExternalID: "link-3"},
		{ExternalID: "link-4"},
		{ExternalID: "link-5"},
		{ExternalID: "link-6"},
		{ExternalID: "link-7", ListingURL: sp("https://beacon.example/jobs/7")},
	}
	if !postingsEqual(postings, want) {
		t.Errorf("postings = %+v, want %+v", postings, want)
	}
}

func TestDecodeRSSPubDateLayouts(t *testing.T) {
	for _, c := range []struct {
		name string
		item string
		want *time.Time
	}{
		{"RFC1123Z", `<item><guid>date-1</guid><pubDate>Mon, 05 Jan 2026 09:30:00 +0100</pubDate></item>`, tp(time.Date(2026, 1, 5, 8, 30, 0, 0, time.UTC))},
		{"RFC1123 GMT", `<item><guid>date-1</guid><pubDate>Mon, 05 Jan 2026 09:30:00 GMT</pubDate></item>`, tp(time.Date(2026, 1, 5, 9, 30, 0, 0, time.UTC))},
		{"RFC1123 UTC", `<item><guid>date-1</guid><pubDate>Mon, 05 Jan 2026 09:30:00 UTC</pubDate></item>`, tp(time.Date(2026, 1, 5, 9, 30, 0, 0, time.UTC))},
		{"RFC822Z", `<item><guid>date-1</guid><pubDate>05 Jan 26 09:30 +0100</pubDate></item>`, tp(time.Date(2026, 1, 5, 8, 30, 0, 0, time.UTC))},
		{"RFC822", `<item><guid>date-1</guid><pubDate>05 Jan 26 09:30 GMT</pubDate></item>`, tp(time.Date(2026, 1, 5, 9, 30, 0, 0, time.UTC))},
		{"RFC3339 is not an RSS layout", `<item><guid>date-1</guid><pubDate>2026-01-05T09:30:00Z</pubDate></item>`, nil},
		{"unparsable", `<item><guid>date-1</guid><pubDate>last Tuesday</pubDate></item>`, nil},
		{"empty element", `<item><guid>date-1</guid><pubDate></pubDate></item>`, nil},
		{"absent", `<item><guid>date-1</guid></item>`, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			posting := decodeOne(t, rssFeed(c.item))
			if !timeEqual(posting.PublishedAt, c.want) {
				t.Errorf("PublishedAt = %v, want %v", posting.PublishedAt, c.want)
			}
			if posting.ProviderUpdatedAt != nil {
				t.Errorf("ProviderUpdatedAt = %v, want unknown", posting.ProviderUpdatedAt)
			}
		})
	}
}

func TestDecodeAtomPublication(t *testing.T) {
	for _, c := range []struct {
		name  string
		entry string
		want  *time.Time
	}{
		{"published preferred", `<entry><id>date-1</id><published>2026-01-05T09:30:00+01:00</published><updated>2026-01-06T10:00:00Z</updated></entry>`, tp(time.Date(2026, 1, 5, 8, 30, 0, 0, time.UTC))},
		{"updated fallback", `<entry><id>date-1</id><updated>2026-01-06T10:00:00Z</updated></entry>`, tp(time.Date(2026, 1, 6, 10, 0, 0, 0, time.UTC))},
		{"negative offset", `<entry><id>date-1</id><published>2026-01-05T09:30:00-05:00</published></entry>`, tp(time.Date(2026, 1, 5, 14, 30, 0, 0, time.UTC))},
		{"unparsable published", `<entry><id>date-1</id><published>05 Jan 2026</published><updated>2026-01-06T10:00:00Z</updated></entry>`, nil},
		{"unparsable updated", `<entry><id>date-1</id><updated>06 Jan 2026</updated></entry>`, nil},
		{"absent", `<entry><id>date-1</id></entry>`, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			posting := decodeOne(t, atomFeed(c.entry))
			if !timeEqual(posting.PublishedAt, c.want) {
				t.Errorf("PublishedAt = %v, want %v", posting.PublishedAt, c.want)
			}
			if posting.ProviderUpdatedAt != nil {
				t.Errorf("ProviderUpdatedAt = %v, want unknown", posting.ProviderUpdatedAt)
			}
		})
	}
}

func TestDecodeRSSDescription(t *testing.T) {
	for _, c := range []struct {
		name string
		item string
		want *string
	}{
		{"content encoded preferred", `<item><guid>d-1</guid><description>plain</description><content:encoded><![CDATA[<p>rich</p>]]></content:encoded></item>`, sp("<p>rich</p>")},
		{"description only", `<item><guid>d-1</guid><description>plain</description></item>`, sp("plain")},
		{"blank encoded falls back", `<item><guid>d-1</guid><description>plain</description><content:encoded>   </content:encoded></item>`, sp("plain")},
		{"encoded only", `<item><guid>d-1</guid><content:encoded>rich</content:encoded></item>`, sp("rich")},
		{"escaped html stays text", `<item><guid>d-1</guid><description>&lt;p&gt;plain&lt;/p&gt;</description></item>`, sp("<p>plain</p>")},
		{"absent", `<item><guid>d-1</guid></item>`, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			posting := decodeOne(t, rssFeed(c.item))
			if !reflect.DeepEqual(posting.Description, c.want) {
				t.Errorf("Description = %v, want %v", posting.Description, c.want)
			}
		})
	}
}

func TestDecodeAtomDescription(t *testing.T) {
	for _, c := range []struct {
		name  string
		entry string
		want  *string
	}{
		{"content preferred", `<entry><id>d-1</id><content type="html">&lt;p&gt;rich&lt;/p&gt;</content><summary>plain</summary></entry>`, sp("<p>rich</p>")},
		{"summary fallback", `<entry><id>d-1</id><summary>plain</summary></entry>`, sp("plain")},
		{"blank content falls back", `<entry><id>d-1</id><content>   </content><summary>plain</summary></entry>`, sp("plain")},
		{"xhtml content is text", `<entry><id>d-1</id><content type="xhtml"><div xmlns="http://www.w3.org/1999/xhtml">rich text</div></content></entry>`, sp("rich text")},
		{"absent", `<entry><id>d-1</id></entry>`, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			posting := decodeOne(t, atomFeed(c.entry))
			if !reflect.DeepEqual(posting.Description, c.want) {
				t.Errorf("Description = %v, want %v", posting.Description, c.want)
			}
		})
	}
}

func assertUninterpretedPosting(t *testing.T, body []byte, wantTitle, wantDescrip string) {
	t.Helper()
	posting := decodeOne(t, body)
	if posting.Title == nil || *posting.Title != wantTitle {
		t.Errorf("Title = %v, want %q", posting.Title, wantTitle)
	}
	if wantDescrip == "" {
		if posting.Description != nil {
			t.Errorf("Description = %v, want unknown", posting.Description)
		}
	} else if posting.Description == nil || *posting.Description != wantDescrip {
		t.Errorf("Description = %v, want %q", posting.Description, wantDescrip)
	}
	assertNoInferredFields(t, posting)
}

func assertNoInferredFields(t *testing.T, posting jobs.Posting) {
	t.Helper()
	if posting.Locations != nil || posting.Compensation != nil || posting.ApplyURL != nil ||
		posting.Remote != nil || posting.Listed != nil || posting.WorkplaceType != nil ||
		posting.EmploymentType != nil || posting.Language != nil || posting.RelocationSupport != nil {
		t.Errorf("posting carries inferred fields: %+v", posting)
	}
}

func TestDecodeTextIsNotInterpreted(t *testing.T) {
	for _, c := range []struct {
		name        string
		body        []byte
		wantTitle   string
		wantDescrip string
	}{
		{
			name:        "escaped script",
			body:        rssFeed(`<item><guid>h-1</guid><title>&lt;script&gt;alert(1)&lt;/script&gt;</title><description>&lt;img src=x onerror=alert(1)&gt;</description></item>`),
			wantTitle:   "<script>alert(1)</script>",
			wantDescrip: "<img src=x onerror=alert(1)>",
		},
		{
			name:        "cdata markup",
			body:        rssFeed(`<item><guid>h-2</guid><title><![CDATA[Senior <b>Widget</b> Engineer]]></title><description><![CDATA[<p onclick="x">text</p>]]></description></item>`),
			wantTitle:   "Senior <b>Widget</b> Engineer",
			wantDescrip: `<p onclick="x">text</p>`,
		},
		{
			name:        "unknown properties are ignored",
			body:        rssFeed(`<item><guid>h-3</guid><title>Engineer</title><salary>100000</salary><location>Paris</location><foo:bar xmlns:foo="urn:unknown">baz</foo:bar></item>`),
			wantTitle:   "Engineer",
			wantDescrip: "",
		},
		{
			name:        "atom markup",
			body:        atomFeed(`<entry><id>h-4</id><title type="html">&lt;b&gt;Engineer&lt;/b&gt;</title><content type="html">&lt;script&gt;alert(1)&lt;/script&gt;</content></entry>`),
			wantTitle:   "<b>Engineer</b>",
			wantDescrip: "<script>alert(1)</script>",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			assertUninterpretedPosting(t, c.body, c.wantTitle, c.wantDescrip)
		})
	}
}

func TestDecodeRejectsBadDocuments(t *testing.T) {
	for _, c := range []struct {
		name string
		body string
	}{
		{"doctype", string(fixture(t, "doctype.xml"))},
		{"undefined entity", string(fixture(t, "entity.xml"))},
		{"unknown root", string(fixture(t, "unknown_root.xml"))},
		{"truncated", string(fixture(t, "rss_malformed.xml"))},
		{"empty", ""},
		{"text only", "careers"},
		{"rss without channel", `<rss version="2.0"/>`},
		{"nested item outside channel", `<rss version="2.0"><item><guid>a</guid></item></rss>`},
	} {
		t.Run(c.name, func(t *testing.T) {
			postings, err := decode([]byte(c.body))
			if kindOf(t, err) != httpfetch.Malformed {
				t.Errorf("kind = %v, want malformed (err = %v)", kindOf(t, err), err)
			}
			if postings != nil {
				t.Errorf("postings = %+v, want nil", postings)
			}
		})
	}
}
