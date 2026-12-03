package storage

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"mcp-relay/api/internal/config"
)

// TestGarageIntegration exercises a real S3-compatible endpoint. It is skipped
// unless GARAGE_TEST_ENDPOINT is set, e.g.
//
//	GARAGE_TEST_ENDPOINT=http://127.0.0.1:3900 \
//	GARAGE_TEST_KEY=GK… GARAGE_TEST_SECRET=… go test ./internal/storage -run Garage -v
func TestGarageIntegration(t *testing.T) {
	endpoint := os.Getenv("GARAGE_TEST_ENDPOINT")
	if endpoint == "" {
		t.Skip("set GARAGE_TEST_ENDPOINT to run the Garage/S3 integration test")
	}
	cfg := &config.Config{
		AWSRegion:          "garage",
		AWSEndpointURLS3:   endpoint,
		AWSAccessKeyID:     os.Getenv("GARAGE_TEST_KEY"),
		AWSSecretAccessKey: os.Getenv("GARAGE_TEST_SECRET"),
		S3BucketName:       "mcp-relay-assets",
		S3AutoCreateBucket: true,
	}
	svc := New(cfg, slog.Default())
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	if err := svc.EnsureBucket(ctx); err != nil {
		t.Fatalf("ensure bucket: %v", err)
	}
	key := "tests/garage-check.txt"
	if _, err := svc.Upload(ctx, key, []byte("hello garage"), "text/plain", nil); err != nil {
		t.Fatalf("upload: %v", err)
	}
	url, err := svc.PresignedURL(ctx, key, 5*time.Minute)
	if err != nil {
		t.Fatalf("presign: %v", err)
	}
	resp, err := http.Get(url)
	if err != nil {
		t.Fatalf("download: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "hello garage") {
		t.Fatalf("download = %d %q", resp.StatusCode, body)
	}
	if err := svc.Delete(ctx, key); err != nil {
		t.Fatalf("delete: %v", err)
	}
}
