package normalize

import (
	"fmt"
	"net/url"
	"sort"
	"strings"
)

var trackingParams = map[string]bool{
	"gh_src":       true,
	"source":       true,
	"ref":          true,
	"lever-source": true,
	"lever-origin": true,
}

func CanonicalURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("canonical URL: %w", err)
	}
	if !u.IsAbs() || u.Hostname() == "" {
		return "", fmt.Errorf("canonical URL: %q is not absolute", raw)
	}
	u.Scheme = strings.ToLower(u.Scheme)
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("canonical URL: scheme %q is not http or https", u.Scheme)
	}
	host := strings.ToLower(u.Hostname())
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	port := u.Port()
	if port != "" && port != defaultPort(u.Scheme) {
		host += ":" + port
	}
	u.Host = host
	u.Path = strings.TrimRight(u.Path, "/")
	if u.RawPath != "" {
		u.RawPath = strings.TrimRight(u.RawPath, "/")
	}
	u.Fragment = ""
	u.RawFragment = ""
	query := u.Query()
	for name, values := range query {
		lower := strings.ToLower(name)
		if trackingParams[lower] || strings.HasPrefix(lower, "utm_") {
			delete(query, name)
			continue
		}
		sort.Strings(values)
	}
	u.RawQuery = query.Encode()
	return u.String(), nil
}

func defaultPort(scheme string) string {
	if scheme == "http" {
		return "80"
	}
	return "443"
}
