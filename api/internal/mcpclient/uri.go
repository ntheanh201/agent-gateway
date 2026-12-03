package mcpclient

import (
	"net/url"
	"strings"
)

// CanonicalURI implements src/utils.ts createCanonicalUri: lowercase scheme and
// host, drop the fragment, and drop a trailing slash only when the path is "/".
// On parse failure the input is returned unchanged.
func CanonicalURI(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	if u.Scheme == "" || u.Host == "" {
		return raw
	}
	u.Scheme = strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if port != "" {
		u.Host = host + ":" + port
	} else {
		u.Host = host
	}
	u.Fragment = ""
	u.RawFragment = ""
	out := u.String()
	if strings.HasSuffix(out, "/") && u.Path == "/" {
		out = strings.TrimSuffix(out, "/")
	}
	return out
}
