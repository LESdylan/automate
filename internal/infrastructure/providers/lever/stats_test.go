package lever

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

func TestFetchStatisticsAcrossPages(t *testing.T) {
	page0, page1 := genPage(t, 0, 100), genPage(t, 100, 3)
	srv := serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if skipOf(t, r) == 100 {
			_, _ = w.Write(page1)
			return
		}
		_, _ = w.Write(page0)
	}))
	adapter := New(clientFor(t, srv.URL, nil), srv.URL)

	_, _, _, stats, err := adapter.Fetch(context.Background(), sourceFor("acme"), sources.CacheState{})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	want := app.FetchStats{
		Requests: 2,
		BytesIn:  int64(len(page0) + len(page1)),
		BytesOut: sentBytes(t, pageURL(srv.URL, "acme", 0), nil) + sentBytes(t, pageURL(srv.URL, "acme", 100), nil),
	}
	if stats != want {
		t.Errorf("stats = %+v, want %+v", stats, want)
	}
}

func TestFetchStatisticsAfterRetries(t *testing.T) {
	srv := serve(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, "boom")
	}))
	adapter := New(clientFor(t, srv.URL, nil), srv.URL)

	_, _, _, stats, err := adapter.Fetch(context.Background(), sourceFor("acme"), sentinelCache())
	if err == nil {
		t.Fatal("expected a server error")
	}
	want := app.FetchStats{
		Requests: 3,
		BytesIn:  12,
		BytesOut: 3 * sentBytes(t, pageURL(srv.URL, "acme", 0), nil),
	}
	if stats != want {
		t.Errorf("stats = %+v, want %+v", stats, want)
	}
}

func TestFetchStatisticsAfterLaterPageRetries(t *testing.T) {
	page0 := genPage(t, 0, 100)
	srv := serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if skipOf(t, r) == 100 {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, "boom")
			return
		}
		_, _ = w.Write(page0)
	}))
	adapter := New(clientFor(t, srv.URL, nil), srv.URL)

	_, _, _, stats, err := adapter.Fetch(context.Background(), sourceFor("acme"), sentinelCache())
	if err == nil {
		t.Fatal("expected a server error on the second page")
	}
	want := app.FetchStats{
		Requests: 4,
		BytesIn:  int64(len(page0)) + 12,
		BytesOut: sentBytes(t, pageURL(srv.URL, "acme", 0), nil) + 3*sentBytes(t, pageURL(srv.URL, "acme", 100), nil),
	}
	if stats != want {
		t.Errorf("stats = %+v, want %+v", stats, want)
	}
}

func TestFetchStatisticsOnNotModified(t *testing.T) {
	page0, page1 := genPage(t, 0, 100), genPage(t, 100, 3)
	srv := serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		skip := skipOf(t, r)
		body, tag := page0, `"p0"`
		if skip == 100 {
			body, tag = page1, `"p1"`
		}
		w.Header().Set("ETag", tag)
		if r.Header.Get("If-None-Match") == tag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		_, _ = w.Write(body)
	}))
	adapter := New(clientFor(t, srv.URL, nil), srv.URL)
	source := sourceFor("acme")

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
	want := app.FetchStats{
		Requests: 2,
		BytesOut: sentBytes(t, pageURL(srv.URL, "acme", 0), map[string]string{"If-None-Match": `"p0"`}) +
			sentBytes(t, pageURL(srv.URL, "acme", 100), map[string]string{"If-None-Match": `"p1"`}),
	}
	if stats != want {
		t.Errorf("stats = %+v, want %+v", stats, want)
	}
}
