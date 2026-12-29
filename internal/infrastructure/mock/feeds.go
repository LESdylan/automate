package mock

import (
	"crypto/sha256"
	"encoding/xml"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"
)

type feedItem struct {
	GUID        string `xml:"guid"`
	Link        string `xml:"link"`
	Title       string `xml:"title"`
	Description string `xml:"description"`
	PubDate     string `xml:"pubDate,omitempty"`
}

type feedChannel struct {
	Title       string     `xml:"title"`
	Link        string     `xml:"link"`
	Description string     `xml:"description"`
	Items       []feedItem `xml:"item"`
}

type feedDocument struct {
	XMLName xml.Name    `xml:"rss"`
	Version string      `xml:"version,attr"`
	Channel feedChannel `xml:"channel"`
}

func feedText(job object, key string) string {
	if v, ok := job[key].(string); ok {
		return v
	}
	return ""
}

func (s *server) feed(w http.ResponseWriter, r *http.Request) {
	file := r.PathValue("file")
	if !strings.HasSuffix(file, ".xml") {
		w.WriteHeader(404)
		return
	}
	token := strings.TrimSuffix(file, ".xml")
	s.mu.Lock()
	jobs := maps.Clone(s.boards["greenhouse/"+token])
	s.mu.Unlock()
	if jobs == nil {
		w.WriteHeader(404)
		return
	}
	channel := feedChannel{Title: token, Link: "https://orbit.example/jobs/" + token, Description: "Mock feed for " + token}
	for _, id := range slices.Sorted(maps.Keys(jobs)) {
		job := jobs[id]
		item := feedItem{
			GUID:        fmt.Sprint(job["id"]),
			Link:        feedText(job, "absolute_url"),
			Title:       feedText(job, "title"),
			Description: feedText(job, "content"),
		}
		if raw := feedText(job, "first_published"); raw != "" {
			if at, err := time.Parse(time.RFC3339, raw); err == nil {
				item.PubDate = at.UTC().Format(time.RFC1123Z)
			}
		}
		channel.Items = append(channel.Items, item)
	}
	body, err := xml.Marshal(feedDocument{Version: "2.0", Channel: channel})
	if err != nil {
		w.WriteHeader(500)
		return
	}
	tag := fmt.Sprintf(`"%x"`, sha256.Sum256(body))
	w.Header().Set("ETag", tag)
	for value := range strings.SplitSeq(r.Header.Get("If-None-Match"), ",") {
		v := strings.TrimSpace(value)
		if v == "*" || strings.TrimPrefix(v, "W/") == tag {
			w.WriteHeader(304)
			return
		}
	}
	w.Header().Set("Content-Type", "application/rss+xml")
	_, _ = w.Write(body)
}
