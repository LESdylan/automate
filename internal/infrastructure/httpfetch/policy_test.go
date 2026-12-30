package httpfetch

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestGuardAddress(t *testing.T) {
	for _, c := range []struct {
		address string
		blocked bool
	}{
		{"127.0.0.1:443", true},
		{"127.5.6.7:443", true},
		{"[::1]:443", true},
		{"10.1.2.3:443", true},
		{"172.16.4.5:443", true},
		{"172.31.255.254:443", true},
		{"192.168.0.1:443", true},
		{"169.254.169.254:80", true},
		{"[fe80::1]:443", true},
		{"[fc00::1]:443", true},
		{"[fd12:3456:789a::1]:443", true},
		{"224.0.0.1:443", true},
		{"[ff02::1]:443", true},
		{"[ff01::1]:443", true},
		{"0.0.0.0:443", true},
		{"[::]:443", true},
		{"[::ffff:127.0.0.1]:443", true},
		{"[::ffff:10.0.0.1]:443", true},
		{"8.8.8.8:443", false},
		{"93.184.216.34:443", false},
		{"172.32.0.1:443", false},
		{"[2606:2800:220:1:248:1893:25c8:1946]:443", false},
		{"not-an-address", true},
	} {
		t.Run(c.address, func(t *testing.T) {
			err := guardAddress(c.address)
			if (err != nil) != c.blocked {
				t.Fatalf("guardAddress(%q) = %v, blocked = %v", c.address, err, c.blocked)
			}
			if c.blocked && err != nil && !strings.Contains(err.Error(), "blocked") {
				t.Errorf("error %v does not describe a block", err)
			}
		})
	}
}

func TestGetBlocksDisallowedTargets(t *testing.T) {
	var hits atomic.Int64
	srv := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
	})
	for _, c := range []struct {
		name         string
		rawURL       string
		allowedHosts []string
		allowPrivate bool
		wantKind     Kind
	}{
		{
			name:         "plain http without the private escape hatch",
			rawURL:       srv.URL + "/",
			allowedHosts: []string{"127.0.0.1"},
			wantKind:     Blocked,
		},
		{
			name:         "host outside the allowlist",
			rawURL:       "https://boards.other.test/jobs",
			allowedHosts: []string{"boards.greenhouse.test"},
			allowPrivate: true,
			wantKind:     Blocked,
		},
		{
			name:         "unsupported scheme",
			rawURL:       "ftp://127.0.0.1/jobs",
			allowedHosts: []string{"127.0.0.1"},
			allowPrivate: true,
			wantKind:     Blocked,
		},
		{
			name:         "file scheme",
			rawURL:       "file://127.0.0.1/etc/passwd",
			allowedHosts: []string{"127.0.0.1"},
			allowPrivate: true,
			wantKind:     Blocked,
		},
		{
			name:         "empty allowlist",
			rawURL:       srv.URL + "/",
			allowedHosts: nil,
			allowPrivate: true,
			wantKind:     Blocked,
		},
		{
			name:         "unparseable url",
			rawURL:       "://nope",
			allowedHosts: []string{"127.0.0.1"},
			allowPrivate: true,
			wantKind:     Malformed,
		},
		{
			name:         "empty url",
			rawURL:       "",
			allowedHosts: []string{"127.0.0.1"},
			allowPrivate: true,
			wantKind:     Malformed,
		},
		{
			name:         "missing host",
			rawURL:       "https:///jobs",
			allowedHosts: []string{"127.0.0.1"},
			allowPrivate: true,
			wantKind:     Malformed,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			cfg := Config{
				AllowedHosts:         c.allowedHosts,
				AllowPrivateNetworks: c.allowPrivate,
				RequestTimeout:       time.Second,
				PerHostRate:          1000,
				PerHostBurst:         1000,
			}
			cl := newTestClient(t, cfg, newRecorder())
			if _, err := cl.Get(context.Background(), Request{URL: c.rawURL}); errorOf(t, err).Kind != c.wantKind {
				t.Errorf("kind = %v, want %v (err %v)", errorOf(t, err).Kind, c.wantKind, err)
			}
		})
	}
	if hits.Load() != 0 {
		t.Errorf("server hits = %d, want 0", hits.Load())
	}
}

func TestGetBlocksLoopbackAtDialTime(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("the dial guard let a loopback connection through")
	}))
	t.Cleanup(srv.Close)
	for _, c := range []struct {
		name string
		host string
	}{
		{"literal loopback", "127.0.0.1"},
		{"hostname resolving to loopback", "localhost"},
	} {
		t.Run(c.name, func(t *testing.T) {
			cfg := Config{
				AllowedHosts:   []string{c.host},
				RequestTimeout: 2 * time.Second,
				PerHostRate:    1000,
				PerHostBurst:   1000,
			}
			cl := newTestClient(t, cfg, newRecorder())
			rawURL := "https://" + c.host + ":" + portOf(t, srv.URL) + "/"
			_, err := cl.Get(context.Background(), Request{URL: rawURL})
			if errorOf(t, err).Kind != Blocked {
				t.Errorf("kind = %v, want blocked (err %v)", errorOf(t, err).Kind, err)
			}
		})
	}
}

func TestGetOverHTTPS(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "secure")
	}))
	t.Cleanup(srv.Close)
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())

	cfg := serverConfig(t, srv.URL)
	cl := newTestClient(t, cfg, newRecorder())
	cl.transport.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}

	got, err := cl.Get(context.Background(), Request{URL: srv.URL + "/"})
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if string(got.Body) != "secure" || got.Status != http.StatusOK {
		t.Errorf("body = %q, status = %d", got.Body, got.Status)
	}
}

type redirectLimitCase struct {
	name         string
	steps        int
	maxRedirects int
	wantKind     Kind
	wantHits     int
}

func TestRedirectLimits(t *testing.T) {
	for _, c := range []redirectLimitCase{
		{"within the limit", 3, 3, "", 4},
		{"one over the limit", 3, 2, Blocked, 3},
		{"single redirect", 1, 1, "", 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			runRedirectLimitCase(t, c)
		})
	}
}

func runRedirectLimitCase(t *testing.T, c redirectLimitCase) {
	t.Helper()
	var hits atomic.Int64
	srv := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		n, err := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/r"))
		if err != nil {
			t.Errorf("path %q: %v", r.URL.Path, err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if n >= c.steps {
			_, _ = io.WriteString(w, "done")
			return
		}
		http.Redirect(w, r, fmt.Sprintf("/r%d", n+1), http.StatusFound)
	})
	cfg := serverConfig(t, srv.URL)
	cfg.MaxRedirects = c.maxRedirects
	cl := newTestClient(t, cfg, newRecorder())
	got, err := cl.Get(context.Background(), Request{URL: srv.URL + "/r0"})
	if int(hits.Load()) != c.wantHits {
		t.Errorf("server hits = %d, want %d", hits.Load(), c.wantHits)
	}
	if c.wantKind == "" {
		if err != nil {
			t.Fatalf("Get: %v", err)
		}
		if string(got.Body) != "done" {
			t.Errorf("body = %q", got.Body)
		}
		return
	}
	if errorOf(t, err).Kind != c.wantKind {
		t.Errorf("kind = %v, want %v", errorOf(t, err).Kind, c.wantKind)
	}
}

func TestRedirectAcrossHostsIsBlocked(t *testing.T) {
	var targetHits atomic.Int64
	target := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		_, _ = io.WriteString(w, "elsewhere")
	})
	source := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://localhost:"+portOf(t, target.URL)+"/", http.StatusFound)
	})
	cfg := serverConfig(t, source.URL)
	cfg.AllowedHosts = []string{"127.0.0.1", "localhost"}
	cl := newTestClient(t, cfg, newRecorder())
	_, err := cl.Get(context.Background(), Request{URL: source.URL + "/"})
	if errorOf(t, err).Kind != Blocked {
		t.Errorf("kind = %v, want blocked", errorOf(t, err).Kind)
	}
	if targetHits.Load() != 0 {
		t.Errorf("cross-host target hits = %d, want 0", targetHits.Load())
	}
}

func TestRedirectLoopIsBounded(t *testing.T) {
	var hits atomic.Int64
	srv := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Redirect(w, r, "/loop", http.StatusFound)
	})
	cfg := serverConfig(t, srv.URL)
	cfg.MaxRedirects = 2
	cl := newTestClient(t, cfg, newRecorder())
	_, err := cl.Get(context.Background(), Request{URL: srv.URL + "/loop"})
	if errorOf(t, err).Kind != Blocked {
		t.Errorf("kind = %v, want blocked", errorOf(t, err).Kind)
	}
	if hits.Load() != 3 {
		t.Errorf("server hits = %d, want 3", hits.Load())
	}
}

func TestCheckRedirectPolicy(t *testing.T) {
	origin, err := url.Parse("https://boards.example.test/a")
	if err != nil {
		t.Fatal(err)
	}
	via := []*http.Request{{URL: origin}}
	for _, c := range []struct {
		name         string
		target       string
		allowPrivate bool
		maxRedirects int
		viaCount     int
		blocked      bool
	}{
		{name: "same host https", target: "https://boards.example.test/b", maxRedirects: 3, viaCount: 1},
		{name: "scheme downgrade", target: "http://boards.example.test/b", maxRedirects: 3, viaCount: 1, blocked: true},
		{name: "scheme downgrade with the escape hatch", target: "http://boards.example.test/b", allowPrivate: true, maxRedirects: 3, viaCount: 1},
		{name: "other host", target: "https://other.example.test/b", maxRedirects: 3, viaCount: 1, blocked: true},
		{name: "host case is ignored", target: "https://BOARDS.EXAMPLE.TEST/b", maxRedirects: 3, viaCount: 1},
		{name: "too many redirects", target: "https://boards.example.test/b", maxRedirects: 3, viaCount: 4, blocked: true},
		{name: "at the redirect limit", target: "https://boards.example.test/b", maxRedirects: 3, viaCount: 3},
	} {
		t.Run(c.name, func(t *testing.T) {
			target, err := url.Parse(c.target)
			if err != nil {
				t.Fatal(err)
			}
			cl := newTestClient(t, Config{
				AllowedHosts:         []string{"boards.example.test"},
				AllowPrivateNetworks: c.allowPrivate,
				MaxRedirects:         c.maxRedirects,
			}, newRecorder())
			hops := make([]*http.Request, c.viaCount)
			for i := range hops {
				hops[i] = via[0]
			}
			err = cl.checkRedirect(&http.Request{URL: target}, hops)
			if (err != nil) != c.blocked {
				t.Errorf("checkRedirect = %v, blocked = %v", err, c.blocked)
			}
		})
	}
}

func portOf(t *testing.T, rawURL string) string {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatal(err)
	}
	return u.Port()
}
