package a2a

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"
)

const card10 = `{"name":"planner","description":"d","version":"1","supportedInterfaces":[{"url":"http://planner.internal/a2a","protocolBinding":"JSONRPC","protocolVersion":"1.0"}],
 "capabilities":{"streaming":true,"pushNotifications":true,"extendedAgentCard":true},"defaultInputModes":["text/plain"],"defaultOutputModes":["text/plain"],
 "provider":{"organization":"Capacity","url":"http://x.example"},"signatures":[{"protected":"x","signature":"y"}],
 "securitySchemes":{"k":{"apiKeySecurityScheme":{"name":"x","location":"header"}}},
 "skills":[{"id":"plan","name":"Plan","description":"d","tags":["a"],"securityRequirements":[{}]}]}`

const card03 = `{"name":"legacy","description":"d","version":"1","protocolVersion":"0.3.0","url":"http://legacy.internal/rpc","preferredTransport":"JSONRPC",
 "additionalInterfaces":[{"url":"http://legacy.internal/rest","transport":"HTTP+JSON"}],"capabilities":{},"skills":[]}`

func TestParseAndRewrite(t *testing.T) {
	for _, tc := range []struct {
		raw    string
		legacy bool
		url    string
		n      int
	}{{card10, false, "http://planner.internal/a2a", 1}, {card03, true, "http://legacy.internal/rpc", 2}} {
		c, err := ParseCard([]byte(tc.raw))
		if err != nil {
			t.Fatal(err)
		}
		p, ok := c.Preferred()
		if !ok || c.Legacy != tc.legacy || p.URL != tc.url || p.ProtocolBinding != BindingJSONRPC || len(c.Interfaces) != tc.n {
			t.Fatalf("parsed %+v", c)
		}
		doc, err := Rewrite([]byte(tc.raw), "https://gw.example/a2a/x")
		if err != nil {
			t.Fatal(err)
		}
		out, _ := json.Marshal(doc)
		s := string(out)
		for _, gone := range []string{"internal", "signatures\":[", "apiKeySecurityScheme", "extendedAgentCard", `"pushNotifications":true`, "securityRequirements\":[{}]"} {
			if strings.Contains(s, gone) {
				t.Errorf("rewritten card still has %q: %s", gone, s)
			}
		}
		for _, want := range []string{`"supportedInterfaces":[{"url":"https://gw.example/a2a/x","protocolBinding":"JSONRPC"`, ExtensionURI, "gatewayAgentKey"} {
			if !strings.Contains(s, want) {
				t.Errorf("rewritten card misses %q: %s", want, s)
			}
		}
		if tc.legacy != (doc["url"] == "https://gw.example/a2a/x") {
			t.Errorf("top-level url: %v", doc["url"])
		}
		if !tc.legacy && (doc["provider"] == nil || !strings.Contains(s, `"signaturesRemoved":true`)) {
			t.Errorf("provider or signature note: %s", s)
		}
	}
	for _, bad := range []string{``, `[]`, `{"name":"x"}`, `{"url":"http://a"}`} {
		if _, err := ParseCard([]byte(bad)); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestPublicAddresses(t *testing.T) {
	for _, ip := range []string{"127.0.0.1", "::1", "10.1.2.3", "172.16.0.1", "192.168.1.1", "169.254.169.254", "100.64.0.1",
		"0.0.0.0", "fd00::1", "fe80::1", "::ffff:127.0.0.1", "::ffff:10.0.0.1", "224.0.0.1", "255.255.255.255"} {
		if public(netip.MustParseAddr(ip)) {
			t.Errorf("%s treated as public", ip)
		}
	}
	for _, ip := range []string{"1.1.1.1", "2606:4700::1111"} {
		if !public(netip.MustParseAddr(ip)) {
			t.Errorf("%s treated as internal", ip)
		}
	}
}

func TestFetchCardGuards(t *testing.T) {
	var other *httptest.Server
	other = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(card10)) }))
	defer other.Close()
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			_, _ = w.Write([]byte(card10))
		case "/same":
			http.Redirect(w, r, "/ok", http.StatusFound)
		case "/other":
			http.Redirect(w, r, other.URL+"/ok", http.StatusFound)
		case "/big":
			_, _ = w.Write([]byte(`{"name":"x","url":"http://a","pad":"` + strings.Repeat("a", CardMaxBytes) + `"}`))
		case "/slow":
			select {
			case <-release:
			case <-r.Context().Done():
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	defer close(release)
	host := func(raw string) string { u, _ := url.Parse(raw); return u.Host }
	ctx := context.Background()

	if _, _, err := FetchCard(ctx, NewTransport(func() []string { return nil }), srv.URL+"/ok"); !errors.Is(err, ErrBlockedAddress) {
		t.Fatalf("loopback must be refused: %v", err)
	}
	// A listed host:port does not open other ports; the redirect is refused first.
	only := NewTransport(func() []string { return []string{host(srv.URL)} })
	if _, _, err := FetchCard(ctx, only, other.URL+"/ok"); !errors.Is(err, ErrBlockedAddress) {
		t.Fatalf("unlisted port: %v", err)
	}
	// A CIDR entry admits any host whose address is inside it; another range does not.
	if _, c, err := FetchCard(ctx, NewTransport(func() []string { return []string{"127.0.0.0/8"} }), srv.URL+"/ok"); err != nil || c.Name != "planner" {
		t.Fatalf("CIDR entry: %v", err)
	}
	if _, _, err := FetchCard(ctx, NewTransport(func() []string { return []string{"10.0.0.0/8"} }), srv.URL+"/ok"); !errors.Is(err, ErrBlockedAddress) {
		t.Fatalf("other CIDR must be refused: %v", err)
	}
	allowed := NewTransport(func() []string { return []string{"127.0.0.1"} })
	for _, path := range []string{"/ok", "/same"} {
		if _, c, err := FetchCard(ctx, allowed, srv.URL+path); err != nil || c.Name != "planner" {
			t.Fatalf("%s: %v", path, err)
		}
	}
	for path, want := range map[string]string{"/other": "redirect to another host", "/big": "larger than", "/missing": "HTTP 404"} {
		if _, _, err := FetchCard(ctx, allowed, srv.URL+path); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", path, err)
		}
	}
	start := time.Now()
	if _, _, err := FetchCard(ctx, allowed, srv.URL+"/slow"); err == nil || !strings.Contains(err.Error(), "timed out") ||
		time.Since(start) > CardTimeout+2*time.Second {
		t.Errorf("slow card: %v after %s", err, time.Since(start))
	}
	for _, bad := range []string{"file:///etc/passwd", "ftp://127.0.0.1/", "http://u:p@127.0.0.1/", "//host/x"} {
		if _, _, err := FetchCard(ctx, allowed, bad); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}
