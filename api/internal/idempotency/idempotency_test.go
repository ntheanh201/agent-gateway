package idempotency

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"mcp-relay/api/internal/database"
	"mcp-relay/api/migrations"
)

// testDB creates a throwaway database holding only this package's table.
func testDB(t *testing.T) *database.DB {
	t.Helper()
	adminURL := os.Getenv("TEST_ADMIN_DATABASE_URL")
	if adminURL == "" {
		t.Skip("TEST_ADMIN_DATABASE_URL is not set")
	}
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, adminURL)
	if err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf("mcp_relay_idem_%d", time.Now().UnixNano())
	if _, err := admin.Exec(ctx, `CREATE DATABASE "`+name+`"`); err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(adminURL)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name
	db, err := database.Open(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		db.Close()
		_, _ = admin.Exec(ctx, `DROP DATABASE "`+name+`" WITH (FORCE)`)
		admin.Close()
	})
	schema, err := migrations.FS.ReadFile("0007-idempotency.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, string(schema), pgx.QueryExecModeSimpleProtocol); err != nil {
		t.Fatal(err)
	}
	return db
}

type reply struct {
	status int
	body   string
	header http.Header
}

func send(h http.Handler, method, key, actFor, agent, path, body string) reply {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if key != "" {
		req.Header.Set(Header, key)
	}
	if actFor != "" {
		req.Header.Set("Act-For", actFor)
	}
	req.Header.Set("X-Agent", agent)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return reply{rec.Code, rec.Body.String(), rec.Header()}
}

func TestMiddleware(t *testing.T) {
	db := testDB(t)
	var runs atomic.Int32
	var status atomic.Int32
	status.Store(201)
	release := make(chan struct{})
	h := Middleware(db, time.Hour, func(r *http.Request) string { return r.Header.Get("X-Agent") })(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := runs.Add(1)
			body, _ := io.ReadAll(r.Body)
			if string(body) == "slow" {
				<-release
			}
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Location", "/p/1")
			w.WriteHeader(int(status.Load()))
			fmt.Fprintf(w, "run %d %s", n, body)
		}))

	first := send(h, "POST", "k1", "u1", "a1", "/x", "{}")
	again := send(h, "POST", "k1", "u1", "a1", "/x", "{}")
	if first.status != 201 || again.status != 201 || again.body != first.body || runs.Load() != 1 {
		t.Fatalf("replay: first %+v again %+v runs %d", first, again, runs.Load())
	}
	if again.header.Get(ReplayedHeader) != "true" || again.header.Get("Location") != "/p/1" ||
		again.header.Get("Content-Type") != "application/json" {
		t.Fatalf("replay headers: %v", again.header)
	}

	for name, r := range map[string]reply{
		"body":    send(h, "POST", "k1", "u1", "a1", "/x", `{"a":1}`),
		"path":    send(h, "POST", "k1", "u1", "a1", "/y", "{}"),
		"method":  send(h, "PUT", "k1", "u1", "a1", "/x", "{}"),
		"act-for": send(h, "POST", "k1", "u2", "a1", "/x", "{}"),
	} {
		if r.status != 422 || !strings.Contains(r.body, "urn:agentapp:problem:idempotency-key-reuse") ||
			r.header.Get("Content-Type") != "application/problem+json" {
			t.Fatalf("%s reuse: %+v", name, r)
		}
	}

	// Keys are private to an agent; requests without a key, scope or write method run.
	before := runs.Load()
	send(h, "POST", "k1", "u1", "a2", "/x", "{}")
	send(h, "POST", "", "u1", "a1", "/x", "{}")
	send(h, "POST", "k1", "u1", "", "/x", "{}")
	send(h, "GET", "k1", "u1", "a1", "/x", "")
	if runs.Load() != before+4 {
		t.Fatalf("expected four runs, got %d", runs.Load()-before)
	}

	// Server errors and refusals are not stored, so a retry runs.
	for i, code := range []int32{500, 503, 429, 403, 401} {
		key := fmt.Sprintf("e%d", i)
		status.Store(code)
		send(h, "POST", key, "u1", "a1", "/x", "{}")
		status.Store(201)
		if r := send(h, "POST", key, "u1", "a1", "/x", "{}"); r.status != 201 || r.header.Get(ReplayedHeader) != "" {
			t.Fatalf("retry after %d: %+v", code, r)
		}
	}

	// A concurrent duplicate waits for the first and gets its result.
	before = runs.Load()
	var wg sync.WaitGroup
	replies := make([]reply, 2)
	for i := range replies {
		wg.Add(1)
		go func() {
			defer wg.Done()
			replies[i] = send(h, "POST", "slow", "u1", "a1", "/x", "slow")
		}()
	}
	time.Sleep(300 * time.Millisecond)
	close(release)
	wg.Wait()
	if runs.Load() != before+1 || replies[0].body != replies[1].body || replies[1].status != 201 {
		t.Fatalf("concurrent: runs %d replies %+v", runs.Load()-before, replies)
	}

	// Expired keys run again and are swept.
	if _, err := db.Exec(context.Background(), `UPDATE idempotency_keys SET expires_at = now() - interval '1s'`); err != nil {
		t.Fatal(err)
	}
	before = runs.Load()
	send(h, "POST", "k1", "u1", "a1", "/x", `{"new":1}`)
	if runs.Load() != before+1 {
		t.Fatal("expired key did not run")
	}
	if n, err := Sweep(context.Background(), db); err != nil || n == 0 {
		t.Fatalf("sweep: %d %v", n, err)
	}
}

func TestInFlightConflict(t *testing.T) {
	db := testDB(t)
	old := inFlightWait
	inFlightWait = 100 * time.Millisecond
	defer func() { inFlightWait = old }()

	release, started := make(chan struct{}), make(chan struct{})
	h := Middleware(db, time.Hour, func(*http.Request) string { return "a" })(
		http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			close(started)
			<-release
			w.WriteHeader(204)
		}))
	done := make(chan reply)
	go func() { done <- send(h, "POST", "k", "", "", "/x", "") }()
	<-started
	r := send(h, "POST", "k", "", "", "/x", "")
	if r.status != 409 || r.header.Get("Retry-After") == "" || !strings.Contains(r.body, "idempotency-key-in-flight") {
		t.Fatalf("in flight: %+v", r)
	}
	close(release)
	if first := <-done; first.status != 204 {
		t.Fatalf("first: %+v", first)
	}
}
