package app_test

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mcp-relay/api/internal/testutil"
)

func TestStaticServingAndNotFoundNegotiation(t *testing.T) {
	e := testutil.New(t)
	if err := os.WriteFile(filepath.Join(e.Config.StaticDir, "index.html"), []byte("<!doctype html><title>MCP Relay test</title>"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Root serves index.html.
	resp, body := e.Do(http.MethodGet, "/", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(resp.Header.Get("Content-Type"), "text/html") {
		t.Fatalf("root = %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	if !strings.Contains(string(body), "MCP Relay test") {
		t.Fatalf("root body = %s", body)
	}

	// Client-side routes fall back to index.html for HTML requests.
	reqHTML, _ := http.NewRequest(http.MethodGet, e.URL("/profiles/manage"), nil)
	reqHTML.Header.Set("Accept", "text/html,application/xhtml+xml")
	respHTML, err := e.Client.Do(reqHTML)
	if err != nil {
		t.Fatal(err)
	}
	htmlBody, _ := io.ReadAll(respHTML.Body)
	respHTML.Body.Close()
	if respHTML.StatusCode != http.StatusOK || !strings.Contains(string(htmlBody), "MCP Relay test") {
		t.Fatalf("spa fallback = %d %s", respHTML.StatusCode, htmlBody)
	}

	// JSON clients get a JSON 404 for unknown API paths.
	resp, body = e.Do(http.MethodGet, "/api/nope", nil)
	if resp.StatusCode != http.StatusNotFound || string(body) != `{"message":"not found"}` {
		t.Fatalf("json 404 = %d %s", resp.StatusCode, body)
	}

	// Missing static assets return the same JSON body as the original.
	resp, body = e.Do(http.MethodGet, "/assets/nope.js", nil)
	if resp.StatusCode != http.StatusNotFound || string(body) != `{"message":"not found"}` {
		t.Fatalf("asset 404 = %d %s", resp.StatusCode, body)
	}
	if !strings.Contains(resp.Header.Get("Content-Type"), "application/json") {
		t.Fatalf("asset 404 content-type = %s", resp.Header.Get("Content-Type"))
	}

	// HTML requests to unknown paths receive the SPA.
	req, _ := http.NewRequest(http.MethodGet, e.URL("/api/nope"), nil)
	req.Header.Set("Accept", "text/html")
	resp, err = e.Client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(resp.Header.Get("Content-Type"), "text/html") {
		t.Fatalf("html fallback = %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
}

func TestCORSHeaders(t *testing.T) {
	e := testutil.New(t)

	req, _ := http.NewRequest(http.MethodOptions, e.URL("/api/health"), nil)
	req.Header.Set("Origin", e.Config.CORSOrigin)
	req.Header.Set("Access-Control-Request-Method", "GET")
	resp, err := e.Client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("preflight status = %d", resp.StatusCode)
	}
	if resp.Header.Get("Access-Control-Allow-Origin") != e.Config.CORSOrigin {
		t.Fatalf("allow-origin = %q", resp.Header.Get("Access-Control-Allow-Origin"))
	}
	if resp.Header.Get("Access-Control-Allow-Credentials") != "true" {
		t.Fatalf("allow-credentials = %q", resp.Header.Get("Access-Control-Allow-Credentials"))
	}

	// Disallowed origins get no allow-origin header.
	req, _ = http.NewRequest(http.MethodOptions, e.URL("/api/health"), nil)
	req.Header.Set("Origin", "https://evil.example.com")
	req.Header.Set("Access-Control-Request-Method", "GET")
	resp, err = e.Client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("unexpected allow-origin for disallowed origin")
	}
}
