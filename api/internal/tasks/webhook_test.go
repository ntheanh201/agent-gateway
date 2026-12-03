package tasks_test

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"mcp-relay/api/internal/tasks"
)

func fixedSigner() *tasks.WebhookSigner {
	now := func() time.Time { return time.Date(2025, 12, 31, 23, 0, 0, 0, time.UTC) }
	return &tasks.WebhookSigner{
		CORSOrigin: "https://api.example.com",
		IronSecret: "test-iron-secret-32-characters-abc",
		Now:        now,
		Nonce:      func() (string, error) { return "abc123", nil },
	}
}

// Spec §8.2 golden test vector.
func TestCreateSignedURLGolden(t *testing.T) {
	signer := fixedSigner()
	expiresIn := 3600.0
	signedURL, expiresAt := signer.CreateSignedURL("alice", "daily-report", &expiresIn)

	wantURL := "https://api.example.com/api/webhooks/alice/daily-report?username=alice&nonce=abc123&expiresAt=2026-01-01T00%3A00%3A00.000Z&sig=Bo0oV44hFAnWiBEiWN4N9MOMXuWKldyFCThMgovypd4"
	if signedURL != wantURL {
		t.Fatalf("signed URL mismatch\n got: %s\nwant: %s", signedURL, wantURL)
	}
	if expiresAt == nil || *expiresAt != "2026-01-01T00:00:00.000Z" {
		t.Fatalf("expiresAt = %v", expiresAt)
	}
}

func TestCreateSignedURLWithoutExpiry(t *testing.T) {
	signer := fixedSigner()
	signedURL, expiresAt := signer.CreateSignedURL("alice", "daily-report", nil)
	if expiresAt != nil {
		t.Fatalf("expected nil expiresAt, got %v", *expiresAt)
	}
	wantPrefix := "https://api.example.com/api/webhooks/alice/daily-report?username=alice&nonce=abc123&sig="
	if !strings.HasPrefix(signedURL, wantPrefix) {
		t.Fatalf("unexpected URL %s", signedURL)
	}
	// sig is base64url without padding.
	sig := strings.TrimPrefix(signedURL, wantPrefix)
	if len(sig) != 43 || strings.Contains(sig, "=") {
		t.Fatalf("unexpected signature %q", sig)
	}
	if !signer.VerifySignature("/api/webhooks/alice/daily-report?username=alice&nonce=abc123&sig=" + url.QueryEscape(sig)) {
		t.Fatal("signature did not verify")
	}
}

func TestVerifySignatureRoundTrip(t *testing.T) {
	signer := fixedSigner()
	expiresIn := 3600.0
	signedURL, _ := signer.CreateSignedURL("alice", "daily-report", &expiresIn)
	parsed, err := url.Parse(signedURL)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if !signer.VerifySignature(parsed.RequestURI()) {
		t.Fatal("expected signature to verify")
	}

	// Signature covers the whole URL: changing the expiry invalidates it.
	tampered := strings.Replace(parsed.RequestURI(), "2026-01-01T00%3A00%3A00.000Z", "2027-01-01T00%3A00%3A00.000Z", 1)
	if signer.VerifySignature(tampered) {
		t.Fatal("tampered expiry verified")
	}

	// Reordered query parameters produce a different signed string.
	reordered := "/api/webhooks/alice/daily-report?nonce=abc123&username=alice&expiresAt=2026-01-01T00%3A00%3A00.000Z&sig=" +
		signer.Signature("https://api.example.com/api/webhooks/alice/daily-report?username=alice&nonce=abc123&expiresAt=2026-01-01T00%3A00%3A00.000Z")
	if signer.VerifySignature(reordered) {
		t.Fatal("reordered parameters verified")
	}

	// Extra parameters invalidate the signature.
	extra := parsed.RequestURI() + "&extra=1"
	if signer.VerifySignature(extra) {
		t.Fatal("extra parameter verified")
	}
}

func TestVerifySignatureNormalizesEncoding(t *testing.T) {
	signer := fixedSigner()
	// A raw ':' in the query is re-encoded to %3A by URLSearchParams, so the
	// signature still verifies.
	urlToVerify := "https://api.example.com/api/webhooks/alice/daily-report?username=alice&nonce=abc123&expiresAt=2026-01-01T00%3A00%3A00.000Z"
	sig := signer.Signature(urlToVerify)
	raw := "/api/webhooks/alice/daily-report?username=alice&nonce=abc123&expiresAt=2026-01-01T00:00:00.000Z&sig=" + sig
	if !signer.VerifySignature(raw) {
		t.Fatal("expected normalized signature to verify")
	}
}

func TestWebhookValidatorDecisionTable(t *testing.T) {
	publicLookup := func(ctx context.Context, host string) ([]string, error) {
		return []string{"93.184.216.34"}, nil
	}
	internalLookup := func(ctx context.Context, host string) ([]string, error) {
		return []string{"10.0.0.5"}, nil
	}
	failingLookup := func(ctx context.Context, host string) ([]string, error) {
		return nil, errors.New("no such host")
	}

	tests := []struct {
		name    string
		url     string
		allowed []string
		lookup  tasks.DNSLookup
		want    string
	}{
		{"public https", "https://example.com/hook", nil, publicLookup, ""},
		{"public http", "http://example.com/hook", nil, publicLookup, ""},
		{"non-standard port", "http://example.com:8080/hook", nil, publicLookup, "Webhook URL blocked: non-standard port not allowed (8080)"},
		{"raw ipv4", "http://127.0.0.1/hook", nil, publicLookup, "Webhook URL blocked: raw IP addresses not allowed (127.0.0.1)"},
		{"metadata ip", "http://169.254.169.254/latest/meta-data", nil, publicLookup, "Webhook URL blocked: raw IP addresses not allowed (169.254.169.254)"},
		{"raw ipv6", "http://[::1]/hook", nil, publicLookup, "Webhook URL blocked: raw IP addresses not allowed ([::1])"},
		{"bare domain", "http://localhost/hook", nil, publicLookup, "Webhook URL blocked: bare domain without TLD not allowed (localhost)"},
		{"local domain", "http://svc.local/hook", nil, publicLookup, "Webhook URL blocked: .local domains not allowed (svc.local)"},
		{"bad protocol", "ftp://example.com/x", nil, publicLookup, "Webhook URL must use HTTP or HTTPS protocol"},
		{"internal resolution", "https://internal.example.com/hook", nil, internalLookup, "Webhook URL blocked: internal.example.com resolves to internal IP address (10.0.0.5)"},
		{"dns failure", "https://nope.invalid/hook", nil, failingLookup, "Webhook URL blocked: DNS resolution failed for nope.invalid"},
		{"glob allowlist", "https://internal.example.com/hook", []string{"*.example.com"}, internalLookup, ""},
		{"wildcard allowlist", "http://127.0.0.1:9000/hook", []string{"*"}, internalLookup, ""},
		{"ip prefix allowlist", "http://192.168.1.100/hook", []string{"192.168.1."}, publicLookup, ""},
		{"port allowlist allows non-standard port", "http://example.com:8080/hook", []string{"example.com:8080"}, internalLookup, ""},
		{"port allowlist mismatch", "http://example.com:9090/hook", []string{"example.com:8080"}, internalLookup, "Webhook URL blocked: non-standard port not allowed (9090)"},
		{"allowlist match grants non-standard port", "http://example.com:8080/hook", []string{"example.com"}, internalLookup, ""},
		{"invalid format", "not a url", nil, publicLookup, "Invalid webhook URL format"},
		{"empty host", "http://", nil, publicLookup, "Invalid webhook URL format"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			validator := &tasks.WebhookValidator{AllowedInternal: tc.allowed, Lookup: tc.lookup}
			if got := validator.ValidateURL(context.Background(), tc.url); got != tc.want {
				t.Fatalf("ValidateURL(%s) = %q, want %q", tc.url, got, tc.want)
			}
		})
	}
}

func TestWebhookValidatorHostnameTooLong(t *testing.T) {
	host := strings.Repeat("a", 255) + ".com"
	validator := &tasks.WebhookValidator{Lookup: func(context.Context, string) ([]string, error) {
		return []string{"93.184.216.34"}, nil
	}}
	if got := validator.ValidateURL(context.Background(), "http://"+host+"/x"); got != "Webhook URL blocked: hostname too long (259 chars)" {
		t.Fatalf("unexpected message %q", got)
	}
}

func TestValidateWebhookURLFormat(t *testing.T) {
	if ok, _ := tasks.ValidateWebhookURLFormat("https://example.com/hook"); !ok {
		t.Fatal("expected valid")
	}
	if ok, msg := tasks.ValidateWebhookURLFormat("ftp://example.com/x"); ok || msg != "Webhook URL must use HTTP or HTTPS protocol" {
		t.Fatalf("unexpected result ok=%v msg=%q", ok, msg)
	}
	if ok, msg := tasks.ValidateWebhookURLFormat("nope"); ok || msg != "Invalid webhook URL format" {
		t.Fatalf("unexpected result ok=%v msg=%q", ok, msg)
	}
}
