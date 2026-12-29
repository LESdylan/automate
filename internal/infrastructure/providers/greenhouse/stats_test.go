package greenhouse

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/univers42/jobRadar42/internal/application"
	"github.com/univers42/jobRadar42/internal/domain/sources"
	"github.com/univers42/jobRadar42/internal/infrastructure/httpfetch"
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

func retryClient(t *testing.T, cfg httpfetch.Config) *httpfetch.Client {
	t.Helper()
	c, err := httpfetch.New(cfg, nil,
		func(ctx context.Context, _ time.Duration) error { return ctx.Err() },
		func(time.Duration) time.Duration { return 0 })
	if err != nil {
		t.Fatalf("httpfetch.New: %v", err)
	}
	return c
}

func TestFetchStatistics(t *testing.T) {
	body := []byte(`{"jobs":[{"id":1,"title":"Engineer"}]}`)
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
			headers:      map[string]string{"If-None-Match": `"v1"`, "If-Modified-Since": "Wed, 31 Dec 2025 23:59:59 GMT"},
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
			name: "malformed body is still measured",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, `{"jobs":`)
			},
			wantRequests: 1,
			wantBytesIn:  8,
			wantErr:      true,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv := newServer(t, c.handler)
			a := New(retryClient(t, clientConfig(t, srv.URL)), srv.URL)
			requestURL := srv.URL + "/v1/boards/orbit/jobs?content=true"
			cache := sources.CacheState{}
			if c.cached {
				cache = sources.CacheState{Pages: map[string]sources.PageCache{
					requestURL: {ETag: sp(`"v1"`), LastModified: sp("Wed, 31 Dec 2025 23:59:59 GMT")},
				}}
			}
			_, _, _, stats, err := a.Fetch(context.Background(), testSource(t, "orbit"), cache)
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
	srv := newServer(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "0123456789abcdef")
		w.(http.Flusher).Flush()
		_, _ = io.WriteString(w, "0123456789abcdef")
	})
	cfg := clientConfig(t, srv.URL)
	cfg.MaxBodyBytes = 16
	a := New(retryClient(t, cfg), srv.URL)
	requestURL := srv.URL + "/v1/boards/orbit/jobs?content=true"
	_, _, _, stats, err := a.Fetch(context.Background(), testSource(t, "orbit"), sources.CacheState{})
	if err == nil {
		t.Fatal("expected an oversized body error")
	}
	want := application.FetchStats{Requests: 1, BytesIn: 17, BytesOut: sentBytes(t, requestURL, nil)}
	if stats != want {
		t.Errorf("stats = %+v, want %+v", stats, want)
	}
}
