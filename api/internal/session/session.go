// Package session implements server-side cookie sessions backed by the
// "sessions" PostgreSQL table.
package session

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"mcp-relay/api/internal/database"
	"mcp-relay/api/internal/httpx"
	"mcp-relay/api/internal/security"
)

type ctxKey struct{}

// Manager loads and persists sessions.
type Manager struct {
	DB         *database.DB
	Secret     string
	Secure     bool
	CookieName string
	MaxAge     time.Duration
	Log        *slog.Logger
}

// New builds a session manager.
func New(db *database.DB, secret string, secure bool, maxAge time.Duration, log *slog.Logger) *Manager {
	return &Manager{
		DB:         db,
		Secret:     secret,
		Secure:     secure,
		CookieName: "sessionId",
		MaxAge:     maxAge,
		Log:        log,
	}
}

// Session is the mutable request session.
type Session struct {
	ID        string
	Data      map[string]any
	existing  bool
	destroyed bool
	snapshot  string
}

// NewExisting builds an already-persisted session. Used by tests to seed
// authenticated sessions.
func NewExisting(id string, data map[string]any) *Session {
	s := &Session{ID: id, Data: data, existing: true}
	s.snapshot = s.serialize()
	return s
}

// CookieValue returns the signed cookie value for a session id.
func (m *Manager) CookieValue(id string) string { return m.sign(id) }

// From returns the session stored on the request context.
func From(ctx context.Context) *Session {
	s, _ := ctx.Value(ctxKey{}).(*Session)
	return s
}

// Get returns a value from the session.
func (s *Session) Get(key string) any {
	if s == nil || s.Data == nil {
		return nil
	}
	return s.Data[key]
}

// String returns a string value or "".
func (s *Session) String(key string) string {
	v, _ := s.Get(key).(string)
	return v
}

// Set stores a value.
func (s *Session) Set(key string, value any) {
	if s.Data == nil {
		s.Data = map[string]any{}
	}
	s.Data[key] = value
}

// Delete removes a value.
func (s *Session) Delete(key string) { delete(s.Data, key) }

// User returns the session user object, if any.
func (s *Session) User() map[string]any {
	if v, ok := s.Data["user"].(map[string]any); ok {
		return v
	}
	return nil
}

// Destroy marks the session for deletion and clears the cookie.
func (s *Session) Destroy() { s.destroyed = true }

// Destroyed reports whether the session was destroyed during the request.
func (s *Session) Destroyed() bool { return s.destroyed }

func (s *Session) serialize() string {
	b, _ := json.Marshal(s.Data)
	return string(b)
}

func (m *Manager) newCookie() map[string]any {
	now := time.Now().Add(m.MaxAge)
	return map[string]any{
		"_expires":       httpx.ISOString(now),
		"originalMaxAge": m.MaxAge.Milliseconds(),
		"sameSite":       "lax",
		"secure":         m.Secure,
		"path":           "/",
		"httpOnly":       true,
		"domain":         nil,
	}
}

func (m *Manager) newSession() *Session {
	s := &Session{ID: security.RandomToken(24), Data: map[string]any{}}
	s.Data["cookie"] = m.newCookie()
	s.snapshot = s.serialize()
	return s
}

func (m *Manager) sign(id string) string {
	mac := hmac.New(sha256.New, []byte(m.Secret))
	mac.Write([]byte(id))
	return id + "." + strings.TrimRight(base64.StdEncoding.EncodeToString(mac.Sum(nil)), "=")
}

func (m *Manager) unsign(value string) (string, bool) {
	i := strings.LastIndexByte(value, '.')
	if i <= 0 {
		return "", false
	}
	id := value[:i]
	if !hmac.Equal([]byte(m.sign(id)), []byte(value)) {
		return "", false
	}
	return id, true
}

func cookieExpired(data map[string]any) bool {
	c, ok := data["cookie"].(map[string]any)
	if !ok {
		return false
	}
	raw, _ := c["_expires"].(string)
	if raw == "" {
		return false
	}
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return false
	}
	return !t.After(time.Now())
}

// Load restores (or creates) the request session.
func (m *Manager) Load(r *http.Request) *Session {
	cookie, err := r.Cookie(m.CookieName)
	if err != nil || cookie.Value == "" {
		return m.newSession()
	}
	id, ok := m.unsign(cookie.Value)
	if !ok {
		return m.newSession()
	}
	row := m.DB.QueryRow(r.Context(), `SELECT data FROM "sessions" WHERE id = $1 LIMIT 1`, id)
	var raw []byte
	if err := row.Scan(&raw); err != nil {
		return m.newSession()
	}
	data := map[string]any{}
	if err := json.Unmarshal(raw, &data); err != nil {
		return m.newSession()
	}
	if cookieExpired(data) {
		_, _ = m.DB.Exec(r.Context(), `DELETE FROM "sessions" WHERE id = $1`, id)
		return m.newSession()
	}
	s := &Session{ID: id, Data: data, existing: true}
	s.snapshot = s.serialize()
	return s
}

// Save persists the session and applies the response cookie.
func (m *Manager) Save(w http.ResponseWriter, r *http.Request, s *Session) error {
	if s == nil {
		return nil
	}
	if s.destroyed {
		// Destroy removes the server-side row immediately.
		_, err := m.DB.Exec(r.Context(), `DELETE FROM "sessions" WHERE id = $1`, s.ID)
		return err
	}

	modified := s.serialize() != s.snapshot
	if !s.existing && !modified {
		return nil
	}

	// Rolling expiry: update the cookie expiry on every save.
	now := time.Now()
	if c, ok := s.Data["cookie"].(map[string]any); ok {
		c["_expires"] = httpx.ISOString(now.Add(m.MaxAge))
		c["originalMaxAge"] = m.MaxAge.Milliseconds()
	}

	payload, err := json.Marshal(s.Data)
	if err != nil {
		return err
	}
	_, err = m.DB.Exec(r.Context(),
		`INSERT INTO "sessions" ("id", "data") VALUES ($1, $2)
		 ON CONFLICT ("id") DO UPDATE SET "data" = excluded.data`,
		s.ID, string(payload))
	if err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{
		Name:     m.CookieName,
		Value:    m.sign(s.ID),
		Path:     "/",
		Expires:  now.Add(m.MaxAge),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   m.Secure,
	})
	s.snapshot = s.serialize()
	return nil
}

// Middleware loads the session and commits it after the handler.
func (m *Manager) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := m.Load(r)
		r = r.WithContext(context.WithValue(r.Context(), ctxKey{}, s))

		// Streaming endpoints are passed through untouched: they never mutate
		// the session and must not be buffered.
		if strings.Contains(r.Header.Get("Accept"), "text/event-stream") || strings.HasPrefix(r.URL.Path, "/api/mcp") ||
			strings.HasPrefix(r.URL.Path, "/a2a/") { // agent keys only; may answer with SSE
			next.ServeHTTP(w, r)
			return
		}

		bw := newBufferWriter(w)
		next.ServeHTTP(bw, r)

		if bw.streaming {
			return
		}
		if err := m.Save(w, r, s); err != nil && m.Log != nil {
			m.Log.Error("failed to save session", "error", err)
		}
		bw.commit()
	})
}

// bufferWriter delays non-streaming responses so the session cookie can be
// committed after the handler but before headers are sent.
type bufferWriter struct {
	inner     http.ResponseWriter
	header    http.Header
	status    int
	buf       bytes.Buffer
	wrote     bool
	committed bool
	streaming bool
}

func newBufferWriter(w http.ResponseWriter) *bufferWriter {
	return &bufferWriter{inner: w, header: make(http.Header), status: http.StatusOK}
}

func (b *bufferWriter) Header() http.Header { return b.header }

func (b *bufferWriter) WriteHeader(status int) {
	if b.wrote {
		return
	}
	b.wrote = true
	b.status = status
	if strings.Contains(strings.ToLower(b.header.Get("Content-Type")), "text/event-stream") {
		b.stream()
	}
}

func (b *bufferWriter) Write(p []byte) (int, error) {
	if b.streaming {
		return b.inner.Write(p)
	}
	if !b.wrote {
		b.WriteHeader(http.StatusOK)
	}
	return b.buf.Write(p)
}

// Flush implements http.Flusher. The first flush switches to streaming mode.
func (b *bufferWriter) Flush() {
	b.stream()
	if f, ok := b.inner.(http.Flusher); ok {
		f.Flush()
	}
}

func (b *bufferWriter) stream() {
	if b.streaming {
		return
	}
	b.streaming = true
	b.copyHeader()
	b.inner.WriteHeader(b.status)
	if b.buf.Len() > 0 {
		_, _ = b.inner.Write(b.buf.Bytes())
		b.buf.Reset()
	}
}

func (b *bufferWriter) copyHeader() {
	for k, vals := range b.header {
		for _, v := range vals {
			b.inner.Header().Add(k, v)
		}
	}
}

func (b *bufferWriter) commit() {
	if b.committed {
		return
	}
	b.committed = true
	b.copyHeader()
	b.inner.WriteHeader(b.status)
	if b.buf.Len() > 0 {
		_, _ = b.inner.Write(b.buf.Bytes())
	}
}

// SaveNow persists immediately; available for handlers that need to set the
// cookie before streaming (not required by current routes).
func (m *Manager) SaveNow(w http.ResponseWriter, r *http.Request, s *Session) error {
	return m.Save(w, r, s)
}
