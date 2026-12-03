package tasks

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"net/url"
	"strings"
	"time"

	"mcp-relay/api/internal/config"
	"mcp-relay/api/internal/httpx"
	"mcp-relay/api/internal/security"
)

// WebhookSigner generates and verifies signed task-invocation webhook URLs.
//
// The scheme matches the Node implementation exactly:
//
//	urlString = String(new URL("/api/webhooks/<user>/<task>", CORS_ORIGIN))
//	            with searchParams appended in order: username, nonce, [expiresAt]
//	sig       = base64url(HMAC-SHA256(IRON_SECRET, urlString))
//	url       = urlString + "&sig=" + sig
//
// The nonce is not stored server-side, so signed URLs are replayable until
// they expire (or forever when no expiry was requested). This is preserved
// behaviour.
type WebhookSigner struct {
	CORSOrigin string
	IronSecret string
	Now        func() time.Time
	Nonce      func() (string, error)
}

// NewWebhookSigner builds a signer from configuration.
func NewWebhookSigner(cfg *config.Config) *WebhookSigner {
	return &WebhookSigner{
		CORSOrigin: cfg.CORSOrigin,
		IronSecret: cfg.IronSecret,
		Now:        time.Now,
		Nonce: func() (string, error) {
			b, err := security.RandomBytes(16)
			if err != nil {
				return "", err
			}
			return base64.RawURLEncoding.EncodeToString(b), nil
		},
	}
}

// CreateSignedURL builds the signed webhook URL. expiresAt is nil when no
// (or a zero) expiresIn was requested.
func (s *WebhookSigner) CreateSignedURL(username, taskName string, expiresIn *float64) (string, *string) {
	nonce := ""
	if s.Nonce != nil {
		nonce, _ = s.Nonce()
	}

	params := []string{
		"username=" + formEncode(username),
		"nonce=" + formEncode(nonce),
	}
	var expiresAt *string
	if expiresIn != nil && *expiresIn != 0 {
		now := time.Now
		if s.Now != nil {
			now = s.Now
		}
		ms := int64(*expiresIn * 1000)
		iso := httpx.ISOString(now().Add(time.Duration(ms) * time.Millisecond))
		expiresAt = &iso
		params = append(params, "expiresAt="+formEncode(iso))
	}

	urlString := s.origin() + "/api/webhooks/" + nodePathEncode(username) + "/" + nodePathEncode(taskName) +
		"?" + strings.Join(params, "&")
	sig := s.Signature(urlString)
	return urlString + "&sig=" + sig, expiresAt
}

// Signature returns the base64url HMAC of the URL string.
func (s *WebhookSigner) Signature(urlToVerify string) string {
	mac := hmac.New(sha256.New, []byte(s.IronSecret))
	_, _ = mac.Write([]byte(urlToVerify))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// VerifyRequestURL reconstructs the URL covered by the signature from the
// incoming request URI (path + query), removing the `sig` parameter and
// re-encoding exactly like URLSearchParams does.
func (s *WebhookSigner) VerifyRequestURL(requestURI string) (urlToVerify, sig string, ok bool) {
	full := s.CORSOrigin + requestURI
	u, err := url.Parse(full)
	if err != nil {
		return "", "", false
	}

	pairs := parseOrderedQuery(u.RawQuery)
	encoded := make([]string, 0, len(pairs))
	for _, pair := range pairs {
		if pair.name == "sig" {
			if sig == "" {
				sig = pair.value
			}
			continue
		}
		encoded = append(encoded, formEncode(pair.name)+"="+formEncode(pair.value))
	}

	path := u.EscapedPath()
	if path == "" {
		path = "/"
	}
	urlToVerify = normalizedOrigin(u) + path
	if len(encoded) > 0 {
		urlToVerify += "?" + strings.Join(encoded, "&")
	}
	return urlToVerify, sig, true
}

// VerifySignature reports whether the request URI carries a valid signature.
func (s *WebhookSigner) VerifySignature(requestURI string) bool {
	urlToVerify, provided, ok := s.VerifyRequestURL(requestURI)
	if !ok || provided == "" {
		return false
	}
	expected := s.Signature(urlToVerify)
	return security.SecureEqual(provided, expected)
}

func (s *WebhookSigner) origin() string {
	u, err := url.Parse(s.CORSOrigin)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return strings.TrimRight(s.CORSOrigin, "/")
	}
	return normalizedOrigin(u)
}

// normalizedOrigin renders scheme://host like the WHATWG URL serializer,
// dropping default ports and lowercasing the host.
func normalizedOrigin(u *url.URL) string {
	return u.Scheme + "://" + normalizeHost(u)
}

func normalizeHost(u *url.URL) string {
	host := strings.ToLower(u.Hostname())
	if strings.Contains(u.Host, "[") {
		host = "[" + host + "]"
	}
	port := u.Port()
	if port == "" {
		return host
	}
	if (u.Scheme == "https" && port == "443") || (u.Scheme == "http" && port == "80") {
		return host
	}
	return host + ":" + port
}

type orderedParam struct{ name, value string }

// parseOrderedQuery splits a raw query string preserving order and decoding
// values the way URLSearchParams does ('+' is a space).
func parseOrderedQuery(raw string) []orderedParam {
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, "&")
	out := make([]orderedParam, 0, len(parts))
	for _, part := range parts {
		if part == "" {
			continue
		}
		name, value := part, ""
		if i := strings.IndexByte(part, '='); i >= 0 {
			name, value = part[:i], part[i+1:]
		}
		decodedName, err := url.QueryUnescape(name)
		if err != nil {
			decodedName = name
		}
		decodedValue, err := url.QueryUnescape(value)
		if err != nil {
			decodedValue = value
		}
		out = append(out, orderedParam{name: decodedName, value: decodedValue})
	}
	return out
}

const upperHex = "0123456789ABCDEF"

// formEncode serializes a string exactly like URLSearchParams / the
// application/x-www-form-urlencoded serializer (space -> '+', unreserved set is
// [A-Za-z0-9*-._]).
func formEncode(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == ' ':
			b.WriteByte('+')
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9',
			c == '*', c == '-', c == '.', c == '_':
			b.WriteByte(c)
		default:
			b.WriteByte('%')
			b.WriteByte(upperHex[c>>4])
			b.WriteByte(upperHex[c&0x0f])
		}
	}
	return b.String()
}

// nodePathEncode percent-encodes a path segment the way the WHATWG URL parser
// does for special schemes (keeps sub-delims and ':', '@', '/'; encodes space
// as %20 and non-ASCII as UTF-8 percent escapes).
func nodePathEncode(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
			b.WriteByte(c)
		case strings.IndexByte("-._~!$&'()*+,;=:@/", c) >= 0:
			b.WriteByte(c)
		case c == '%' && i+2 < len(s) && isHex(s[i+1]) && isHex(s[i+2]):
			b.WriteByte(c)
		default:
			b.WriteByte('%')
			b.WriteByte(upperHex[c>>4])
			b.WriteByte(upperHex[c&0x0f])
		}
	}
	return b.String()
}

func isHex(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}
