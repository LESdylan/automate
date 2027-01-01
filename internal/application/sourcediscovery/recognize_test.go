package sourcediscovery_test

import (
	"strings"
	"testing"

	"github.com/LESdylan/automate/internal/application/sourcediscovery"
	"github.com/LESdylan/automate/internal/domain/sources"
)

func TestRecognize(t *testing.T) {
	for _, tc := range []struct {
		name         string
		input        string
		wantProvider sources.Provider
		wantBoard    string
		wantErr      bool
	}{
		{name: "greenhouse board", input: "https://boards.greenhouse.io/acme", wantProvider: sources.Greenhouse, wantBoard: "acme"},
		{name: "greenhouse job board", input: "https://job-boards.greenhouse.io/acme", wantProvider: sources.Greenhouse, wantBoard: "acme"},
		{name: "greenhouse api board", input: "https://boards-api.greenhouse.io/v1/boards/acme", wantProvider: sources.Greenhouse, wantBoard: "acme"},
		{name: "lever board", input: "https://jobs.lever.co/acme", wantProvider: sources.Lever, wantBoard: "acme"},
		{name: "lever eu board", input: "https://jobs.eu.lever.co/acme", wantProvider: sources.Lever, wantBoard: "acme"},
		{name: "ashby board", input: "https://jobs.ashbyhq.com/acme", wantProvider: sources.Ashby, wantBoard: "acme"},
		{name: "workable board", input: "https://apply.workable.com/example-co", wantProvider: sources.Workable, wantBoard: "example-co"},
		{name: "workable board trailing slash", input: "https://apply.workable.com/example-co/", wantProvider: sources.Workable, wantBoard: "example-co"},
		{name: "workable job url rejected", input: "https://apply.workable.com/j/81B46579FE", wantErr: true},
		{name: "workable j path rejected", input: "https://apply.workable.com/j/", wantErr: true},
		{name: "workable j segment rejected", input: "https://apply.workable.com/j", wantErr: true},
		{name: "workable www host rejected", input: "https://www.workable.com/example-co", wantErr: true},
		{name: "provider token greenhouse", input: "greenhouse:acme", wantProvider: sources.Greenhouse, wantBoard: "acme"},
		{name: "provider token lever", input: "lever:acme", wantProvider: sources.Lever, wantBoard: "acme"},
		{name: "provider token ashby", input: "ashby:acme", wantProvider: sources.Ashby, wantBoard: "acme"},
		{name: "provider token workable", input: "workable:example-co", wantProvider: sources.Workable, wantBoard: "example-co"},
		{name: "token is lowercased", input: "https://boards.greenhouse.io/AcmeCorp", wantProvider: sources.Greenhouse, wantBoard: "acmecorp"},
		{name: "provider token mixed case", input: "Greenhouse:AcmeCorp", wantProvider: sources.Greenhouse, wantBoard: "acmecorp"},
		{name: "host is case insensitive", input: "https://BOARDS.GREENHOUSE.IO/acme", wantProvider: sources.Greenhouse, wantBoard: "acme"},
		{name: "slug with underscore and dash", input: "https://boards.greenhouse.io/acme_corp-team", wantProvider: sources.Greenhouse, wantBoard: "acme_corp-team"},
		{name: "max length token", input: "https://boards.greenhouse.io/" + strings.Repeat("a", 64), wantProvider: sources.Greenhouse, wantBoard: strings.Repeat("a", 64)},
		{name: "surrounding whitespace", input: "  https://boards.greenhouse.io/acme  ", wantProvider: sources.Greenhouse, wantBoard: "acme"},
		{name: "single character token", input: "https://jobs.lever.co/a", wantProvider: sources.Lever, wantBoard: "a"},

		{name: "look alike suffix", input: "https://boards.greenhouse.io.evil.com/acme", wantErr: true},
		{name: "look alike apex", input: "https://greenhouse.io/acme", wantErr: true},
		{name: "look alike tld", input: "https://boards.greenhouse.com/acme", wantErr: true},
		{name: "look alike prefix", input: "https://evil-boards.greenhouse.io/acme", wantErr: true},
		{name: "look alike subdomain", input: "https://evil.greenhouse.io/acme", wantErr: true},
		{name: "look alike lever suffix", input: "https://jobs.lever.co.evil.com/acme", wantErr: true},
		{name: "look alike ashby suffix", input: "https://jobs.ashbyhq.com.evil.io/acme", wantErr: true},
		{name: "look alike api suffix", input: "https://boards-api.greenhouse.io.evil.io/v1/boards/acme", wantErr: true},
		{name: "look alike mixed case", input: "https://boards.greenhouse.IO.evil.io/acme", wantErr: true},
		{name: "api host is not a board host", input: "https://api.lever.co/acme", wantErr: true},
		{name: "ashby api host is not a board host", input: "https://api.ashbyhq.com/acme", wantErr: true},

		{name: "user info", input: "https://user@boards.greenhouse.io/acme", wantErr: true},
		{name: "user info with credentials", input: "https://user:pass" + "@boards.greenhouse.io/acme", wantErr: true},
		{name: "ipv4 literal", input: "https://127.0.0.1/acme", wantErr: true},
		{name: "ipv6 literal", input: "https://[::1]/acme", wantErr: true},
		{name: "metadata ip literal", input: "https://169.254.169.254/acme", wantErr: true},
		{name: "explicit port", input: "https://boards.greenhouse.io:443/acme", wantErr: true},
		{name: "non standard port", input: "https://boards.greenhouse.io:8443/acme", wantErr: true},

		{name: "encoded slash", input: "https://boards.greenhouse.io/acme%2Fevil", wantErr: true},
		{name: "encoded slash lower case", input: "https://boards.greenhouse.io/acme%2fevil", wantErr: true},
		{name: "encoded slash in api path", input: "https://boards-api.greenhouse.io/v1/boards/acme%2Fevil", wantErr: true},
		{name: "encoded dot", input: "https://boards.greenhouse.io/acme%2Eevil", wantErr: true},
		{name: "encoded dot lower case", input: "https://boards.greenhouse.io/acme%2eevil", wantErr: true},
		{name: "encoded character", input: "https://boards.greenhouse.io/%61cme", wantErr: true},
		{name: "encoded space", input: "https://boards.greenhouse.io/acme%20corp", wantErr: true},

		{name: "http scheme", input: "http://boards.greenhouse.io/acme", wantErr: true},
		{name: "ftp scheme", input: "ftp://boards.greenhouse.io/acme", wantErr: true},
		{name: "no scheme", input: "boards.greenhouse.io/acme", wantErr: true},
		{name: "javascript scheme", input: "javascript:alert(1)", wantErr: true},

		{name: "over long token", input: "https://boards.greenhouse.io/" + strings.Repeat("a", 65), wantErr: true},
		{name: "empty token board", input: "https://boards.greenhouse.io/", wantErr: true},
		{name: "no path board", input: "https://boards.greenhouse.io", wantErr: true},
		{name: "empty token api", input: "https://boards-api.greenhouse.io/v1/boards/", wantErr: true},
		{name: "trailing slash", input: "https://jobs.lever.co/acme/", wantProvider: sources.Lever, wantBoard: "acme"},
		{name: "trailing slash greenhouse", input: "https://boards.greenhouse.io/acme/", wantProvider: sources.Greenhouse, wantBoard: "acme"},
		{name: "trailing slash api board", input: "https://boards-api.greenhouse.io/v1/boards/acme/", wantProvider: sources.Greenhouse, wantBoard: "acme"},
		{name: "extra path segment", input: "https://boards.greenhouse.io/acme/jobs", wantErr: true},
		{name: "extra lever segment", input: "https://jobs.lever.co/acme/extra", wantErr: true},
		{name: "second segment after trailing slash", input: "https://jobs.lever.co/acme/extra", wantErr: true},
		{name: "double trailing slash", input: "https://jobs.lever.co/acme//", wantErr: true},
		{name: "wrong api path", input: "https://boards-api.greenhouse.io/acme", wantErr: true},
		{name: "api path on board host", input: "https://boards.greenhouse.io/v1/boards/acme", wantErr: true},
		{name: "token with a dot", input: "https://boards.greenhouse.io/acme.corp", wantErr: true},
		{name: "token with a space", input: "https://boards.greenhouse.io/acme corp", wantErr: true},

		{name: "query string", input: "https://boards.greenhouse.io/acme?x=1", wantErr: true},
		{name: "fragment", input: "https://boards.greenhouse.io/acme#frag", wantErr: true},
		{name: "backslash in path", input: "https://boards.greenhouse.io/acme\\evil", wantErr: true},
		{name: "backslash host", input: "https://boards.greenhouse.io\\acme", wantErr: true},

		{name: "rss provider token", input: "rss:feed", wantErr: true},
		{name: "rss mixed case", input: "RSS:feed", wantErr: true},
		{name: "feed path", input: "https://jobs.lever.co/acme/feed", wantErr: true},
		{name: "unknown provider", input: "workday:acme", wantErr: true},
		{name: "smartrecruiters provider", input: "smartrecruiters:acme", wantErr: true},
		{name: "provider token with slash", input: "greenhouse:acme/evil", wantErr: true},
		{name: "provider token with colon", input: "greenhouse:acme:evil", wantErr: true},
		{name: "provider token empty token", input: "greenhouse:", wantErr: true},
		{name: "empty input", input: "", wantErr: true},
		{name: "whitespace only", input: "   ", wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider, token, err := sourcediscovery.Recognize(tc.input)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("Recognize(%q) = %q, %q, want a rejection", tc.input, provider, token)
				}
				return
			}
			if err != nil {
				t.Fatalf("Recognize(%q): %v", tc.input, err)
			}
			if provider != tc.wantProvider || token != tc.wantBoard {
				t.Errorf("Recognize(%q) = %q, %q, want %q, %q", tc.input, provider, token, tc.wantProvider, tc.wantBoard)
			}
		})
	}
}

func TestRecognizeNeverRequestsTheURL(t *testing.T) {
	provider, token, err := sourcediscovery.Recognize("https://boards.greenhouse.io/acme")
	if err != nil || provider != sources.Greenhouse || token != "acme" {
		t.Fatalf("Recognize = %q %q %v", provider, token, err)
	}
	id, err := sources.NewID(provider, token)
	if err != nil || id != "greenhouse:acme" {
		t.Fatalf("NewID = %q %v", id, err)
	}
}
