package guardrails

import (
	"context"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"mcp-relay/api/internal/database"
	"mcp-relay/api/internal/security"
)

// testEnv is a minimal database fixture for the chain tests. It avoids
// importing testutil (which pulls in the whole app, which imports this
// package through gate) to keep the dependency tree acyclic.
type testEnv struct {
	db     *database.DB
	secret string
}

func adminURL() string {
	if v := os.Getenv("TEST_ADMIN_DATABASE_URL"); v != "" {
		return v
	}
	return "postgresql://postgres:password@127.0.0.1:5432/postgres"
}

func urlFor(admin, name string) string {
	u, err := url.Parse(admin)
	if err != nil {
		return admin
	}
	u.Path = "/" + name
	return u.String()
}

func newPool(t *testing.T, databaseURL string) *pgxpool.Pool {
	t.Helper()
	pool, err := pgxpool.New(context.Background(), databaseURL)
	if err != nil {
		t.Fatalf("connect database: %v", err)
	}
	return pool
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	ctx := context.Background()
	admin := newPool(t, adminURL())
	t.Cleanup(admin.Close)

	name := fmt.Sprintf("mcp_relay_gtest_%d", time.Now().UnixNano())
	if _, err := admin.Exec(ctx, `CREATE DATABASE "`+name+`"`); err != nil {
		t.Fatalf("create test database: %v", err)
	}
	t.Cleanup(func() {
		_, _ = admin.Exec(ctx, `DROP DATABASE IF EXISTS "`+name+`" WITH (FORCE)`)
	})

	secret := "0123456789abcdef0123456789abcdef"
	db, err := database.Open(ctx, urlFor(adminURL(), name))
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := database.Migrate(ctx, db, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return &testEnv{db: db, secret: secret}
}

func newTestChain(e *testEnv) *Chain {
	return New(e.db, e.secret, nil)
}

func (e *testEnv) seedProvider(t *testing.T, name, kind, url, auth string, phases []string, action string, timeoutMS int, failMode string, order int) {
	t.Helper()
	ctx := context.Background()
	var sealed any
	if auth != "" {
		s, err := security.IronSeal(auth, e.secret)
		if err != nil {
			t.Fatalf("seal auth: %v", err)
		}
		sealed = s
	}
	if _, err := e.db.Exec(ctx, `
		INSERT INTO guardrail_providers (name, kind, url, auth_enc, phases, action, timeout_ms, fail_mode, "order")
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
		name, kind, url, sealed, phases, action, timeoutMS, failMode, order); err != nil {
		t.Fatalf("seed provider: %v", err)
	}
}

func (e *testEnv) seedSetting(t *testing.T, value string) {
	t.Helper()
	if _, err := e.db.Exec(context.Background(),
		`INSERT INTO gateway_settings (key, value) VALUES ($1, to_jsonb($2::text))`,
		SettingInjection, value); err != nil {
		t.Fatalf("seed setting: %v", err)
	}
}
