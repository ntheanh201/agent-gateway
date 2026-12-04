// Package mcpprofiles implements the profile MCP endpoints:
//
//   - POST /api/profiles/:profileId/mcp (JSON-RPC, OAuth/API-key/session auth)
//   - GET/POST /api/api/mcp/:profileId (Streamable-HTTP approximation, doubled
//     prefix exactly as served by the Node.js API)
//   - POST /api/api/mcp/messages?sid= (queue producer, unauthenticated)
//
// Sane aliases under /api/mcp/... are registered as well (spec D1), because the
// Node.js `endpoint` event advertises <CORS_ORIGIN>/api/mcp/sse which never
// existed. The doubled paths remain the documented effective paths.
package mcpprofiles

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"mcp-relay/api/internal/agents"
	"mcp-relay/api/internal/audit"
	"mcp-relay/api/internal/auth"
	"mcp-relay/api/internal/config"
	"mcp-relay/api/internal/database"
	"mcp-relay/api/internal/gate"
	"mcp-relay/api/internal/httpx"
	"mcp-relay/api/internal/mcpclient"
	"mcp-relay/api/internal/oauthserver"
	"mcp-relay/api/internal/profilemcp"
	"mcp-relay/api/internal/rbac"
	"mcp-relay/api/internal/storage"
	"mcp-relay/api/internal/tracectx"
)

// Handler serves the profile MCP endpoints.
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

	signingOnce  sync.Once
	signingValue string
}

// NewHandler builds the profile MCP handler.
func NewHandler(db *database.DB, cfg *config.Config, a *auth.Service, rb *rbac.Service, au *audit.Service, st *storage.Service, log *slog.Logger) *Handler {
	return &Handler{DB: db, Config: cfg, Auth: a, RBAC: rb, Audit: au, Storage: st, Log: log}
}

// Register mounts the profile MCP endpoints.
func (h *Handler) Register(router chi.Router) {
	// Every MCP request has a W3C trace context (tracectx).
	r := router.With(tracectx.Middleware)
	// Route 25: JSON-RPC endpoint with OAuth-aware authentication.
	r.Post("/api/profiles/{profileId}/mcp", h.jsonrpc)

	authenticated := h.streamAuth
	// Doubled-prefix streamable routes (the effective paths).
	r.With(authenticated).Get("/api/api/mcp/{profileId}", h.streamGET)
	r.With(authenticated).Post("/api/api/mcp/{profileId}", h.streamPOST)
	r.Post("/api/api/mcp/messages", h.messages)

	// Aliases (spec D1). The registry static routes still win at /api/mcp/servers.
	r.With(authenticated).Get("/api/mcp/{profileId}", h.streamGET)
	r.With(authenticated).Post("/api/mcp/{profileId}", h.streamPOST)
	r.Post("/api/mcp/messages", h.messages)

	// D12: the endpoint event advertises <CORS_ORIGIN>/api/mcp/sse?sid=...;
	// serve it with the same queue producer so the advertised target works.
	r.Post("/api/mcp/sse", h.messages)
	r.Post("/api/api/mcp/sse", h.messages)
}

var (
	generalUUID   = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	weakProfileID = regexp.MustCompile(`^[0-9a-f-]{36}$`)
)

func (h *Handler) ensureTables(ctx context.Context) error {
	h.ensureOnce.Do(func() {
		h.ensureErr = mcpclient.EnsureTables(context.Background(), h.DB)
	})
	return h.ensureErr
}

func (h *Handler) fail(w http.ResponseWriter, message string, err error) {
	if h.Log != nil {
		h.Log.Error(message, "error", err)
	}
	httpx.JSON(w, http.StatusInternalServerError, map[string]any{"error": message})
}

func (h *Handler) logAudit(ctx context.Context, event, userID string, details map[string]any) {
	if h.Audit == nil {
		return
	}
	if err := h.Audit.Log(ctx, event, userID, details); err != nil && h.Log != nil {
		h.Log.Error("failed to write audit event", "event", event, "error", err)
	}
}

// ---------------------------------------------------------------------------
// Route 25 — POST /api/profiles/:profileId/mcp
// ---------------------------------------------------------------------------

type jsonrpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

func (h *Handler) jsonrpc(w http.ResponseWriter, r *http.Request) {
	profileID := chi.URLParam(r, "profileId")
	user, caller, ok := h.authenticateWithOAuth(w, r, profileID)
	if !ok {
		return
	}
	r, agent, ok := h.admit(w, r, caller, user.ID, profileID)
	if !ok {
		return
	}
	var message jsonrpcRequest
	if err := httpx.DecodeJSON(r, &message); err != nil {
		httpx.WriteError(w, err)
		return
	}

	switch message.Method {
	case "initialized", "notifications/initialized":
		w.WriteHeader(http.StatusAccepted)
		return
	}

	var profileName string
	err := h.DB.QueryRow(r.Context(),
		`SELECT name FROM profiles WHERE id = $1 AND user_id = $2`, profileID, user.ID).Scan(&profileName)
	if database.IsNoRows(err) {
		httpx.JSON(w, http.StatusNotFound, map[string]any{
			"jsonrpc": "2.0",
			"error":   map[string]any{"code": -32002, "message": "Profile not found or access denied"},
			"id":      messageID(message.ID),
		})
		return
	}
	if err != nil {
		h.writeJSONRPCError(w, http.StatusInternalServerError, message.ID, -32603, "Internal server error")
		return
	}

	session := profilemcp.NewSession(h.DB, h.Config, h.Log, profileID, user.ID)
	defer func() { _ = session.Close(context.Background()) }()
	if err := session.Initialize(r.Context()); err != nil {
		h.writeJSONRPCError(w, http.StatusInternalServerError, message.ID, -32603, "Internal server error")
		return
	}

	switch message.Method {
	case "initialize":
		httpx.JSON(w, http.StatusOK, h.initializeResult(message.ID, profileName, "2024-11-05", false))
	case "tools/list":
		tools, err := session.ListTools(r.Context())
		var denial *agents.Denial
		if errors.As(err, &denial) {
			h.writeJSONRPCError(w, denial.Status, message.ID, codeDenied, denial.Message)
			return
		}
		if err != nil {
			h.writeJSONRPCError(w, http.StatusInternalServerError, message.ID, -32603, "Internal server error")
			return
		}
		httpx.JSON(w, http.StatusOK, map[string]any{
			"jsonrpc": "2.0",
			"id":      jsonIDValue(message.ID),
			"result":  map[string]any{"tools": tools},
		})
	case "tools/call":
		var params struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
			Server    string          `json:"server"`
		}
		_ = json.Unmarshal(message.Params, &params)
		callCtx := gate.WithClient(r.Context(), h.clientLabel(r))
		result, outcome, err := session.CallToolGated(callCtx, params.Name, params.Arguments)
		var limited *gate.RateLimitError
		if errors.As(err, &limited) {
			w.Header().Set("Retry-After", strconv.Itoa(limited.RetryAfterSeconds()))
			h.writeJSONRPCError(w, http.StatusTooManyRequests, message.ID, codeRateLimited, limited.Message)
			return
		}
		if err != nil {
			httpx.JSON(w, http.StatusOK, map[string]any{
				"jsonrpc": "2.0",
				"error":   map[string]any{"code": -32602, "message": err.Error()},
				"id":      messageID(message.ID),
			})
			return
		}
		hasArguments := false
		if len(params.Arguments) > 0 {
			var argsObj map[string]any
			if json.Unmarshal(params.Arguments, &argsObj) == nil && len(argsObj) > 0 {
				hasArguments = true
			}
		}
		details := map[string]any{
			"profile_id":           profileID,
			"profile_name":         profileName,
			"tool_name":            params.Name,
			"message_id":           jsonIDValue(message.ID),
			"has_arguments":        hasArguments,
			"execution_successful": !callResultIsError(result),
		}
		if params.Server != "" {
			details["server_name"] = params.Server
		}
		if agent != nil {
			details["agent_id"] = agent.ID
		}
		details["gateway_decision"] = outcome.Decision
		// A proposal has not executed anything; the gate audits it itself.
		if outcome.Decision != gate.DecisionProposal {
			h.logAudit(r.Context(), audit.EventToolCallExecuted, user.ID, details)
		}
		httpx.JSON(w, http.StatusOK, map[string]any{
			"jsonrpc": "2.0",
			"id":      jsonIDValue(message.ID),
			"result":  json.RawMessage(result),
		})
	default:
		httpx.JSON(w, http.StatusOK, map[string]any{
			"jsonrpc": "2.0",
			"error":   map[string]any{"code": -32601, "message": "Method not found: " + message.Method},
			"id":      messageID(message.ID),
		})
	}
}

func callResultIsError(raw json.RawMessage) bool {
	var result struct {
		IsError bool `json:"isError"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return false
	}
	return result.IsError
}

// initializeResult builds the MCP initialize response.
func (h *Handler) initializeResult(id json.RawMessage, profileName, protocolVersion string, fullCapabilities bool) map[string]any {
	capabilities := map[string]any{
		"tools":     map[string]any{"listChanged": true},
		"resources": map[string]any{"listChanged": false, "subscribe": false},
		"prompts":   map[string]any{"listChanged": false},
	}
	if fullCapabilities {
		capabilities = map[string]any{
			"tools":     map[string]any{"listChanged": true},
			"resources": map[string]any{"listChanged": true, "subscribe": true},
			"prompts":   map[string]any{"listChanged": true},
		}
	}
	return map[string]any{
		"jsonrpc": "2.0",
		"id":      jsonIDValue(id),
		"result": map[string]any{
			"protocolVersion": protocolVersion,
			"capabilities":    capabilities,
			"serverInfo": map[string]any{
				"name":    "mcp-relay-profile-" + profileName,
				"version": "1.0.0",
			},
		},
	}
}

func messageID(raw json.RawMessage) any {
	if len(raw) == 0 {
		return nil
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil
	}
	if v == nil {
		return nil
	}
	if s, ok := v.(string); ok && s == "" {
		return nil
	}
	if f, ok := v.(float64); ok && f == 0 {
		return nil
	}
	return v
}

func jsonIDValue(raw json.RawMessage) any {
	if len(raw) == 0 {
		return nil
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil
	}
	return v
}

func (h *Handler) writeJSONRPCError(w http.ResponseWriter, status int, id json.RawMessage, code int, message string) {
	httpx.JSON(w, status, map[string]any{
		"jsonrpc": "2.0",
		"error":   map[string]any{"code": code, "message": message},
		"id":      messageID(id),
	})
}

// ---------------------------------------------------------------------------
// OAuth-aware authentication (route 25 only)
// ---------------------------------------------------------------------------

type oauthTokenData struct {
	UserID   string
	Username string
	Email    string
	ClientID string
	Resource string
	Scope    string
}

func (h *Handler) authenticateWithOAuth(w http.ResponseWriter, r *http.Request, profileID string) (*auth.User, agents.Caller, bool) {
	var caller agents.Caller
	authHeader := r.Header.Get("Authorization")
	if strings.HasPrefix(authHeader, "Bearer ") {
		token := strings.TrimPrefix(authHeader, "Bearer ")
		if agents.IsKey(token) {
			return h.authenticateAgentKey(w, r, token)
		}
		if oauthserver.KeyHasPrefix(token, oauthserver.PrefixAccessToken) {
			user, clientID, ok := h.authenticateOAuthToken(w, r, profileID, token)
			caller.OAuthClientID = clientID
			return user, caller, ok
		}
	}
	if profileID != "" && authHeader == "" {
		resourceURI := h.Config.CORSOrigin + "/api/profiles/" + profileID + "/mcp"
		resourceMetadata := h.Config.CORSOrigin + "/api/profiles/" + profileID + "/.well-known/oauth-protected-resource"
		w.Header().Set("WWW-Authenticate",
			fmt.Sprintf(`Bearer realm="MCP Relay", resource="%s", resource_metadata="%s"`, resourceURI, resourceMetadata))
		httpx.JSON(w, http.StatusUnauthorized, map[string]any{
			"error":             "authorization_required",
			"error_description": "OAuth token required for profile MCP access",
			"resource":          resourceURI,
		})
		return nil, caller, false
	}

	principal, err := h.Auth.AuthenticateRequest(r)
	if err != nil {
		httpx.WriteError(w, err)
		return nil, caller, false
	}
	return principal.User, caller, true
}

func (h *Handler) authenticateOAuthToken(w http.ResponseWriter, r *http.Request, profileID, token string) (*auth.User, string, bool) {
	data, err := h.validateAccessToken(r.Context(), token)
	if err != nil {
		if errors.Is(err, errInvalidToken) {
			httpx.JSON(w, http.StatusUnauthorized, map[string]any{
				"error":             "invalid_token",
				"error_description": "Invalid or expired access token",
			})
			return nil, "", false
		}
		httpx.JSON(w, http.StatusInternalServerError, map[string]any{
			"error":             "server_error",
			"error_description": "Internal server error during token validation",
		})
		return nil, "", false
	}
	if !weakProfileID.MatchString(profileID) {
		httpx.JSON(w, http.StatusBadRequest, map[string]any{
			"error":             "invalid_request",
			"error_description": "Valid profile ID required",
		})
		return nil, "", false
	}
	expectedResource := h.Config.CORSOrigin + "/api/profiles/" + profileID + "/mcp"
	if data.Resource == "" {
		httpx.JSON(w, http.StatusUnauthorized, map[string]any{
			"error":             "invalid_token",
			"error_description": "Token missing resource binding",
		})
		return nil, "", false
	}
	if data.Resource != expectedResource {
		w.Header().Set("WWW-Authenticate",
			`Bearer realm="MCP Relay", error="insufficient_scope", error_description="Token not valid for this profile resource"`)
		httpx.JSON(w, http.StatusForbidden, map[string]any{
			"error":             "insufficient_scope",
			"error_description": "Access token not valid for this profile resource",
		})
		return nil, "", false
	}

	var ownerID string
	err = h.DB.QueryRow(r.Context(),
		`SELECT user_id, name FROM profiles WHERE id = $1`, profileID).Scan(&ownerID, new(string))
	if database.IsNoRows(err) {
		httpx.JSON(w, http.StatusNotFound, map[string]any{
			"error":             "invalid_request",
			"error_description": "Profile not found",
		})
		return nil, "", false
	}
	if err != nil {
		httpx.JSON(w, http.StatusInternalServerError, map[string]any{
			"error":             "server_error",
			"error_description": "Internal server error",
		})
		return nil, "", false
	}
	if ownerID != data.UserID {
		httpx.JSON(w, http.StatusForbidden, map[string]any{
			"error":             "insufficient_scope",
			"error_description": "Access denied: profile ownership required",
		})
		return nil, "", false
	}

	now := httpx.NowISO()
	return &auth.User{
		ID:        data.UserID,
		Username:  data.Username,
		Email:     data.Email,
		Name:      &data.Username,
		CreatedAt: now,
		UpdatedAt: now,
	}, data.ClientID, true
}

var errInvalidToken = errors.New("invalid access token")

func (h *Handler) signingSecret() string {
	h.signingOnce.Do(func() {
		secret := os.Getenv("OAUTH_SIGNING_SECRET")
		if secret == "" {
			secret = h.Config.SessionSecret
		}
		if len(secret) < 32 {
			// Mirrors lib/oauth-keys.ts: production would throw; development
			// falls back to a literal default.
			secret = "default-dev-secret-please-change-in-production"
		}
		h.signingValue = secret
	})
	return h.signingValue
}

// clientLabel says how the calling agent authenticated, for gateway events.
func (h *Handler) clientLabel(r *http.Request) string {
	token, bearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	switch {
	case !bearer:
		return "session"
	case agents.IsKey(token):
		return "agent:" + token[:min(len(token), len(agents.KeyPrefix)+6)]
	case oauthserver.KeyHasPrefix(token, oauthserver.PrefixAccessToken):
		if data, err := h.validateAccessToken(r.Context(), token); err == nil {
			return "oauth:" + data.ClientID
		}
		return "oauth:unknown"
	default:
		return "apikey:" + token[:min(len(token), len(auth.APIKeyPrefix)+6)]
	}
}

// validateAccessToken is the getAccessToken model call from §14.4.2. Note that
// (like the original) it does NOT compare access_token_expires_at with now.
func (h *Handler) validateAccessToken(ctx context.Context, token string) (*oauthTokenData, error) {
	id, matter, err := h.parseKey(token, oauthserver.PrefixAccessToken)
	if err != nil {
		return nil, errInvalidToken
	}
	var (
		tokenID     *string
		tokenSecret *string
		scope       *string
		resourceURI *string
		clientID    *string
		userID      *string
		username    *string
		email       *string
	)
	err = h.DB.QueryRow(ctx, `
		SELECT t.token_id, t.token_secret, t.scope, t.resource_uri,
		       c.client_id, u.id, u.username, u.email
		  FROM oauth_tokens t
		  LEFT JOIN oauth_clients c ON t.client_id = c.id
		  LEFT JOIN users u ON t.user_id = u.id
		 WHERE t.token_id = $1 AND t.revoked_at IS NULL`, hex.EncodeToString(id)).Scan(
		&tokenID, &tokenSecret, &scope, &resourceURI, &clientID, &userID, &username, &email)
	if database.IsNoRows(err) {
		return nil, errInvalidToken
	}
	if err != nil {
		return nil, err
	}
	if tokenSecret == nil || tokenID == nil {
		return nil, errInvalidToken
	}
	if !verifyStoredKey(id, matter, *tokenID, *tokenSecret) {
		return nil, errInvalidToken
	}
	out := &oauthTokenData{}
	if resourceURI != nil {
		out.Resource = *resourceURI
	}
	if scope != nil {
		out.Scope = *scope
	}
	if clientID != nil {
		out.ClientID = *clientID
	}
	if userID != nil {
		out.UserID = *userID
	}
	if username != nil {
		out.Username = *username
	}
	if email != nil {
		out.Email = *email
	}
	return out, nil
}

func (h *Handler) parseKey(token, prefix string) (id, matter []byte, err error) {
	if !strings.HasPrefix(token, prefix) {
		return nil, nil, errInvalidToken
	}
	parts := strings.SplitN(token, ".", 3)
	if len(parts) < 2 {
		return nil, nil, errInvalidToken
	}
	keyData, err := base64.RawURLEncoding.DecodeString(parts[0][len(prefix):])
	if err != nil || len(keyData) != 48 {
		return nil, nil, errInvalidToken
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, nil, errInvalidToken
	}
	mac := hmac.New(sha256.New, []byte(h.signingSecret()))
	mac.Write(keyData)
	if !hmac.Equal(mac.Sum(nil), signature) {
		return nil, nil, errInvalidToken
	}
	return keyData[:16], keyData[16:], nil
}

func verifyStoredKey(id, matter []byte, storedID, storedSecret string) bool {
	parts := strings.SplitN(storedSecret, "$", 2)
	if len(parts) != 2 {
		return false
	}
	salt, err1 := base64.RawURLEncoding.DecodeString(parts[0])
	expected, err2 := base64.RawURLEncoding.DecodeString(parts[1])
	if err1 != nil || err2 != nil {
		return false
	}
	providedID := hex.EncodeToString(id)
	idMatches := providedID == strings.ReplaceAll(storedID, "-", "")
	buf := make([]byte, 0, len(salt)+len(id)+len(matter))
	buf = append(buf, salt...)
	buf = append(buf, id...)
	buf = append(buf, matter...)
	hash := sha256.Sum256(buf)
	hashMatches := hmac.Equal(hash[:], expected)
	return idMatches && hashMatches
}

// ---------------------------------------------------------------------------
// Streamable HTTP approximation — GET (SSE)
// ---------------------------------------------------------------------------

func (h *Handler) streamGET(w http.ResponseWriter, r *http.Request) {
	profileID := chi.URLParam(r, "profileId")
	if !generalUUID.MatchString(profileID) {
		httpx.WriteError(w, httpx.Validation("params/profileId must match format \"uuid\""))
		return
	}
	if !strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
		httpx.JSON(w, http.StatusNotAcceptable, map[string]any{
			"jsonrpc": "2.0",
			"error": map[string]any{
				"code":    -32000,
				"message": "Not Acceptable: Client must accept text/event-stream",
			},
			"id": nil,
		})
		return
	}
	user := auth.UserFrom(r.Context())
	if user == nil || user.ID == "" {
		httpx.JSON(w, http.StatusUnauthorized, map[string]any{"error": "Unauthorized"})
		return
	}
	var profileName string
	err := h.DB.QueryRow(r.Context(),
		`SELECT name FROM profiles WHERE id = $1 AND user_id = $2`, profileID, user.ID).Scan(&profileName)
	if database.IsNoRows(err) {
		httpx.JSON(w, http.StatusNotFound, map[string]any{"error": "Profile not found"})
		return
	}
	if err != nil {
		h.fail(w, "Failed to start profile stream", err)
		return
	}
	if err := h.ensureTables(r.Context()); err != nil {
		h.fail(w, "Failed to start profile stream", err)
		return
	}

	header := w.Header()
	header.Set("Content-Type", "text/event-stream")
	header.Set("Cache-Control", "no-cache")
	header.Set("Connection", "keep-alive")
	header.Set("Access-Control-Allow-Origin", "*")
	w.WriteHeader(http.StatusOK)
	mcpclient.Flush(w)

	client := profilemcp.NewClient(h.DB, h.Config, h.Log, profileID, user.ID)
	if err := client.Initialize(r.Context()); err != nil {
		return
	}
	defer func() { _ = client.Close(context.Background()) }()

	sseSessionID := "profile_" + user.ID + "_" + profileID + "_" + itoa(time.Now().UnixMilli())
	var writeMu sync.Mutex
	send := func(event, data string) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		return mcpclient.WriteEvent(w, event, data)
	}
	lastEndpoint := time.Time{}
	ctx := gate.WithClient(r.Context(), h.clientLabel(r))
	for {
		if ctx.Err() != nil {
			return
		}
		if time.Since(lastEndpoint) > 299*time.Second {
			lastEndpoint = time.Now()
			sid, err := mcpclient.SealWithTTL(sseSessionID, h.Config.SessionSecret, 5*time.Minute)
			if err != nil {
				return
			}
			endpoint := h.Config.CORSOrigin + "/api/mcp/sse?" + encodeQueryValue("sid", sid)
			if err := send("endpoint", endpoint); err != nil {
				return
			}
		}

		messages, err := h.consumeQueue(ctx, sseSessionID)
		if err != nil {
			return
		}
		for _, raw := range messages {
			data := map[string]any{}
			if err := json.Unmarshal(raw, &data); err != nil {
				continue
			}
			response := h.handleStreamMessage(ctx, client, profileName, data)
			if response == nil {
				continue
			}
			encoded, err := json.Marshal(response)
			if err != nil {
				continue
			}
			if err := send("message", string(encoded)); err != nil {
				return
			}
		}

		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}

func (h *Handler) consumeQueue(ctx context.Context, sseSessionID string) ([][]byte, error) {
	rows, err := h.DB.Query(ctx, `
		WITH rows AS (DELETE FROM sse_session_queue WHERE sse_session_id = $1 RETURNING *)
		SELECT data FROM rows ORDER BY rows.created_at ASC`, sseSessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := [][]byte{}
	for rows.Next() {
		var data []byte
		if err := rows.Scan(&data); err != nil {
			return nil, err
		}
		out = append(out, data)
	}
	return out, rows.Err()
}

// handleStreamMessage implements the §8.3 dispatch table.
func (h *Handler) handleStreamMessage(ctx context.Context, client *profilemcp.Session, profileName string, msg map[string]any) map[string]any {
	method, _ := msg["method"].(string)
	id := msg["id"]
	withID := func(result any) map[string]any {
		out := map[string]any{"jsonrpc": "2.0", "id": id}
		if result != nil {
			out["result"] = result
		}
		return out
	}
	rpcError := func(code int, message string) map[string]any {
		return map[string]any{
			"jsonrpc": "2.0",
			"id":      id,
			"error":   map[string]any{"code": code, "message": message},
		}
	}
	switch method {
	case "initialize":
		result := h.initializeResult(nil, profileName, "2025-06-18", true)
		response := result
		response["id"] = id
		return response
	case "initialized":
		return nil
	case "tools/list":
		tools, err := client.ListTools(ctx)
		var denial *agents.Denial
		if errors.As(err, &denial) {
			return rpcError(codeDenied, denial.Message)
		}
		if err != nil {
			return rpcError(-32603, "Internal error")
		}
		return withID(map[string]any{"tools": tools})
	case "tools/call":
		params, _ := msg["params"].(map[string]any)
		name, _ := params["name"].(string)
		var arguments json.RawMessage
		if raw, ok := params["arguments"]; ok {
			if encoded, err := json.Marshal(raw); err == nil {
				arguments = encoded
			}
		}
		if name == "" {
			name, _ = msg["name"].(string)
		}
		if arguments == nil {
			if raw, ok := msg["arguments"]; ok {
				if encoded, err := json.Marshal(raw); err == nil {
					arguments = encoded
				}
			}
		}
		result, err := client.CallTool(ctx, name, arguments)
		var limited *gate.RateLimitError
		if errors.As(err, &limited) {
			return rpcError(codeRateLimited, limited.Message)
		}
		if err != nil {
			return rpcError(-32603, "Internal error")
		}
		return withID(json.RawMessage(result))
	case "resources/list":
		return withID(map[string]any{"resources": []any{}})
	case "resources/read":
		return rpcError(-32601, "Resources not implemented")
	case "prompts/list":
		return withID(map[string]any{"prompts": []any{}})
	case "prompts/get":
		return rpcError(-32601, "Prompts not implemented")
	default:
		return rpcError(-32601, "Method not found")
	}
}

func encodeQueryValue(key, value string) string {
	encoded := url.QueryEscape(value)
	encoded = strings.ReplaceAll(encoded, "%2A", "*")
	return key + "=" + encoded
}

// ---------------------------------------------------------------------------
// Streamable HTTP approximation — POST
// ---------------------------------------------------------------------------

func (h *Handler) streamPOST(w http.ResponseWriter, r *http.Request) {
	profileID := chi.URLParam(r, "profileId")
	if !generalUUID.MatchString(profileID) {
		httpx.WriteError(w, httpx.Validation("params/profileId must match format \"uuid\""))
		return
	}
	accept := r.Header.Get("Accept")
	if !strings.Contains(accept, "application/json") || !strings.Contains(accept, "text/event-stream") {
		httpx.JSON(w, http.StatusNotAcceptable, map[string]any{
			"jsonrpc": "2.0",
			"error": map[string]any{
				"code":    -32000,
				"message": "Not Acceptable: Client must accept both application/json and text/event-stream",
			},
			"id": nil,
		})
		return
	}
	user := auth.UserFrom(r.Context())
	if user == nil || user.ID == "" {
		httpx.JSON(w, http.StatusUnauthorized, map[string]any{"error": "Unauthorized"})
		return
	}
	var profileName string
	err := h.DB.QueryRow(r.Context(),
		`SELECT name FROM profiles WHERE id = $1 AND user_id = $2`, profileID, user.ID).Scan(&profileName)
	if database.IsNoRows(err) {
		httpx.JSON(w, http.StatusNotFound, map[string]any{"error": "Profile not found"})
		return
	}
	if err != nil {
		h.fail(w, "Failed to handle profile message", err)
		return
	}

	var message map[string]any
	if err := httpx.DecodeJSON(r, &message); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if message == nil {
		message = map[string]any{}
	}
	id, hasID := message["id"]
	if !hasID || !jsTruthy(id) {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	method, _ := message["method"].(string)
	switch method {
	case "initialize":
		httpx.JSON(w, http.StatusOK, h.initializeResult(marshalID(id), profileName, "2025-06-18", true))
	case "tools/list":
		client := profilemcp.NewClient(h.DB, h.Config, h.Log, profileID, user.ID)
		defer func() { _ = client.Close(context.Background()) }()
		if err := client.Initialize(r.Context()); err != nil {
			httpx.JSON(w, http.StatusOK, map[string]any{
				"jsonrpc": "2.0",
				"id":      id,
				"error":   map[string]any{"code": -32603, "message": "Internal error"},
			})
			return
		}
		tools, err := client.ListTools(r.Context())
		if err != nil {
			httpx.JSON(w, http.StatusOK, map[string]any{
				"jsonrpc": "2.0",
				"id":      id,
				"error":   map[string]any{"code": -32603, "message": "Internal error"},
			})
			return
		}
		httpx.JSON(w, http.StatusOK, map[string]any{
			"jsonrpc": "2.0",
			"id":      id,
			"result":  map[string]any{"tools": tools},
		})
	default:
		httpx.JSON(w, http.StatusOK, map[string]any{
			"jsonrpc": "2.0",
			"id":      id,
			"error":   map[string]any{"code": -32601, "message": "Method not supported yet"},
		})
	}
}

func marshalID(id any) json.RawMessage {
	raw, err := json.Marshal(id)
	if err != nil {
		return nil
	}
	return raw
}

func jsTruthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case string:
		return x != ""
	case bool:
		return x
	case float64:
		return x != 0
	default:
		return true
	}
}

// ---------------------------------------------------------------------------
// POST /api/api/mcp/messages?sid=
// ---------------------------------------------------------------------------

func (h *Handler) messages(w http.ResponseWriter, r *http.Request) {
	sid := httpx.Query(r, "sid", "")
	if sid == "" {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	sessionID, err := mcpclient.UnsealString(sid, h.Config.SessionSecret)
	if err != nil || sessionID == "" {
		httpx.JSON(w, http.StatusBadRequest, map[string]any{"message": "Invalid session ID"})
		return
	}
	var body any
	if err := httpx.DecodeJSON(r, &body); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if err := h.ensureTables(r.Context()); err != nil {
		h.fail(w, "Failed to enqueue message", err)
		return
	}
	raw, err := json.Marshal(body)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if _, err := h.DB.Exec(r.Context(),
		`INSERT INTO sse_session_queue (sse_session_id, data, created_at) VALUES ($1, $2, NOW())`,
		sessionID, string(raw)); err != nil {
		h.fail(w, "Failed to enqueue message", err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"status": "ok"})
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
