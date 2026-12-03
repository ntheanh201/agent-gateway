// Package mcpsse implements the registry SSE test stream
// (GET /api/mcp/servers/:serverId/sse).
package mcpsse

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"regexp"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"mcp-relay/api/internal/audit"
	"mcp-relay/api/internal/auth"
	"mcp-relay/api/internal/config"
	"mcp-relay/api/internal/database"
	"mcp-relay/api/internal/httpx"
	"mcp-relay/api/internal/mcpclient"
	"mcp-relay/api/internal/rbac"
	"mcp-relay/api/internal/security"
	"mcp-relay/api/internal/storage"
)

// Handler serves the registry SSE test stream.
type Handler struct {
	DB      *database.DB
	Config  *config.Config
	Auth    *auth.Service
	RBAC    *rbac.Service
	Audit   *audit.Service
	Storage *storage.Service
	Log     *slog.Logger

	ensureOnce sync.Once
	ensureErr  error
}

// NewHandler builds the SSE handler.
func NewHandler(db *database.DB, cfg *config.Config, a *auth.Service, rb *rbac.Service, au *audit.Service, st *storage.Service, log *slog.Logger) *Handler {
	return &Handler{DB: db, Config: cfg, Auth: a, RBAC: rb, Audit: au, Storage: st, Log: log}
}

// Register mounts the SSE route.
func (h *Handler) Register(r chi.Router) {
	r.With(h.Auth.Authenticate).Get("/api/mcp/servers/{serverId}/sse", h.stream)
}

var lowercaseUUID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

type sessionEnvelope struct {
	Type   string `json:"type"`
	SID    string `json:"sid"`
	Server struct {
		ID        string `json:"id"`
		Name      string `json:"name"`
		Endpoint  string `json:"endpoint"`
		Transport string `json:"transport"`
	} `json:"server"`
}

type decryptedToken struct {
	AccessToken string `json:"accessToken"`
}

func (h *Handler) stream(w http.ResponseWriter, r *http.Request) {
	serverID := chi.URLParam(r, "serverId")
	if !lowercaseUUID.MatchString(serverID) {
		httpx.WriteError(w, httpx.Validation(`params/serverId must match pattern "^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$"`))
		return
	}
	user := auth.UserFrom(r.Context())
	if user == nil || user.ID == "" {
		httpx.JSON(w, http.StatusUnauthorized, map[string]any{"error": "Unauthorized"})
		return
	}

	var (
		name      string
		endpoint  string
		transport string
		authType  string
		headers   []byte
	)
	err := h.DB.QueryRow(r.Context(), `
		SELECT name, endpoint, transport, auth_type, auth_config, headers
		  FROM mcp_servers WHERE id = $1`, serverID).Scan(
		&name, &endpoint, &transport, &authType, new([]byte), &headers)
	if database.IsNoRows(err) {
		httpx.JSON(w, http.StatusNotFound, map[string]any{"error": "Server not found"})
		return
	}
	if err != nil {
		if h.Log != nil {
			h.Log.Error("failed to establish SSE connection", "error", err, "server_id", serverID)
		}
		httpx.JSON(w, http.StatusInternalServerError, map[string]any{"error": "Failed to establish SSE connection"})
		return
	}

	if authType == "oauth" {
		var encrypted *string
		var tokenID string
		var installationID string
		err := h.DB.QueryRow(r.Context(), `
			SELECT ot.encrypted_token, ps.id AS installation_id
			  FROM mcp_oauth_tokens ot
			  JOIN profile_servers ps ON ps.oauth_token_id = ot.id
			  JOIN profiles p ON ps.profile_id = p.id
			 WHERE p.user_id = $1 AND ps.server_id = $2
			 ORDER BY ot.created_at DESC LIMIT 1`, user.ID, serverID).Scan(&tokenID, &installationID)
		_ = tokenID
		_ = installationID
		if err == nil {
			encrypted = &tokenID
		} else if !database.IsNoRows(err) {
			httpx.JSON(w, http.StatusInternalServerError, map[string]any{"error": "Failed to establish SSE connection"})
			return
		}
		if encrypted == nil {
			var legacy string
			lerr := h.DB.QueryRow(r.Context(), `
				SELECT encrypted_token FROM mcp_oauth_tokens
				 WHERE user_id = $1 AND server_id = $2
				 ORDER BY created_at DESC LIMIT 1`, user.ID, serverID).Scan(&legacy)
			if lerr == nil {
				encrypted = &legacy
			} else if !database.IsNoRows(lerr) {
				httpx.JSON(w, http.StatusInternalServerError, map[string]any{"error": "Failed to establish SSE connection"})
				return
			}
		}
		if encrypted == nil {
			httpx.JSON(w, http.StatusUnauthorized, map[string]any{
				"error":   "OAuth token required. Please authenticate first.",
				"authUrl": "/api/oauth/login/" + serverID + "?next=/api/mcp/servers/" + serverID + "/sse",
			})
			return
		}
		token := decryptedToken{}
		if err := security.IronUnsealJSON(*encrypted, h.Config.IronSecret, &token); err != nil {
			if h.Log != nil {
				h.Log.Error("failed to decrypt OAuth token", "error", err, "server_id", serverID)
			}
			httpx.JSON(w, http.StatusInternalServerError, map[string]any{"error": "Failed to decrypt OAuth token"})
			return
		}
	}

	h.ensureOnce.Do(func() {
		h.ensureErr = mcpclient.EnsureTables(context.Background(), h.DB)
	})
	if h.ensureErr != nil {
		if h.Log != nil {
			h.Log.Error("failed to ensure MCP queue tables", "error", h.ensureErr)
		}
		httpx.JSON(w, http.StatusInternalServerError, map[string]any{"error": "Failed to establish SSE connection"})
		return
	}

	header := w.Header()
	header.Set("Content-Type", "text/event-stream")
	header.Set("Cache-Control", "no-cache")
	header.Set("Connection", "keep-alive")
	header.Set("Access-Control-Allow-Origin", "*")
	header.Set("Access-Control-Allow-Headers", "Cache-Control")
	w.WriteHeader(http.StatusOK)
	mcpclient.Flush(w)
	stream := &mcpclient.EventStream{W: w}

	now := time.Now().UnixMilli()
	sseSessionID := "test_" + user.ID + "_" + serverID + "_" + itoa(now)
	sid, err := mcpclient.SealWithTTL(sseSessionID, h.Config.SessionSecret, 5*time.Minute)
	if err != nil {
		return
	}
	envelope := sessionEnvelope{Type: "session", SID: sid}
	envelope.Server.ID = serverID
	envelope.Server.Name = name
	envelope.Server.Endpoint = endpoint
	envelope.Server.Transport = transport
	raw, _ := json.Marshal(envelope)
	if err := stream.SendData(string(raw)); err != nil {
		return
	}

	ctx := r.Context()
	for pollCount := 1; pollCount <= 100; pollCount++ {
		if ctx.Err() != nil {
			return
		}
		if err := h.pollOnce(ctx, stream, sseSessionID); err != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}

func (h *Handler) pollOnce(ctx context.Context, stream *mcpclient.EventStream, sseSessionID string) error {
	rows, err := h.DB.Query(ctx,
		`SELECT data FROM sse_session_queue WHERE sse_session_id = $1 ORDER BY created_at`, sseSessionID)
	if err != nil {
		_ = stream.SendData(`{"type":"error","message":"Internal server error"}`)
		return err
	}
	var payloads [][]byte
	for rows.Next() {
		var data []byte
		if err := rows.Scan(&data); err != nil {
			rows.Close()
			_ = stream.SendData(`{"type":"error","message":"Internal server error"}`)
			return err
		}
		payloads = append(payloads, data)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		_ = stream.SendData(`{"type":"error","message":"Internal server error"}`)
		return err
	}
	for _, data := range payloads {
		var value any
		if err := json.Unmarshal(data, &value); err != nil {
			value = nil
		}
		encoded, err := json.Marshal(value)
		if err != nil {
			continue
		}
		if err := stream.SendData(string(encoded)); err != nil {
			return err
		}
	}
	if len(payloads) > 0 {
		if _, err := h.DB.Exec(ctx,
			`DELETE FROM sse_session_queue WHERE sse_session_id = $1`, sseSessionID); err != nil {
			_ = stream.SendData(`{"type":"error","message":"Internal server error"}`)
			return err
		}
	}
	return nil
}

func itoa(n int64) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
