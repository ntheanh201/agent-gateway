package tasks

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"strings"

	"mcp-relay/api/internal/config"
)

// blockedInternalPrefixes mirrors BLOCKLIST_INTERNAL_IPS in
// task-chain-validation.ts.
var blockedInternalPrefixes = []netip.Prefix{
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("fc00::/7"),
	netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("fe80::/10"),
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("::1/128"),
	netip.MustParsePrefix("224.0.0.0/4"),
	netip.MustParsePrefix("ff00::/8"),
	netip.MustParsePrefix("0.0.0.0/32"),
	netip.MustParsePrefix("::/128"),
}

// DNSLookup resolves a hostname to addresses (first answer wins, like
// dns.lookup).
type DNSLookup func(ctx context.Context, host string) ([]string, error)

// WebhookValidator performs the request-time SSRF validation for output
// webhooks. The check order (allowlist → raw IP → bare domain → .local →
// port → hostname length → DNS) is preserved from the Node implementation.
type WebhookValidator struct {
	AllowedInternal []string
	Lookup          DNSLookup
	Log             *slog.Logger
}

// NewWebhookValidator builds a validator from configuration.
func NewWebhookValidator(cfg *config.Config, log *slog.Logger) *WebhookValidator {
	return &WebhookValidator{
		AllowedInternal: cfg.WebhookPolicyAllowInternal,
		Lookup: func(ctx context.Context, host string) ([]string, error) {
			return net.DefaultResolver.LookupHost(ctx, host)
		},
		Log: log,
	}
}

// ValidateURL validates a webhook URL for SSRF safety. It returns the exact
// user-facing error message or "" when allowed.
func (v *WebhookValidator) ValidateURL(ctx context.Context, rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "Invalid webhook URL format"
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "Webhook URL must use HTTP or HTTPS protocol"
	}

	hostname := webhookHostname(u)
	port := webhookURLPort(u)

	// Wildcard allowlist disables every check.
	for _, pattern := range v.AllowedInternal {
		if pattern == "*" {
			if v.Log != nil {
				v.Log.Warn("webhook validation bypassed with wildcard allowlist", "url", rawURL, "hostname", hostname)
			}
			return ""
		}
	}
	for _, pattern := range v.AllowedInternal {
		if matchesAllowPattern(hostname, port, pattern) {
			if v.Log != nil {
				v.Log.Info("webhook allowed via allowlist", "url", rawURL, "hostname", hostname, "port", port, "pattern", pattern)
			}
			return ""
		}
	}

	if isRawIPAddress(hostname) {
		return fmt.Sprintf("Webhook URL blocked: raw IP addresses not allowed (%s)", hostname)
	}
	if !hasTLD(hostname) {
		return fmt.Sprintf("Webhook URL blocked: bare domain without TLD not allowed (%s)", hostname)
	}
	if strings.HasSuffix(strings.ToLower(hostname), ".local") {
		return fmt.Sprintf("Webhook URL blocked: .local domains not allowed (%s)", hostname)
	}
	if port != "80" && port != "443" {
		return fmt.Sprintf("Webhook URL blocked: non-standard port not allowed (%s)", port)
	}
	if len(hostname) >= 255 {
		return fmt.Sprintf("Webhook URL blocked: hostname too long (%d chars)", len(hostname))
	}

	lookup := v.Lookup
	if lookup == nil {
		lookup = func(ctx context.Context, host string) ([]string, error) {
			return net.DefaultResolver.LookupHost(ctx, host)
		}
	}
	addrs, err := lookup(ctx, strings.Trim(hostname, "[]"))
	if err != nil || len(addrs) == 0 {
		return fmt.Sprintf("Webhook URL blocked: DNS resolution failed for %s", hostname)
	}
	resolved := addrs[0]
	if isBlockedIPAddress(resolved) {
		return fmt.Sprintf("Webhook URL blocked: %s resolves to internal IP address (%s)", hostname, resolved)
	}
	if v.Log != nil {
		v.Log.Info("webhook URL validated successfully", "url", rawURL, "hostname", hostname, "resolved_ip", resolved, "port", port)
	}
	return ""
}

// isRawIPAddress matches isRawIPAddress: bracketed IPv6 is unwrapped first.
func isRawIPAddress(hostname string) bool {
	cleaned := strings.TrimSuffix(strings.TrimPrefix(hostname, "["), "]")
	return net.ParseIP(cleaned) != nil
}

// hasTLD matches hasTLD: raw IPs count as having a TLD, otherwise a non-empty
// label after the last dot is required.
func hasTLD(hostname string) bool {
	hostOnly := hostname
	if i := strings.IndexByte(hostOnly, ':'); i >= 0 {
		hostOnly = hostOnly[:i]
	}
	if isRawIPAddress(hostOnly) {
		return true
	}
	if !strings.Contains(hostOnly, ".") {
		return false
	}
	parts := strings.Split(hostOnly, ".")
	return parts[len(parts)-1] != ""
}

func isBlockedIPAddress(address string) bool {
	addr, err := netip.ParseAddr(strings.Trim(address, "[]"))
	if err != nil {
		return false
	}
	if addr.Is4In6() {
		addr = addr.Unmap()
	}
	for _, prefix := range blockedInternalPrefixes {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

type allowPattern struct {
	hostname string
	port     string
	hasPort  bool
}

// parseAllowPattern mirrors the Node helper: supports "host", "host:port",
// "[v6]:port" and glob/prefix patterns.
func parseAllowPattern(pattern string) allowPattern {
	if strings.HasPrefix(pattern, "[") {
		if i := strings.Index(pattern, "]"); i > 0 {
			host := pattern[1:i]
			rest := pattern[i+1:]
			if strings.HasPrefix(rest, ":") {
				return allowPattern{hostname: host, port: rest[1:], hasPort: true}
			}
			return allowPattern{hostname: host}
		}
	}
	if i := strings.LastIndexByte(pattern, ':'); i > 0 {
		possiblePort := pattern[i+1:]
		if isAllDigits(possiblePort) {
			return allowPattern{hostname: pattern[:i], port: possiblePort, hasPort: true}
		}
	}
	return allowPattern{hostname: pattern}
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// matchesAllowPattern mirrors matchesAllowPattern, including its documented
// looseness (startsWith matching grants non-standard ports before the port
// check and matches lookalike hostnames).
func matchesAllowPattern(hostname, port, pattern string) bool {
	parsed := parseAllowPattern(pattern)
	patternHost := strings.ToLower(parsed.hostname)
	testHost := strings.ToLower(hostname)

	if parsed.hasPort && parsed.port != port {
		return false
	}
	if testHost == patternHost {
		return true
	}
	if strings.Contains(patternHost, "*") {
		re, err := regexp.Compile("^" + strings.ReplaceAll(regexp.QuoteMeta(patternHost), `\*`, ".*") + "$")
		if err == nil && re.MatchString(testHost) {
			return true
		}
	}
	if strings.HasPrefix(testHost, patternHost) {
		return true
	}
	return false
}
