// Package a2a holds what the gateway needs to talk to agents other teams run:
// an HTTP client guarded against server-side request forgery, and reading and
// rewriting Agent Cards (A2A 1.0 and 0.3).
package a2a

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"
)

// ErrBlockedAddress is returned for a destination the gateway refuses to reach.
var ErrBlockedAddress = errors.New("address is private or reserved and the host is not in A2A_ALLOW_INTERNAL_HOSTS")

var errRedirect = errors.New("redirect to another host refused")

// reserved are ranges that netip does not classify as private.
var reserved = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("2002::/16"),
}

func public(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return false
	}
	return !slices.ContainsFunc(reserved, func(p netip.Prefix) bool { return p.Contains(ip) })
}

// ValidateURL checks the form of an agent URL. The address is checked when it
// is dialled.
func ValidateURL(raw string) error {
	u, err := url.Parse(raw)
	switch {
	case err != nil || u.Host == "" || u.Hostname() == "":
		return errors.New("must be an absolute URL")
	case u.Scheme != "http" && u.Scheme != "https":
		return errors.New("must use http or https")
	case u.User != nil:
		return errors.New("must not contain credentials")
	case u.Fragment != "":
		return errors.New("must not contain a fragment")
	}
	return nil
}

// NewTransport dials only public addresses, unless the host as written in the
// URL (host or host:port) is listed by allow, or the resolved address falls in
// a CIDR prefix listed by allow (for example 10.0.0.0/8). The address that was
// checked is the one dialled, so a second DNS answer cannot change it. No proxy
// is used.
func NewTransport(allow func() []string) *http.Transport {
	dialer := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
	return &http.Transport{
		Proxy:               nil,
		MaxIdleConnsPerHost: 8,
		IdleConnTimeout:     60 * time.Second,
		TLSHandshakeTimeout: 5 * time.Second,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, err
			}
			entries := allow()
			listed := slices.ContainsFunc(entries, func(entry string) bool {
				return strings.EqualFold(entry, host) || strings.EqualFold(entry, address)
			})
			var prefixes []netip.Prefix
			for _, entry := range entries {
				if p, err := netip.ParsePrefix(entry); err == nil {
					prefixes = append(prefixes, p.Masked())
				}
			}
			ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
			if err != nil {
				return nil, fmt.Errorf("cannot resolve %s", host)
			}
			last := fmt.Errorf("cannot resolve %s", host)
			for _, ip := range ips {
				ip = ip.Unmap()
				inPrefix := slices.ContainsFunc(prefixes, func(p netip.Prefix) bool { return p.Contains(ip) })
				if ip.IsUnspecified() || ip.IsMulticast() || (!listed && !inPrefix && !public(ip)) {
					last = fmt.Errorf("%s: %w", host, ErrBlockedAddress)
					continue
				}
				conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
				if err == nil {
					return conn, nil
				}
				last = err
			}
			return nil, last
		},
	}
}

// CheckRedirect is sameHostRedirects for callers outside the package (the
// OpenAPI spec fetcher): follow at most three redirects, all to the first host.
func CheckRedirect(req *http.Request, via []*http.Request) error {
	return sameHostRedirects(req, via)
}

// sameHostRedirects follows at most three redirects, all to the first host.
func sameHostRedirects(req *http.Request, via []*http.Request) error {
	first := via[0].URL
	if len(via) > 3 || !strings.EqualFold(req.URL.Host, first.Host) ||
		(req.URL.Scheme != first.Scheme && req.URL.Scheme != "https") {
		return errRedirect
	}
	return nil
}
