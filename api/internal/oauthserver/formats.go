package oauthserver

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"
)

// RFC 6749 / @node-oauth/formats validators. The regexes mirror the original
// library exactly (all are anchored).
var (
	reVSChar    = regexp.MustCompile(`^[\x20-\x7E]+$`)
	reNChar     = regexp.MustCompile(`^[-._A-Za-z0-9]+$`)
	reNQSChar   = regexp.MustCompile(`^[\x20-\x21\x23-\x5B\x5D-\x7E]+$`)
	reURI       = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9+.-]+:`)
	reProfileID = regexp.MustCompile(`^[0-9a-f-]{36}$`)
	reResource  = regexp.MustCompile(`^/api/profiles/([^/]+)/mcp$`)
	reSlashes   = regexp.MustCompile(`/+`)
	reSpace     = regexp.MustCompile(`\s+`)
)

// IsVSChar reports whether s is printable ASCII (RFC 6749 VSCHAR).
func IsVSChar(s string) bool { return reVSChar.MatchString(s) }

// IsNChar reports whether s matches the library's NCHAR rule.
func IsNChar(s string) bool { return reNChar.MatchString(s) }

// IsNQSChar reports whether s matches the library's NQSCHAR rule.
func IsNQSChar(s string) bool { return reNQSChar.MatchString(s) }

// IsURI reports whether s starts with a URI scheme.
func IsURI(s string) bool { return reURI.MatchString(s) }

// IsProfileID reports whether s looks like a (dash-formatted) profile id, using
// the same loose check as the original middleware (^[0-9a-f-]{36}$).
func IsProfileID(s string) bool { return reProfileID.MatchString(s) }

// IsUUID reports whether s is a canonical lowercase UUIDv4-style identifier.
var reUUID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// IsUUID reports whether s is a canonical lowercase UUID.
func IsUUID(s string) bool { return reUUID.MatchString(s) }

// parseScope mirrors parseScope() from the oauth2-server library. The second
// return value reports whether a scope was supplied at all (undefined vs. "").
func parseScope(raw string, present bool) ([]string, *OAuthError) {
	if !present {
		return nil, nil
	}
	trimmed := strings.TrimSpace(raw)
	if !IsNQSChar(trimmed) {
		return nil, newOAuthError("invalid_scope", "Invalid parameter: `scope`", 400)
	}
	return reSpace.Split(trimmed, -1), nil
}

// validateScope mirrors model.validateScope: no allow-list, pass-through.
// A string is returned as-is, an absent scope becomes an empty slice.
func validateScope(scope string) any {
	if scope == "" {
		return []string{}
	}
	return scope
}

// NormalizeRedirectURI mirrors normalizeRedirectUri() in handlers/oauth.ts:
// fragments dropped, query parameters sorted then re-encoded, duplicate path
// slashes collapsed and default ports removed.
func NormalizeRedirectURI(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Opaque != "" {
		return raw
	}
	u.Fragment = ""
	u.RawFragment = ""
	u.Path = reSlashes.ReplaceAllString(u.Path, "/")
	u.RawPath = ""
	host := u.Hostname()
	if u.User == nil {
		host = strings.ToLower(host)
	}
	if port := u.Port(); port != "" &&
		!((u.Scheme == "https" && port == "443") || (u.Scheme == "http" && port == "80")) {
		host += ":" + port
	}
	u.Host = host

	type pair struct{ k, v string }
	pairs := []pair{}
	for _, part := range strings.Split(u.RawQuery, "&") {
		if part == "" {
			continue
		}
		k := part
		v := ""
		if i := strings.IndexByte(part, '='); i >= 0 {
			k, v = part[:i], part[i+1:]
		}
		dk, err := url.QueryUnescape(k)
		if err != nil {
			dk = k
		}
		dv, err := url.QueryUnescape(v)
		if err != nil {
			dv = v
		}
		pairs = append(pairs, pair{dk, dv})
	}
	sort.SliceStable(pairs, func(i, j int) bool {
		return pairs[i].k+","+pairs[i].v < pairs[j].k+","+pairs[j].v
	})
	encoded := make([]string, 0, len(pairs))
	for _, p := range pairs {
		encoded = append(encoded, EncodeURIComponent(p.k)+"="+EncodeURIComponent(p.v))
	}
	u.RawQuery = strings.Join(encoded, "&")
	return u.String()
}

// CreateCanonicalURI mirrors createCanonicalUri() from the Node.js utils.
func CreateCanonicalURI(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" {
		return raw
	}
	u.Scheme = strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	if port := u.Port(); port != "" {
		host += ":" + port
	}
	u.Host = host
	if u.Path == "/" {
		u.Path = ""
	}
	u.Fragment = ""
	u.RawFragment = ""
	return u.String()
}

// ProfileIDFromResource validates an RFC 8707 resource indicator and extracts
// the profile id from its path. The original ignores scheme and host.
func ProfileIDFromResource(resource string) (string, bool, bool) {
	u, err := url.Parse(resource)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", false, false
	}
	m := reResource.FindStringSubmatch(u.Path)
	if m == nil {
		return "", true, false
	}
	return m[1], true, true
}

// EncodeURIComponent mimics encodeURIComponent: ALPHA / DIGIT / - _ . ! ~ * ' ( )
// are left alone, everything else is percent-encoded as UTF-8.
func EncodeURIComponent(s string) string {
	const upperhex = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' ||
			c == '-' || c == '_' || c == '.' || c == '!' || c == '~' || c == '*' || c == '\'' || c == '(' || c == ')' {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(upperhex[c>>4])
		b.WriteByte(upperhex[c&0x0f])
	}
	return b.String()
}

// buildRedirect appends code/state (or error/error_description/state) to a
// redirect URI the same way Node's url.format(querystring.stringify(...)) does.
func buildRedirect(redirectURI string, params [][2]string) (string, error) {
	u, err := url.Parse(redirectURI)
	if err != nil {
		return "", err
	}
	existing := [][2]string{}
	if u.RawQuery != "" {
		for _, part := range strings.Split(u.RawQuery, "&") {
			if part == "" {
				continue
			}
			k := part
			v := ""
			if i := strings.IndexByte(part, '='); i >= 0 {
				k, v = part[:i], part[i+1:]
			}
			dk, err1 := url.QueryUnescape(k)
			if err1 != nil {
				dk = k
			}
			dv, err2 := url.QueryUnescape(v)
			if err2 != nil {
				dv = v
			}
			existing = append(existing, [2]string{dk, dv})
		}
	}
	index := map[string]int{}
	for i, p := range existing {
		index[p[0]] = i
	}
	for _, p := range params {
		if i, ok := index[p[0]]; ok {
			existing[i][1] = p[1]
			continue
		}
		index[p[0]] = len(existing)
		existing = append(existing, p)
	}
	parts := make([]string, 0, len(existing))
	for _, p := range existing {
		parts = append(parts, EncodeURIComponent(p[0])+"="+EncodeURIComponent(p[1]))
	}
	u.RawQuery = strings.Join(parts, "&")
	u.Fragment = ""
	u.RawFragment = ""
	return u.String(), nil
}

// RandomUUID returns a random RFC 4122 version 4 UUID.
func RandomUUID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "00000000-0000-4000-8000-000000000000"
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	h := hex.EncodeToString(b)
	return fmt.Sprintf("%s-%s-%s-%s-%s", h[0:8], h[8:12], h[12:16], h[16:20], h[20:32])
}
