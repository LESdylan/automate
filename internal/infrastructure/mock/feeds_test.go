package mock

import (
	"strings"
	"testing"
)

func TestFeed(t *testing.T) {
	h := New()
	w := request(t, h, "GET", "/feeds/orbit.xml", "", "", 200)
	body := w.Body.String()
	tag := w.Header().Get("ETag")
	if tag == "" || !strings.Contains(body, `<rss version="2.0">`) || !strings.Contains(body, "<channel>") ||
		!strings.Contains(body, "<guid>1</guid>") || !strings.Contains(body, "<guid>2</guid>") || !strings.Contains(body, "<pubDate>") {
		t.Fatal(body)
	}
	request(t, h, "GET", "/feeds/orbit.xml", "", tag, 304)
	request(t, h, "GET", "/feeds/absent.xml", "", "", 404)
	request(t, h, "GET", "/feeds/orbit", "", "", 404)
	request(t, h, "PUT", "/_mock/jobs/greenhouse/orbit/3", "{}", "", 200)
	w = request(t, h, "GET", "/feeds/orbit.xml", "", tag, 200)
	if !strings.Contains(w.Body.String(), "<guid>3</guid>") || w.Header().Get("ETag") == tag {
		t.Fatal(w.Body.String())
	}
	request(t, h, "DELETE", "/_mock/jobs/greenhouse/orbit/3", "", "", 200)
	if strings.Contains(request(t, h, "GET", "/feeds/orbit.xml", "", "", 200).Body.String(), "<guid>3</guid>") {
		t.Fatal("deleted job still in the feed")
	}
}
