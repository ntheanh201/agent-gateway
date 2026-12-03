// Package testutil provides an integration-test harness for the Go API.
package testutil

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"mcp-relay/api/internal/app"
	"mcp-relay/api/internal/config"
	"mcp-relay/api/internal/database"
	"mcp-relay/api/internal/session"
)

// Env is a fully wired test environment.
type Env struct {
	T       *testing.T
	Config  *config.Config
	DB      *database.DB
	App     *app.App
	Server  *httptest.Server
	Client  *http.Client
	OIDC    *MockOIDC
	DBName  string
	cleanup []func()
}

// AdminURL is the maintenance database used to create per-test databases.
func AdminURL() string {
	if v := os.Getenv("TEST_ADMIN_DATABASE_URL"); v != "" {
		return v
	}
	return "postgresql://postgres:password@127.0.0.1:5432/postgres"
}

// New creates an isolated database, mock IdP, app and HTTP server.
func New(t *testing.T) *Env {
	t.Helper()
	ctx := context.Background()

	dbName := fmt.Sprintf("mcp_relay_test_%d", time.Now().UnixNano())
	admin, err := pgxpool.New(ctx, AdminURL())
	if err != nil {
		t.Fatalf("connect admin database: %v", err)
	}
	if _, err := admin.Exec(ctx, `CREATE DATABASE "`+dbName+`"`); err != nil {
		admin.Close()
		t.Fatalf("create test database: %v", err)
	}
	admin.Close()

	u, err := url.Parse(AdminURL())
	if err != nil {
		t.Fatalf("parse admin url: %v", err)
	}
	u.Path = "/" + dbName
	dbURL := u.String()

	db, err := database.Open(ctx, dbURL)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	var log *slog.Logger
	if os.Getenv("TEST_LOG") != "" {
		log = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug}))
	} else {
		log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if _, err := database.Migrate(ctx, db, log); err != nil {
		db.Close()
		t.Fatalf("migrate test database: %v", err)
	}

	mock := NewMockOIDC(t)

	cfg := &config.Config{
		NodeEnv:               "test",
		Port:                  0,
		Host:                  "127.0.0.1",
		LogLevel:              "error",
		StaticDir:             t.TempDir(),
		GitCommit:             "HEAD",
		SessionSecret:         "0123456789abcdef0123456789abcdef",
		IronSecret:            "0123456789abcdef0123456789abcdef",
		DatabaseURL:           dbURL,
		CORSOrigin:            "",
		OIDCIssuerURL:         mock.Issuer,
		OIDCClientID:          "test-client",
		OIDCClientSecret:      "test-secret",
		AWSRegion:             "us-east-1",
		S3BucketName:          "test-bucket",
		S3AutoCreateBucket:    false,
		TaskProcessIntervalMS: 50,
		MaxToolRoundtrips:     5,
	}

	// Bind a listener first so CORS_ORIGIN/redirect_uri match the test server.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	base := "http://" + ln.Addr().String()
	cfg.CORSOrigin = base

	a, err := app.New(ctx, cfg, db, log)
	if err != nil {
		t.Fatalf("build app: %v", err)
	}
	srv := httptest.NewUnstartedServer(a.Handler())
	_ = srv.Listener.Close()
	srv.Listener = ln
	srv.Start()

	jar, _ := cookiejar.New(nil)
	client := &http.Client{
		Jar: jar,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
		Timeout: 20 * time.Second,
	}

	e := &Env{T: t, Config: cfg, DB: db, App: a, Server: srv, Client: client, OIDC: mock, DBName: dbName}
	e.cleanup = append(e.cleanup, func() {
		srv.Close()
		db.Close()
		dropDatabase(dbName)
	})
	t.Cleanup(e.Close)
	return e
}

// Close tears the environment down.
func (e *Env) Close() {
	for i := len(e.cleanup) - 1; i >= 0; i-- {
		e.cleanup[i]()
	}
	e.cleanup = nil
}

func dropDatabase(name string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	admin, err := pgxpool.New(ctx, AdminURL())
	if err != nil {
		return
	}
	defer admin.Close()
	_, _ = admin.Exec(ctx, `DROP DATABASE IF EXISTS "`+name+`" WITH (FORCE)`)
}

// URL returns an absolute URL for path.
func (e *Env) URL(path string) string { return e.Server.URL + path }

// SeedUser inserts a user and returns its id.
func (e *Env) SeedUser(id, email, username, name string) string {
	e.T.Helper()
	meta := map[string]any{"name": name}
	metaJSON, _ := json.Marshal(meta)
	_, err := e.DB.Exec(context.Background(), `
		INSERT INTO users (id, external_id, email, username, meta) VALUES ($1::uuid, $1::text, $2, $3, $4)`,
		id, email, username, metaJSON)
	if err != nil {
		e.T.Fatalf("seed user: %v", err)
	}
	return id
}

// GrantSuperAdmin assigns the Super Admin role.
func (e *Env) GrantSuperAdmin(userID string) {
	e.T.Helper()
	var roleID string
	if err := e.DB.QueryRow(context.Background(), `SELECT id FROM roles WHERE name = 'Super Admin'`).Scan(&roleID); err != nil {
		e.T.Fatalf("find super admin role: %v", err)
	}
	_, err := e.DB.Exec(context.Background(), `INSERT INTO user_roles (user_id, role_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`, userID, roleID)
	if err != nil {
		e.T.Fatalf("grant super admin: %v", err)
	}
}

// GrantRole assigns a role by name.
func (e *Env) GrantRole(userID, roleName string) {
	e.T.Helper()
	var roleID string
	if err := e.DB.QueryRow(context.Background(), `SELECT id FROM roles WHERE name = $1`, roleName).Scan(&roleID); err != nil {
		e.T.Fatalf("find role %s: %v", roleName, err)
	}
	_, err := e.DB.Exec(context.Background(), `INSERT INTO user_roles (user_id, role_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`, userID, roleID)
	if err != nil {
		e.T.Fatalf("grant role: %v", err)
	}
}

// SignedCookieValue signs a session id using the app's session secret.
func (e *Env) SignedCookieValue(id string) string {
	return e.App.Session.CookieValue(id)
}

// LoginAs seeds an authenticated session and sets the cookie on the client jar.
func (e *Env) LoginAs(userID string) {
	e.T.Helper()
	ctx := context.Background()
	var (
		email, username string
		metaRaw         []byte
		created         time.Time
	)
	if err := e.DB.QueryRow(ctx, `SELECT email, username, meta, created_at FROM users WHERE id = $1`, userID).
		Scan(&email, &username, &metaRaw, &created); err != nil {
		e.T.Fatalf("load user: %v", err)
	}
	var meta map[string]any
	_ = json.Unmarshal(metaRaw, &meta)
	sessID := randomID()
	data := map[string]any{
		"user": map[string]any{
			"id":         userID,
			"email":      email,
			"username":   username,
			"name":       meta["name"],
			"created_at": created.UTC().Format("2006-01-02T15:04:05.000Z"),
			"updated_at": created.UTC().Format("2006-01-02T15:04:05.000Z"),
		},
		"cookie": map[string]any{
			"_expires":       time.Now().Add(7 * 24 * time.Hour).UTC().Format("2006-01-02T15:04:05.000Z"),
			"originalMaxAge": int64(7 * 24 * time.Hour / time.Millisecond),
			"sameSite":       "lax",
			"secure":         false,
			"path":           "/",
			"httpOnly":       true,
			"domain":         nil,
		},
	}
	payload, _ := json.Marshal(data)
	if _, err := e.DB.Exec(ctx, `INSERT INTO sessions (id, data) VALUES ($1, $2)`, sessID, string(payload)); err != nil {
		e.T.Fatalf("insert session: %v", err)
	}
	u, _ := url.Parse(e.Server.URL)
	e.Client.Jar.SetCookies(u, []*http.Cookie{{
		Name:  e.App.Session.CookieName,
		Value: e.SignedCookieValue(sessID),
		Path:  "/",
	}})
}

// SessionManager exposes the manager for advanced tests.
func (e *Env) SessionManager() *session.Manager { return e.App.Session }

// Do performs a request and returns the response and body.
func (e *Env) Do(method, path string, body any) (*http.Response, []byte) {
	e.T.Helper()
	return e.DoURL(method, e.URL(path), body)
}

// DoURL performs a request against an absolute URL.
func (e *Env) DoURL(method, rawURL string, body any) (*http.Response, []byte) {
	e.T.Helper()
	var rdr io.Reader
	contentType := "application/json"
	if body != nil {
		switch b := body.(type) {
		case string:
			rdr = strings.NewReader(b)
		case []byte:
			rdr = strings.NewReader(string(b))
		case url.Values:
			rdr = strings.NewReader(b.Encode())
			contentType = "application/x-www-form-urlencoded"
		default:
			raw, err := json.Marshal(body)
			if err != nil {
				e.T.Fatalf("marshal body: %v", err)
			}
			rdr = strings.NewReader(string(raw))
		}
	}
	req, err := http.NewRequest(method, rawURL, rdr)
	if err != nil {
		e.T.Fatalf("new request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", contentType)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := e.Client.Do(req)
	if err != nil {
		e.T.Fatalf("do request: %v", err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp, data
}

// DoMultipart sends a multipart/form-data request through the test client.
func (e *Env) DoMultipart(path string, fields map[string]string, fileField string, file []byte) (*http.Response, []byte) {
	e.T.Helper()
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	for k, v := range fields {
		_ = writer.WriteField(k, v)
	}
	if fileField != "" {
		part, err := writer.CreateFormFile(fileField, "logo.png")
		if err != nil {
			e.T.Fatal(err)
		}
		_, _ = part.Write(file)
	}
	if err := writer.Close(); err != nil {
		e.T.Fatal(err)
	}

	req, err := http.NewRequest(http.MethodPost, e.URL(path), &buf)
	if err != nil {
		e.T.Fatal(err)
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("Accept", "application/json")
	resp, err := e.Client.Do(req)
	if err != nil {
		e.T.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp, data
}

// JSON decodes a response body.
func JSON(t *testing.T, data []byte) map[string]any {
	t.Helper()
	out := map[string]any{}
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("decode json: %v (%s)", err, string(data))
	}
	return out
}

func randomID() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// RandomID returns a random opaque identifier.
func RandomID() string { return randomID() }

// MockOIDC is a minimal OpenID Provider used to exercise the login flow.
type MockOIDC struct {
	Server     *httptest.Server
	Issuer     string
	key        *rsaKey
	mu         sync.Mutex
	codes      map[string]*authCode
	access     map[string]map[string]any
	refresh    map[string]string
	Claims     map[string]any
	LastNonce  string
	Authorized int
	TokenCalls int
}

type authCode struct {
	redirectURI string
	nonce       string
	challenge   string
	subject     string
}

type rsaKey struct {
	priv *rsa.PrivateKey
	pub  jose.JSONWebKey
}

// UserInfoDefaults are the claims returned by the mock userinfo endpoint.
var UserInfoDefaults = map[string]any{
	"sub":                "user-1",
	"email":              "alice@example.com",
	"email_verified":     true,
	"name":               "Alice Example",
	"preferred_username": "alice",
	"given_name":         "Alice",
	"family_name":        "Example",
}

// NewMockOIDC starts the mock provider.
func NewMockOIDC(t *testing.T) *MockOIDC {
	t.Helper()
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate oidc key: %v", err)
	}
	m := &MockOIDC{
		key:     &rsaKey{priv: priv, pub: jose.JSONWebKey{Key: &priv.PublicKey, KeyID: "test", Algorithm: "RS256", Use: "sig"}},
		codes:   map[string]*authCode{},
		access:  map[string]map[string]any{},
		refresh: map[string]string{},
		Claims:  map[string]any{},
	}
	for k, v := range UserInfoDefaults {
		m.Claims[k] = v
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{
			"issuer":                                m.Issuer,
			"authorization_endpoint":                m.Issuer + "/authorize",
			"token_endpoint":                        m.Issuer + "/token",
			"userinfo_endpoint":                     m.Issuer + "/userinfo",
			"jwks_uri":                              m.Issuer + "/jwks",
			"end_session_endpoint":                  m.Issuer + "/logout",
			"response_types_supported":              []string{"code"},
			"subject_types_supported":               []string{"public"},
			"id_token_signing_alg_values_supported": []string{"RS256"},
			"scopes_supported":                      []string{"openid", "email", "profile"},
			"token_endpoint_auth_methods_supported": []string{"client_secret_basic", "client_secret_post"},
			"grant_types_supported":                 []string{"authorization_code", "refresh_token"},
			"code_challenge_methods_supported":      []string{"S256"},
		})
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{m.key.pub}})
	})
	mux.HandleFunc("/authorize", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		code := "code-" + randomID()
		m.mu.Lock()
		m.codes[code] = &authCode{
			redirectURI: q.Get("redirect_uri"),
			nonce:       q.Get("nonce"),
			challenge:   q.Get("code_challenge"),
			subject:     toString(m.Claims["sub"]),
		}
		m.Authorized++
		m.LastNonce = q.Get("nonce")
		m.mu.Unlock()
		redirect := q.Get("redirect_uri")
		u, err := url.Parse(redirect)
		if err != nil {
			http.Error(w, "bad redirect", 400)
			return
		}
		params := u.Query()
		params.Set("code", code)
		params.Set("state", q.Get("state"))
		u.RawQuery = params.Encode()
		http.Redirect(w, r, u.String(), http.StatusFound)
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		m.mu.Lock()
		m.TokenCalls++
		m.mu.Unlock()
		if r.Form.Get("grant_type") == "refresh_token" {
			rt := r.Form.Get("refresh_token")
			m.mu.Lock()
			sub, ok := m.refresh[rt]
			m.mu.Unlock()
			if !ok {
				writeJSONError(w, 400, "invalid_grant")
				return
			}
			m.issueTokens(w, sub, "", "")
			return
		}
		code := r.Form.Get("code")
		m.mu.Lock()
		ac, ok := m.codes[code]
		if ok {
			delete(m.codes, code)
		}
		m.mu.Unlock()
		if !ok {
			writeJSONError(w, 400, "invalid_grant")
			return
		}
		if ac.challenge != "" && sha256Challenge(r.Form.Get("code_verifier")) != ac.challenge {
			writeJSONError(w, 400, "invalid_grant")
			return
		}
		m.issueTokens(w, ac.subject, ac.nonce, ac.redirectURI)
	})
	mux.HandleFunc("/userinfo", func(w http.ResponseWriter, r *http.Request) {
		token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		m.mu.Lock()
		claims, ok := m.access[token]
		m.mu.Unlock()
		if !ok {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		writeJSON(w, claims)
	})
	mux.HandleFunc("/logout", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, r.URL.Query().Get("post_logout_redirect_uri"), http.StatusFound)
	})
	m.Server = httptest.NewServer(mux)
	m.Issuer = m.Server.URL
	t.Cleanup(m.Server.Close)
	return m
}

func (m *MockOIDC) issueTokens(w http.ResponseWriter, sub, nonce, redirectURI string) {
	access := "at-" + randomID()
	refresh := "rt-" + randomID()
	m.mu.Lock()
	claims := map[string]any{}
	for k, v := range m.Claims {
		claims[k] = v
	}
	claims["sub"] = sub
	m.access[access] = claims
	m.refresh[refresh] = sub
	issuer := m.Issuer
	m.mu.Unlock()

	now := time.Now()
	idClaims := map[string]any{
		"iss":   issuer,
		"sub":   sub,
		"aud":   "test-client",
		"exp":   now.Add(time.Hour).Unix(),
		"iat":   now.Unix(),
		"nonce": nonce,
		"email": toString(claims["email"]),
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: m.key.priv},
		(&jose.SignerOptions{}).WithType("JWT").WithHeader("kid", "test"))
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	payload, _ := json.Marshal(idClaims)
	object, err := signer.Sign(payload)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	idToken, _ := object.CompactSerialize()

	writeJSON(w, map[string]any{
		"access_token":  access,
		"refresh_token": refresh,
		"token_type":    "Bearer",
		"expires_in":    3600,
		"id_token":      idToken,
		"scope":         "openid email profile",
	})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func writeJSONError(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": code})
}

func sha256Challenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func toString(v any) string {
	s, _ := v.(string)
	return s
}
