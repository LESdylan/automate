package normalize

import "testing"

func TestCanonicalURL(t *testing.T) {
	for _, c := range []struct{ name, in, want string }{
		{"tracking", "https://example.org/jobs/123?utm_source=x&id=7#frag", "https://example.org/jobs/123?id=7"},
		{"all tracking", "https://example.org/jobs?utm_source=a&utm_medium=b&utm_campaign=c&utm_term=d&utm_content=e&gh_src=x&source=y&ref=z&lever-source=s&lever-origin=o&jobId=42", "https://example.org/jobs?jobId=42"},
		{"scheme host", "HTTPS://Example.ORG:443/jobs/", "https://example.org/jobs"},
		{"http default port", "http://example.org:80/", "http://example.org"},
		{"https default port", "https://example.org:443/jobs", "https://example.org/jobs"},
		{"custom port", "https://example.org:8443/jobs", "https://example.org:8443/jobs"},
		{"http keeps 443", "http://example.org:443/jobs", "http://example.org:443/jobs"},
		{"fragment", "https://example.org/jobs#apply", "https://example.org/jobs"},
		{"sort", "https://example.org/jobs?b=2&a=1&c=3", "https://example.org/jobs?a=1&b=2&c=3"},
		{"sort values", "https://example.org/jobs?a=2&a=1", "https://example.org/jobs?a=1&a=2"},
		{"vacancy param", "https://jobs.lever.co/acme/abc?lever-source=linkedin", "https://jobs.lever.co/acme/abc"},
		{"keep apply", "https://jobs.lever.co/acme/abc?apply=true", "https://jobs.lever.co/acme/abc?apply=true"},
		{"root slash", "https://example.org/", "https://example.org"},
		{"trailing slashes", "https://example.org/jobs//", "https://example.org/jobs"},
		{"path case", "https://example.org/Job/ABC", "https://example.org/Job/ABC"},
		{"empty value", "https://example.org/jobs?a=", "https://example.org/jobs?a="},
		{"upper tracking", "https://example.org/jobs?UTM_SOURCE=x&id=1", "https://example.org/jobs?id=1"},
		{"http ok", "http://example.org", "http://example.org"},
		{"no query", "https://example.org/jobs?utm_source=x", "https://example.org/jobs"},
	} {
		for range 2 {
			got, err := CanonicalURL(c.in)
			if err != nil || got != c.want {
				t.Errorf("%s: got %q err %v want %q", c.name, got, err, c.want)
			}
		}
	}
}

func TestCanonicalURLRejects(t *testing.T) {
	for _, in := range []string{
		"", "/relative/path", "example.org/jobs", "ftp://example.org/jobs",
		"mailto:a@b.c", "https:///path", "https://", "://x", "https://example.org/%zz",
	} {
		if got, err := CanonicalURL(in); err == nil {
			t.Errorf("%q: accepted as %q", in, got)
		}
	}
}
