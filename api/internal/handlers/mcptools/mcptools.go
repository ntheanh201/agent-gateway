// Package mcptools implements the per-server tool discovery, connection test
// and cache-refresh routes (/api/mcp/servers/:serverId/*).
package mcptools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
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
	"mcp-relay/api/internal/toolpins"
)

// Handler serves the MCP tool routes.
type Handler struct {
	DB      *database.DB
	Config  *config.Config
	Auth    *auth.Service
	RBAC    *rbac.Service
	Audit   *audit.Service
	Storage *storage.Service
	Log     *slog.Logger
}

// NewHandler builds the tool handler.
func NewHandler(db *database.DB, cfg *config.Config, a *auth.Service, rb *rbac.Service, au *audit.Service, st *storage.Service, log *slog.Logger) *Handler {
	return &Handler{DB: db, Config: cfg, Auth: a, RBAC: rb, Audit: au, Storage: st, Log: log}
}

// Register mounts the tool routes.
func (h *Handler) Register(r chi.Router) {
	authenticated := h.Auth.Authenticate
	r.With(authenticated).Post("/api/mcp/servers/{serverId}/test", h.testConnection)
	r.With(authenticated).Get("/api/mcp/servers/{serverId}/tools", h.getTools)
	r.With(authenticated).Post("/api/mcp/servers/{serverId}/tools/refresh", h.refreshTools)
}

var lowercaseUUID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func (h *Handler) serverID(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := chi.URLParam(r, "serverId")
	if !lowercaseUUID.MatchString(id) {
		httpx.WriteError(w, httpx.Validation(`params/serverId must match pattern "^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$"`))
		return "", false
	}
	return id, true
}

func (h *Handler) currentUser(w http.ResponseWriter, r *http.Request) *auth.User {
	u := auth.UserFrom(r.Context())
	if u == nil || u.ID == "" {
		httpx.JSON(w, http.StatusUnauthorized, map[string]any{"error": "Unauthorized"})
		return nil
	}
	return u
}

func (h *Handler) logError(message string, err error, attrs ...any) {
	if h.Log == nil {
		return
	}
	args := append([]any{"error", err}, attrs...)
	h.Log.Error(message, args...)
}

type serverConfigRow struct {
	Name          string
	Endpoint      string
	Transport     string
	AuthType      string
	AuthConfig    []byte
	Headers       []byte
	ToolsMetadata []byte
}

func (h *Handler) loadServer(ctx context.Context, id string, withMetadata bool) (*serverConfigRow, error) {
	row := &serverConfigRow{}
	var err error
	if withMetadata {
		err = h.DB.QueryRow(ctx, `
			SELECT name, endpoint, transport, auth_type, auth_config, headers, tools_metadata
			  FROM mcp_servers WHERE id = $1`, id).Scan(
			&row.Name, &row.Endpoint, &row.Transport, &row.AuthType, &row.AuthConfig, &row.Headers, &row.ToolsMetadata)
	} else {
		err = h.DB.QueryRow(ctx, `
			SELECT name, endpoint, transport, auth_type, auth_config, headers
			  FROM mcp_servers WHERE id = $1`, id).Scan(
			&row.Name, &row.Endpoint, &row.Transport, &row.AuthType, &row.AuthConfig, &row.Headers)
	}
	return row, err
}

// installationToken looks up the newest installation-linked OAuth token.
func (h *Handler) installationToken(ctx context.Context, userID, serverID string) (*string, error) {
	var encrypted string
	err := h.DB.QueryRow(ctx, `
		SELECT ot.encrypted_token
		  FROM mcp_oauth_tokens ot
		  JOIN profile_servers ps ON ps.oauth_token_id = ot.id
		  JOIN profiles p ON ps.profile_id = p.id
		 WHERE p.user_id = $1 AND ps.server_id = $2
		 ORDER BY ot.created_at DESC LIMIT 1`, userID, serverID).Scan(&encrypted)
	if database.IsNoRows(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &encrypted, nil
}

func decodeObject(raw []byte) map[string]any {
	out := map[string]any{}
	if len(raw) == 0 {
		return out
	}
	_ = json.Unmarshal(raw, &out)
	if out == nil {
		out = map[string]any{}
	}
	return out
}

func headersFrom(raw []byte) map[string]string {
	out := map[string]string{}
	for k, v := range decodeObject(raw) {
		switch value := v.(type) {
		case string:
			out[k] = value
		case float64:
			out[k] = fmt.Sprintf("%v", value)
		case bool:
			out[k] = fmt.Sprintf("%t", value)
		case nil:
			out[k] = ""
		default:
			b, _ := json.Marshal(value)
			out[k] = string(b)
		}
	}
	return out
}

type decryptedToken struct {
	AccessToken string `json:"accessToken"`
}

func (h *Handler) decryptToken(encrypted string) (*decryptedToken, error) {
	token := &decryptedToken{}
	if err := security.IronUnsealJSON(encrypted, h.Config.IronSecret, token); err != nil {
		return nil, err
	}
	return token, nil
}

func (h *Handler) testConnection(w http.ResponseWriter, r *http.Request) {
	serverID, ok := h.serverID(w, r)
	if !ok {
		return
	}
	user := h.currentUser(w, r)
	if user == nil {
		return
	}

	connectionResult := map[string]any{
		"success":       false,
		"message":       "",
		"requiresOAuth": false,
		"authUrl":       "",
	}
	row, err := h.loadServer(r.Context(), serverID, false)
	if database.IsNoRows(err) {
		httpx.JSON(w, http.StatusNotFound, map[string]any{"error": "Server not found"})
		return
	}
	if err != nil {
		h.writeOuterFailure(w, err)
		return
	}

	if row.AuthType == "oauth" {
		encrypted, err := h.installationToken(r.Context(), user.ID, serverID)
		if err != nil {
			h.writeOuterFailure(w, err)
			return
		}
		if encrypted == nil {
			httpx.JSON(w, http.StatusOK, map[string]any{
				"success":       false,
				"message":       "OAuth authentication required",
				"requiresOAuth": true,
				"authUrl":       "/api/oauth/login/" + serverID + "?next=/profiles/manage",
			})
			return
		}
	}

	headers := headersFrom(row.Headers)
	headers["Content-Type"] = "application/json"
	if row.AuthType == "oauth" {
		encrypted, err := h.installationToken(r.Context(), user.ID, serverID)
		if err == nil && encrypted != nil {
			if token, derr := h.decryptToken(*encrypted); derr == nil {
				headers["Authorization"] = "Bearer " + token.AccessToken
			} else if h.Log != nil {
				h.Log.Warn("failed to decrypt OAuth token", "server_id", serverID, "error", derr)
			}
		}
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	body := bytes.NewBufferString(`{"jsonrpc":"2.0","id":1,"method":"ping","params":{}}`)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, row.Endpoint, body)
	if err != nil {
		connectionResult["message"] = "Connection failed: " + err.Error()
		httpx.JSON(w, http.StatusOK, connectionResult)
		return
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		message := "Connection failed: " + err.Error()
		if ctx.Err() == context.DeadlineExceeded {
			message = "Connection failed: Timeout"
		}
		httpx.JSON(w, http.StatusOK, map[string]any{
			"success":       false,
			"message":       message,
			"requiresOAuth": false,
			"authUrl":       "",
		})
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 200 && resp.StatusCode <= 299 {
		connectionResult["success"] = true
		connectionResult["message"] = "Successfully connected to " + row.Name
	} else {
		connectionResult["message"] = fmt.Sprintf("Connection failed: HTTP %d", resp.StatusCode)
	}
	httpx.JSON(w, http.StatusOK, connectionResult)
}

func (h *Handler) writeOuterFailure(w http.ResponseWriter, err error) {
	h.logError("MCP server connection test failed", err)
	httpx.JSON(w, http.StatusInternalServerError, map[string]any{
		"success":       false,
		"message":       "Connection test failed",
		"requiresOAuth": false,
		"authUrl":       "",
	})
}

func (h *Handler) getTools(w http.ResponseWriter, r *http.Request) {
	serverID, ok := h.serverID(w, r)
	if !ok {
		return
	}
	user := h.currentUser(w, r)
	if user == nil {
		return
	}
	row, err := h.loadServer(r.Context(), serverID, true)
	if database.IsNoRows(err) {
		httpx.JSON(w, http.StatusNotFound, map[string]any{"error": "Server not found"})
		return
	}
	if err != nil {
		h.logError("tool discovery failed", err, "server_id", serverID)
		httpx.JSON(w, http.StatusInternalServerError, map[string]any{"error": "Tool discovery failed"})
		return
	}

	var metadata map[string]any
	if len(row.ToolsMetadata) > 0 {
		_ = json.Unmarshal(row.ToolsMetadata, &metadata)
	}
	if tools, ok := metadata["tools"].([]any); ok && len(tools) > 0 {
		httpx.JSON(w, http.StatusOK, map[string]any{
			"tools":        tools,
			"cached":       true,
			"discoveredAt": metadata["discoveredAt"],
		})
		return
	}

	var accessToken string
	if row.AuthType == "oauth" {
		encrypted, err := h.installationToken(r.Context(), user.ID, serverID)
		if err != nil {
			h.logError("tool discovery failed", err, "server_id", serverID)
			httpx.JSON(w, http.StatusInternalServerError, map[string]any{"error": "Tool discovery failed"})
			return
		}
		if encrypted == nil {
			httpx.JSON(w, http.StatusUnauthorized, map[string]any{
				"error":   "OAuth token required. Please authenticate first.",
				"authUrl": "/api/oauth/login/" + serverID + "?next=/api/mcp/servers/" + serverID + "/tools",
			})
			return
		}
		token, err := h.decryptToken(*encrypted)
		if err != nil {
			h.logError("failed to decrypt OAuth token", err, "server_id", serverID)
			httpx.JSON(w, http.StatusInternalServerError, map[string]any{"error": "Failed to decrypt OAuth token"})
			return
		}
		accessToken = token.AccessToken
	}

	derivedName := strings.ToLower(row.Name)
	derivedName = regexp.MustCompile(`\s+`).ReplaceAllString(derivedName, "_")
	proxy := mcpclient.NewProxy([]mcpclient.ServerConfig{{
		Name:        derivedName,
		Endpoint:    row.Endpoint,
		Headers:     headersFrom(row.Headers),
		AccessToken: accessToken,
	}})
	tools, err := proxy.ListTools(r.Context())
	if err != nil {
		h.logError("tool discovery failed", err, "server_id", serverID)
		httpx.JSON(w, http.StatusInternalServerError, map[string]any{"error": "Tool discovery failed"})
		return
	}
	// Listing tools from an upstream is when a definition change is noticed,
	// so the pin review queue is updated here too (best effort: discovery must
	// keep working when a pin cannot be stored).
	if pins := pinTools(derivedName, tools); len(pins) > 0 {
		if _, err := toolpins.Sync(r.Context(), h.DB, serverID, pins); err != nil {
			h.logError("failed to pin discovered tools", err, "server_id", serverID)
		}
	}
	discoveredAt := httpx.NowISO()
	toolsMetadata := map[string]any{
		"tools":        tools,
		"discoveredAt": discoveredAt,
		"discoveredBy": user.ID,
	}
	raw, _ := json.Marshal(toolsMetadata)
	if _, err := h.DB.Exec(r.Context(),
		`UPDATE mcp_servers SET tools_metadata = $1, modified_at = NOW() WHERE id = $2`,
		string(raw), serverID); err != nil {
		h.logError("failed to cache tools", err, "server_id", serverID)
		httpx.JSON(w, http.StatusInternalServerError, map[string]any{"error": "Tool discovery failed"})
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{
		"tools":        tools,
		"cached":       false,
		"discoveredAt": discoveredAt,
	})
}

// pinTools strips the discovery prefix and renders the tools for toolpins.
func pinTools(prefix string, tools []map[string]any) []toolpins.Tool {
	out := make([]toolpins.Tool, 0, len(tools))
	marker := prefix + "_"
	for _, tool := range tools {
		name, _ := tool["name"].(string)
		name = strings.TrimPrefix(name, marker)
		if name == "" {
			continue
		}
		description, _ := tool["description"].(string)
		description = strings.TrimPrefix(description, "["+prefix+"] ")
		var schema json.RawMessage
		if raw, ok := tool["inputSchema"]; ok && raw != nil {
			if encoded, err := json.Marshal(raw); err == nil {
				schema = encoded
			}
		}
		out = append(out, toolpins.Tool{Name: name, Description: description, InputSchema: schema})
	}
	return out
}

func (h *Handler) refreshTools(w http.ResponseWriter, r *http.Request) {
	serverID, ok := h.serverID(w, r)
	if !ok {
		return
	}
	if h.currentUser(w, r) == nil {
		return
	}
	if _, err := h.DB.Exec(r.Context(),
		`UPDATE mcp_servers SET tools_metadata = $1, modified_at = NOW() WHERE id = $2`,
		"{}", serverID); err != nil {
		h.logError("failed to refresh tools cache", err, "server_id", serverID)
		httpx.JSON(w, http.StatusInternalServerError, map[string]any{"error": "Failed to refresh tools cache"})
		return
	}
	w.Header().Set("Location", "/api/mcp/servers/"+serverID+"/tools")
	w.WriteHeader(http.StatusFound)
}
