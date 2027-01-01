package ashby

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"testing"

	"github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/domain/sources"
	"github.com/LESdylan/automate/internal/infrastructure/httpfetch"
	"github.com/LESdylan/automate/internal/infrastructure/providers/providertest"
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
	body := fixture(t, "board.json")
	for _, c := range []struct {
		name         string
		handler      http.HandlerFunc
		cached       bool
		headers      map[string]string
		wantRequests int64
		wantBytesIn  int64
		wantErr      bool
	}{
		{
			name:         "success",
			handler:      func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(body) },
			wantRequests: 1,
			wantBytesIn:  int64(len(body)),
		},
		{
			name:         "not modified",
			handler:      func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotModified) },
			cached:       true,
			headers:      map[string]string{"If-None-Match": `"lumen-v1"`, "If-Modified-Since": "Wed, 31 Dec 2025 23:59:59 GMT"},
			wantRequests: 1,
		},
		{
			name: "error after retries",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = io.WriteString(w, "boom")
			},
			wantRequests: 3,
			wantBytesIn:  12,
			wantErr:      true,
		},
		{
			name: "not found with a body",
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
			handler:      func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{"jobs":`) },
			wantRequests: 1,
			wantBytesIn:  8,
			wantErr:      true,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv := providertest.Serve(t, c.handler)
			a := New(providertest.Client(t, srv.URL, nil), srv.URL)
			requestURL := pageKey(srv.URL, "lumenforge")
			cache := sources.CacheState{}
			if c.cached {
				cache = sources.CacheState{Pages: map[string]sources.PageCache{
					requestURL: {ETag: new(`"lumen-v1"`), LastModified: new("Wed, 31 Dec 2025 23:59:59 GMT")},
				}}
			}
			_, _, _, stats, err := a.Fetch(context.Background(), sourceFor("lumenforge"), cache)
			if (err != nil) != c.wantErr {
				t.Fatalf("Fetch error = %v, want an error = %v", err, c.wantErr)
			}
			want := application.FetchStats{
				Requests: c.wantRequests,
				BytesIn:  c.wantBytesIn,
				BytesOut: c.wantRequests * sentBytes(t, requestURL, c.headers),
			}
			if stats != want {
				t.Errorf("stats = %+v, want %+v", stats, want)
			}
		})
	}
}

func TestFetchStatisticsOnOversizedBody(t *testing.T) {
	srv := providertest.Serve(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "0123456789abcdef")
		w.(http.Flusher).Flush()
		_, _ = io.WriteString(w, "0123456789abcdef")
	})
	a := New(providertest.Client(t, srv.URL, func(cfg *httpfetch.Config) { cfg.MaxBodyBytes = 16 }), srv.URL)
	_, _, _, stats, err := a.Fetch(context.Background(), sourceFor("lumenforge"), sources.CacheState{})
	if err == nil {
		t.Fatal("expected an oversized body error")
	}
	want := application.FetchStats{Requests: 1, BytesIn: 17, BytesOut: sentBytes(t, pageKey(srv.URL, "lumenforge"), nil)}
	if stats != want {
		t.Errorf("stats = %+v, want %+v", stats, want)
	}
}
