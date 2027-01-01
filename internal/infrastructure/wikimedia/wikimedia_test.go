package wikimedia_test

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/infrastructure/httpfetch"
	"github.com/LESdylan/automate/internal/infrastructure/wikimedia"
)

func newTestClient(t *testing.T, baseURL string) *httpfetch.Client {
	t.Helper()
	u, err := url.Parse(baseURL)
	if err != nil {
		t.Fatal(err)
	}
	client, err := httpfetch.New(httpfetch.Config{
		AllowedHosts:         []string{u.Hostname()},
		AllowPrivateNetworks: true,
		MaxRetries:           0,
	}, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func makePhoto(imgURL, pageURL, attr string) app.PlacePhoto {
	return app.PlacePhoto{URL: imgURL, PageURL: pageURL, Credit: attr}
}

func TestPhoto(t *testing.T) {
	const (
		madridPage = `{"query":{"pages":[{"title":"Madrid","pageimage":"Madrid_-_Sky_Bar.jpg","coordinates":[{"lat":40.4169,"lon":-3.7033,"primary":true,"globe":"earth"}]}]}}`
		madridInfo = `{"query":{"pages":[{"title":"File:Madrid_-_Sky_Bar.jpg","imagerepository":"shared","imageinfo":[{"thumburl":"https://upload.wikimedia.org/960px-Madrid.jpg","descriptionurl":"https://commons.wikimedia.org/wiki/File:Madrid_-_Sky_Bar.jpg","extmetadata":{"Artist":{"value":"M McBey"},"LicenseShortName":{"value":"CC BY 2.0"},"LicenseUrl":{"value":"https://creativecommons.org/licenses/by/2.0"}}}]}]}}`
		htmlArtist = `{"query":{"pages":[{"title":"File:Madrid_-_Sky_Bar.jpg","imagerepository":"shared","imageinfo":[{"thumburl":"https://upload.wikimedia.org/960px-Madrid.jpg","descriptionurl":"https://commons.wikimedia.org/wiki/File:Madrid_-_Sky_Bar.jpg","extmetadata":{"Artist":{"value":"<a href=\"https://commons.wikimedia.org/wiki/User:M\">M &amp; M</a> <span>photo</span>"},"LicenseShortName":{"value":"CC BY-SA 4.0"}}}]}]}}`
		noArtist   = `{"query":{"pages":[{"title":"File:Madrid_-_Sky_Bar.jpg","imagerepository":"shared","imageinfo":[{"thumburl":"https://upload.wikimedia.org/960px-Madrid.jpg","descriptionurl":"https://commons.wikimedia.org/wiki/File:Madrid_-_Sky_Bar.jpg","extmetadata":{"LicenseShortName":{"value":"CC0"}}}]}]}}`
	)

	for _, tc := range []struct {
		name     string
		place    string
		pageBody string
		infoBody string
		status   int
		want     app.PlacePhoto
		wantOK   bool
	}{
		{
			name:     "photo found",
			place:    "Madrid",
			pageBody: madridPage,
			infoBody: madridInfo,
			status:   http.StatusOK,
			want: makePhoto(
				"https://upload.wikimedia.org/960px-Madrid.jpg",
				"https://commons.wikimedia.org/wiki/File:Madrid_-_Sky_Bar.jpg",
				"M McBey, CC BY 2.0",
			),
			wantOK: true,
		},
		{
			name:     "HTML in Artist",
			place:    "Madrid",
			pageBody: madridPage,
			infoBody: htmlArtist,
			status:   http.StatusOK,
			want: makePhoto(
				"https://upload.wikimedia.org/960px-Madrid.jpg",
				"https://commons.wikimedia.org/wiki/File:Madrid_-_Sky_Bar.jpg",
				"M & M photo, CC BY-SA 4.0",
			),
			wantOK: true,
		},
		{
			name:     "empty Artist uses license only",
			place:    "Madrid",
			pageBody: madridPage,
			infoBody: noArtist,
			status:   http.StatusOK,
			want: makePhoto(
				"https://upload.wikimedia.org/960px-Madrid.jpg",
				"https://commons.wikimedia.org/wiki/File:Madrid_-_Sky_Bar.jpg",
				"CC0",
			),
			wantOK: true,
		},
		{
			name:     "disambiguation",
			place:    "Remote",
			pageBody: `{"query":{"pages":[{"title":"Remote","pageprops":{"disambiguation":""}}]}}`,
			status:   http.StatusOK,
		},
		{
			name:     "missing page",
			place:    "Zzzz",
			pageBody: `{"query":{"pages":[{"title":"Zzzz","missing":true}]}}`,
			status:   http.StatusOK,
		},
		{
			name:     "no coordinates",
			place:    "Nowhere",
			pageBody: `{"query":{"pages":[{"title":"Nowhere","pageimage":"Nowhere.jpg"}]}}`,
			status:   http.StatusOK,
		},
		{
			name:     "non-shared repository",
			place:    "Local",
			pageBody: madridPage,
			infoBody: `{"query":{"pages":[{"title":"File:Madrid_-_Sky_Bar.jpg","imagerepository":"local","imageinfo":[{"thumburl":"https://upload.wikimedia.org/960px-Madrid.jpg","descriptionurl":"https://en.wikipedia.org/wiki/File:Madrid.jpg","extmetadata":{"LicenseShortName":{"value":"CC BY 2.0"}}}]}]}}`,
			status:   http.StatusOK,
		},
		{
			name:     "missing licence",
			place:    "Unlicensed",
			pageBody: madridPage,
			infoBody: `{"query":{"pages":[{"title":"File:Madrid_-_Sky_Bar.jpg","imagerepository":"shared","imageinfo":[{"thumburl":"https://upload.wikimedia.org/960px-Madrid.jpg","descriptionurl":"https://commons.wikimedia.org/wiki/File:Madrid_-_Sky_Bar.jpg","extmetadata":{"Artist":{"value":"M McBey"}}}]}]}}`,
			status:   http.StatusOK,
		},
		{
			name:   "HTTP error",
			place:  "Madrid",
			status: http.StatusInternalServerError,
		},
		{
			name:     "image on a host that is not Wikimedia",
			place:    "Madrid",
			status:   http.StatusOK,
			pageBody: madridPage,
			infoBody: strings.Replace(madridInfo, "https://upload.wikimedia.org/", "https://upload.wikimedia.org.example/", 1),
		},
		{
			name:     "image link without TLS",
			place:    "Madrid",
			status:   http.StatusOK,
			pageBody: madridPage,
			infoBody: strings.Replace(madridInfo, "https://upload.wikimedia.org/", "http://upload.wikimedia.org/", 1),
		},
		{
			name:     "credit link on a host that is not Wikimedia",
			place:    "Madrid",
			status:   http.StatusOK,
			pageBody: madridPage,
			infoBody: strings.Replace(madridInfo, "https://commons.wikimedia.org/", "https://evil.example/", 1),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.status != http.StatusOK {
					w.WriteHeader(tc.status)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				q := r.URL.Query()
				if strings.HasPrefix(q.Get("titles"), "File:") {
					_, _ = w.Write([]byte(tc.infoBody))
					return
				}
				_, _ = w.Write([]byte(tc.pageBody))
			}))
			t.Cleanup(srv.Close)

			adapter := wikimedia.New(newTestClient(t, srv.URL), srv.URL)
			got, ok := adapter.Photo(t.Context(), tc.place)
			if ok != tc.wantOK || got != tc.want {
				t.Fatalf("Photo(%q) = (%+v, %v), want (%+v, %v)", tc.place, got, ok, tc.want, tc.wantOK)
			}
		})
	}
}

func TestPhotoCache(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if strings.HasPrefix(r.URL.Query().Get("titles"), "File:") {
			_, _ = w.Write([]byte(`{"query":{"pages":[{"title":"File:Madrid.jpg","imagerepository":"shared","imageinfo":[{"thumburl":"https://upload.wikimedia.org/960px-Madrid.jpg","descriptionurl":"https://commons.wikimedia.org/wiki/File:Madrid.jpg","extmetadata":{"Artist":{"value":"M McBey"},"LicenseShortName":{"value":"CC BY 2.0"}}}]}]}}`))
			return
		}
		_, _ = w.Write([]byte(`{"query":{"pages":[{"title":"Madrid","pageimage":"Madrid.jpg","coordinates":[{"lat":40.4,"lon":-3.7}]}]}}`))
	}))
	t.Cleanup(srv.Close)

	adapter := wikimedia.New(newTestClient(t, srv.URL), srv.URL)
	first, ok1 := adapter.Photo(t.Context(), "Madrid")
	second, ok2 := adapter.Photo(t.Context(), "Madrid")
	if !ok1 || !ok2 || first != second {
		t.Fatalf("first=(%+v,%v) second=(%+v,%v)", first, ok1, second, ok2)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("upstream calls = %d, want 2", got)
	}
}

func TestPhotoDoesNotRememberAFailedLookup(t *testing.T) {
	var failing atomic.Bool
	failing.Store(true)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failing.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if strings.HasPrefix(r.URL.Query().Get("titles"), "File:") {
			_, _ = w.Write([]byte(`{"query":{"pages":[{"title":"File:Madrid.jpg","imagerepository":"shared","imageinfo":[{"thumburl":"https://upload.wikimedia.org/960px-Madrid.jpg","descriptionurl":"https://commons.wikimedia.org/wiki/File:Madrid.jpg","extmetadata":{"LicenseShortName":{"value":"CC BY 2.0"}}}]}]}}`))
			return
		}
		_, _ = w.Write([]byte(`{"query":{"pages":[{"title":"Madrid","pageimage":"Madrid.jpg","coordinates":[{"lat":40.4,"lon":-3.7}]}]}}`))
	}))
	t.Cleanup(srv.Close)

	adapter := wikimedia.New(newTestClient(t, srv.URL), srv.URL)
	if _, ok := adapter.Photo(t.Context(), "Madrid"); ok {
		t.Fatal("a failed lookup returned a photo")
	}
	failing.Store(false)
	if _, ok := adapter.Photo(t.Context(), "Madrid"); !ok {
		t.Fatal("the failure was remembered: the second lookup returned no photo")
	}
}
