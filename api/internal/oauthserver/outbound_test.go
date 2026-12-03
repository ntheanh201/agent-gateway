package oauthserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"mcp-relay/api/internal/config"
)

func TestPerformDCRRegistersAsMCPRelay(t *testing.T) {
	var metadata map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&metadata); err != nil {
			t.Errorf("decode registration metadata: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"client_id":"client-123"}`))
	}))
	defer srv.Close()

	svc := &Service{Config: &config.Config{CORSOrigin: "http://localhost:3000"}}
	result, err := svc.PerformDCR(
		context.Background(),
		DCRMetadata{RegistrationEndpoint: srv.URL},
		srv.URL,
		"",
		"",
	)
	if err != nil {
		t.Fatalf("PerformDCR: %v", err)
	}
	if result.ClientID != "client-123" {
		t.Fatalf("client id = %q, want client-123", result.ClientID)
	}
	if got := metadata["client_name"]; got != "MCP Relay" {
		t.Fatalf("client_name = %#v, want %q", got, "MCP Relay")
	}
	if got := metadata["client_uri"]; got != "http://localhost:3000" {
		t.Fatalf("client_uri = %#v, want %q", got, "http://localhost:3000")
	}
}
