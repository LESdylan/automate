package sourcediscovery

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"

	"github.com/LESdylan/automate/internal/domain/sources"
)

type boardHost struct {
	provider sources.Provider
	prefix   string
	apiHost  string
}

var boardHosts = map[string]boardHost{
	"boards.greenhouse.io":     {provider: sources.Greenhouse, prefix: "/"},
	"job-boards.greenhouse.io": {provider: sources.Greenhouse, prefix: "/"},
	"boards-api.greenhouse.io": {provider: sources.Greenhouse, prefix: "/v1/boards/"},
	"jobs.lever.co":            {provider: sources.Lever, prefix: "/"},
	"jobs.eu.lever.co":         {provider: sources.Lever, prefix: "/", apiHost: "api.eu.lever.co"},
	"jobs.ashbyhq.com":         {provider: sources.Ashby, prefix: "/"},
	"apply.workable.com":       {provider: sources.Workable, prefix: "/", apiHost: "apply.workable.com"},
}

func Recognize(raw string) (sources.Provider, string, error) {
	provider, token, _, err := RecognizeWithHost(raw)
	return provider, token, err
}

func RecognizeWithHost(raw string) (sources.Provider, string, string, error) {
	candidate := strings.TrimSpace(raw)
	if candidate == "" {
		return "", "", "", errors.New("empty candidate")
	}
	if strings.Contains(candidate, "\\") {
		return "", "", "", errors.New("candidate contains a backslash")
	}
	if !strings.Contains(candidate, "://") {
		if provider, token, ok := splitProviderToken(candidate); ok {
			if _, err := sources.NewID(provider, token); err != nil {
				return "", "", "", fmt.Errorf("candidate identity: %w", err)
			}
			return provider, strings.ToLower(token), "", nil
		}
	}
	return recognizeURL(candidate)
}

func recognizeURL(candidate string) (sources.Provider, string, string, error) {
	u, err := url.Parse(candidate)
	if err != nil {
		return "", "", "", fmt.Errorf("parse candidate: %w", err)
	}
	board, host, err := validateBoardURL(u)
	if err != nil {
		return "", "", "", err
	}
	if !strings.HasPrefix(u.Path, board.prefix) {
		return "", "", "", fmt.Errorf("candidate path does not match host %q", host)
	}
	token := strings.TrimSuffix(strings.TrimPrefix(u.Path, board.prefix), "/")
	if token == "" || strings.Contains(token, "/") || (board.provider == sources.Workable && strings.EqualFold(token, "j")) {
		return "", "", "", errors.New("candidate must address exactly one board token")
	}
	if _, err := sources.NewID(board.provider, token); err != nil {
		return "", "", "", fmt.Errorf("candidate identity: %w", err)
	}
	return board.provider, strings.ToLower(token), board.apiHost, nil
}

func validateBoardURL(u *url.URL) (boardHost, string, error) {
	if u.Scheme != "https" {
		return boardHost{}, "", errors.New("candidate must use https")
	}
	if u.User != nil {
		return boardHost{}, "", errors.New("candidate must not carry user info")
	}
	if u.Port() != "" {
		return boardHost{}, "", errors.New("candidate must not carry a port")
	}
	host := strings.ToLower(u.Hostname())
	if net.ParseIP(host) != nil {
		return boardHost{}, "", errors.New("candidate must not be an IP literal")
	}
	if strings.Contains(u.Host, "%") {
		return boardHost{}, "", errors.New("candidate host must not be percent-encoded")
	}
	board, ok := boardHosts[host]
	if !ok {
		return boardHost{}, "", fmt.Errorf("host %q is not a supported board", host)
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return boardHost{}, "", errors.New("candidate must not carry a query or fragment")
	}
	if strings.Contains(u.EscapedPath(), "%") {
		return boardHost{}, "", errors.New("candidate path must not be percent-encoded")
	}
	return board, host, nil
}

func splitProviderToken(candidate string) (sources.Provider, string, bool) {
	idx := strings.Index(candidate, ":")
	if idx <= 0 {
		return "", "", false
	}
	provider := sources.Provider(strings.ToLower(candidate[:idx]))
	switch provider {
	case sources.Greenhouse, sources.Lever, sources.Ashby, sources.Workable:
	default:
		return "", "", false
	}
	token := candidate[idx+1:]
	if token == "" || strings.ContainsAny(token, ":/") {
		return "", "", false
	}
	return provider, token, true
}
