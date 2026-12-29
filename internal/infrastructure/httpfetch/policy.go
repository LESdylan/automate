package httpfetch

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
)

var (
	errBlockedAddress  = errors.New("httpfetch: address blocked")
	errBlockedRedirect = errors.New("httpfetch: redirect blocked")
)

func hostKey(host string) string {
	host = strings.ToLower(strings.TrimSpace(host))
	if name, _, err := net.SplitHostPort(host); err == nil {
		return name
	}
	return strings.Trim(host, "[]")
}

func blockedIP(ip net.IP) bool {
	return ip.IsLoopback() ||
		ip.IsPrivate() ||
		ip.IsLinkLocalUnicast() ||
		ip.IsMulticast() ||
		ip.IsUnspecified()
}

func guardAddress(address string) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		host = address
	}
	ip := net.ParseIP(host)
	if ip == nil || blockedIP(ip) {
		return fmt.Errorf("%w: %s", errBlockedAddress, address)
	}
	return nil
}

func guardControl(_, address string, _ syscall.RawConn) error {
	return guardAddress(address)
}

func (c *Client) schemeAllowed(scheme string) bool {
	switch strings.ToLower(scheme) {
	case "https":
		return true
	case "http":
		return c.cfg.AllowPrivateNetworks
	default:
		return false
	}
}

func (c *Client) hostAllowed(host string) bool {
	_, ok := c.allowed[hostKey(host)]
	return ok
}

func (c *Client) parseTarget(raw string) (*url.URL, error) {
	target, err := url.Parse(raw)
	if err != nil {
		return nil, Error{Kind: Malformed, Err: err}
	}
	if target.Hostname() == "" {
		return nil, Error{Kind: Malformed, Err: fmt.Errorf("url %q has no host", raw)}
	}
	if !c.schemeAllowed(target.Scheme) {
		return nil, Error{Kind: Blocked, Err: fmt.Errorf("scheme %q is not allowed", target.Scheme)}
	}
	if !c.hostAllowed(target.Hostname()) {
		return nil, Error{Kind: Blocked, Err: fmt.Errorf("host %q is not allowed", target.Hostname())}
	}
	return target, nil
}

func (c *Client) checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) == 0 {
		return nil
	}
	if len(via) > c.cfg.MaxRedirects {
		return fmt.Errorf("%w: more than %d redirects", errBlockedRedirect, c.cfg.MaxRedirects)
	}
	if hostKey(req.URL.Hostname()) != hostKey(via[0].URL.Hostname()) {
		return fmt.Errorf("%w: host %q differs from %q", errBlockedRedirect, req.URL.Hostname(), via[0].URL.Hostname())
	}
	if !c.schemeAllowed(req.URL.Scheme) || !c.hostAllowed(req.URL.Hostname()) {
		return fmt.Errorf("%w: target %q is not allowed", errBlockedRedirect, req.URL)
	}
	return nil
}

func classifyTransport(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return Error{Kind: Canceled, Err: err}
	}
	if errors.Is(err, errBlockedAddress) || errors.Is(err, errBlockedRedirect) {
		return Error{Kind: Blocked, Err: err}
	}
	return Error{Kind: Transient, Err: err}
}
