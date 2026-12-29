package rss

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"testing"

	app "github.com/univers42/jobRadar42/internal/application"
	"github.com/univers42/jobRadar42/internal/domain/sources"
)

func sentBytes(t *testing.T, rawURL string, headers map[string]string) int64 {
	t.Helper()
	target, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("parse %q: %v", rawURL, err)
	}
	size := int64(len("GET "+target.RequestURI()+" HTTP/1.1\r\n") + len("Host: "+target.Host+"\r\n") + len("\r\n"))
	for name, value := range headers {
		size += int64(len(name + ": " + value + "\r\n"))
	}
	return size
}

func TestFetchStatistics(t *testing.T) {
	body := fixture(t, "rss.xml")
	broken := fixture(t, "rss_malformed.xml")
	for _, c := range []struct {
		name         string
		token        string
		handler      http.HandlerFunc
		cached       bool
		headers      map[string]string
		wantRequests int64
		wantBytesIn  int64
		wantErr      bool
	}{
		{
			name:         "success",
			token:        "aurora",
			handler:      func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(body) },
			wantRequests: 1,
			wantBytesIn:  int64(len(body)),
		},
		{
			name:         "not modified",
			token:        "aurora",
			handler:      func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotModified) },
			cached:       true,
			headers:      map[string]string{"If-None-Match": `"v1"`, "If-Modified-Since": "Wed, 31 Dec 2025 23:59:59 GMT"},
			wantRequests: 1,
		},
		{
			name:  "error after retries",
			token: "aurora",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = io.WriteString(w, "boom")
			},
			wantRequests: 3,
			wantBytesIn:  12,
			wantErr:      true,
		},
		{
			name:  "not found with a body",
			token: "aurora",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusNotFound)
				_, _ = io.WriteString(w, "gone")
			},
			wantRequests: 1,
			wantBytesIn:  4,
			wantErr:      true,
		},
		{
			name:         "malformed body is still measured",
			token:        "aurora",
			handler:      func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(broken) },
			wantRequests: 1,
			wantBytesIn:  int64(len(broken)),
			wantErr:      true,
		},
		{
			name:         "forbidden",
			token:        "aurora",
			handler:      func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) },
			wantRequests: 1,
			wantErr:      true,
		},
		{
			name:    "unregistered token sends nothing",
			token:   "beacon",
			handler: func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(body) },
			wantErr: true,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv := serve(t, c.handler)
			adapter := adapterFor(t, srv.URL, "aurora", nil)
			feed := feedURL(srv.URL, "aurora")
			cache := sources.CacheState{}
			if c.cached {
				cache = sources.CacheState{Pages: map[string]sources.PageCache{
					feed: {ETag: sp(`"v1"`), LastModified: sp("Wed, 31 Dec 2025 23:59:59 GMT")},
				}}
			}

			_, _, _, stats, err := adapter.Fetch(context.Background(), sourceFor(t, c.token), cache)
			if (err != nil) != c.wantErr {
				t.Fatalf("Fetch error = %v, want an error = %v", err, c.wantErr)
			}
			want := app.FetchStats{
				Requests: c.wantRequests,
				BytesIn:  c.wantBytesIn,
				BytesOut: c.wantRequests * sentBytes(t, feed, c.headers),
			}
			if stats != want {
				t.Errorf("stats = %+v, want %+v", stats, want)
			}
		})
	}
}

func TestFetchStatisticsOnBodyHashMatch(t *testing.T) {
	body := fixture(t, "atom.xml")
	srv := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(body)
	})
	adapter := adapterFor(t, srv.URL, "aurora", nil)
	source := sourceFor(t, "aurora")
	feed := feedURL(srv.URL, "aurora")

	_, cache, _, _, err := adapter.Fetch(context.Background(), source, sources.CacheState{})
	if err != nil {
		t.Fatalf("first Fetch: %v", err)
	}
	_, _, notModified, stats, err := adapter.Fetch(context.Background(), source, cache)
	if err != nil {
		t.Fatalf("second Fetch: %v", err)
	}
	if !notModified {
		t.Error("notModified = false, want true")
	}
	want := app.FetchStats{Requests: 1, BytesIn: int64(len(body)), BytesOut: sentBytes(t, feed, nil)}
	if stats != want {
		t.Errorf("stats = %+v, want %+v", stats, want)
	}
}
