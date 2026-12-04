// Package openapiservers registers REST APIs described by OpenAPI 3.0/3.1 as
// MCP servers served by the gateway itself (mcp_servers.kind = 'openapi').
//
// Registering a spec follows the registry's normal flow: an owner submits it
// (status pending, a mcp_server_reviews row) and an admin approves it with
// POST /api/mcp/servers/{id}/review; a registry manager's own submission is
// published immediately, like the other create path.
package openapiservers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"mcp-relay/api/internal/a2a"
	"mcp-relay/api/internal/audit"
	"mcp-relay/api/internal/auth"
	"mcp-relay/api/internal/config"
	"mcp-relay/api/internal/database"
	"mcp-relay/api/internal/gate"
	"mcp-relay/api/internal/httpx"
	"mcp-relay/api/internal/openapitools"
	"mcp-relay/api/internal/rbac"
	"mcp-relay/api/internal/security"
	"mcp-relay/api/internal/toolpins"
)

// fetchTimeout bounds one spec download.
const fetchTimeout = 10 * time.Second

// namePattern keeps a server name usable as a tool-name prefix.
var namePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

// Handler serves /api/openapi-servers*.
type Handler struct {
	DB     *database.DB
	Config *config.Config
	Auth   *auth.Service
	RBAC   *rbac.Service
	Audit  *audit.Service
	Log    *slog.Logger

	http *http.Client
}

// Register mounts the routes.
func (h *Handler) Register(r chi.Router) {
	h.http = &http.Client{
		Timeout:       fetchTimeout,
		Transport:     a2a.NewTransport(func() []string { return h.Config.OpenAPIAllowInternalHosts }),
		CheckRedirect: a2a.CheckRedirect,
	}
	authed := h.Auth.Authenticate
	r.With(authed).Get("/api/openapi-servers", h.list)
	r.With(authed).Post("/api/openapi-servers", h.create)
	r.With(authed).Post("/api/openapi-servers/preview", h.preview)
	r.With(authed).Get("/api/openapi-servers/{id}", h.get)
	r.With(authed).Post("/api/openapi-servers/{id}/refresh", h.refresh)
	r.With(authed).Delete("/api/openapi-servers/{id}", h.remove)
}

func (h *Handler) user(w http.ResponseWriter, r *http.Request) *auth.User {
	u := auth.UserFrom(r.Context())
	if u == nil || u.ID == "" {
		httpx.JSON(w, http.StatusUnauthorized, map[string]any{"error": "Unauthorized"})
		return nil
	}
	return u
}

func (h *Handler) manager(r *http.Request, userID string) bool {
	return h.RBAC != nil && h.RBAC.HasCapability(r.Context(), userID, rbac.ManageRegistry)
}

func (h *Handler) logAudit(ctx context.Context, event, userID string, details map[string]any) {
	if h.Audit == nil {
		return
	}
	h.Audit.MustLog(ctx, event, userID, details)
}

type serverRow struct {
	ID          string
	Name        string
	Description *string
	Status      string
	BaseURL     *string
	SpecURL     *string
	Spec        []byte
	AuthConfig  []byte
	SubmitterID string
	CreatedAt   time.Time
	ModifiedAt  time.Time
}

const serverColumns = `id, name, description, status, base_url, openapi_spec_url, openapi_spec,
	auth_config, submitter_id::text, created_at, modified_at`

func (h *Handler) loadServer(ctx context.Context, id string) (serverRow, error) {
	var row serverRow
	err := h.DB.QueryRow(ctx, `SELECT `+serverColumns+` FROM mcp_servers WHERE id = $1 AND kind = 'openapi'`, id).
		Scan(&row.ID, &row.Name, &row.Description, &row.Status, &row.BaseURL, &row.SpecURL, &row.Spec,
			&row.AuthConfig, &row.SubmitterID, &row.CreatedAt, &row.ModifiedAt)
	return row, err
}

// specInput is what a create/preview body carries for the document.
type specInput struct {
	Spec    []byte
	SpecURL string
}

func (h *Handler) readSpec(r *http.Request, body map[string]any) (specInput, error) {
	rawSpec, hasSpec := body["spec"]
	specURL := httpx.StringOr(body, "spec_url", "")
	hasURL := strings.TrimSpace(specURL) != ""
	if hasSpec == hasURL {
		return specInput{}, httpx.Validation("send exactly one of spec or spec_url")
	}
	if hasURL {
		if err := a2a.ValidateURL(specURL); err != nil {
			return specInput{}, httpx.Validation("spec_url " + err.Error())
		}
		doc, err := h.fetch(r.Context(), specURL)
		if err != nil {
			return specInput{}, httpx.BadRequest("failed to fetch spec_url: " + err.Error())
		}
		return specInput{Spec: doc, SpecURL: specURL}, nil
	}
	switch v := rawSpec.(type) {
	case string:
		if len(v) > openapitools.MaxSpecBytes {
			return specInput{}, httpx.Validation("spec is too large")
		}
		return specInput{Spec: []byte(v)}, nil
	case map[string]any:
		doc, err := json.Marshal(v)
		if err != nil {
			return specInput{}, httpx.Validation("spec must be a JSON document")
		}
		if len(doc) > openapitools.MaxSpecBytes {
			return specInput{}, httpx.Validation("spec is too large")
		}
		return specInput{Spec: doc}, nil
	default:
		return specInput{}, httpx.Validation("spec must be a JSON document or its JSON text")
	}
}

func (h *Handler) fetch(ctx context.Context, rawURL string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := h.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, openapitools.MaxSpecBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > openapitools.MaxSpecBytes {
		return nil, fmt.Errorf("spec is larger than %d bytes", openapitools.MaxSpecBytes)
	}
	return body, nil
}

// sealAuth stores the credential sealed, like the MCP registry does with
// client secrets. Only the shape is returned to clients.
func (h *Handler) sealAuth(raw any) ([]byte, string, error) {
	cfg, _ := raw.(map[string]any)
	if cfg == nil || len(cfg) == 0 {
		return []byte(`{"type":"none"}`), "none", nil
	}
	typ := strings.ToLower(strings.TrimSpace(httpx.StringOr(cfg, "type", "none")))
	stored := map[string]any{"type": typ}
	switch typ {
	case "none":
		return []byte(`{"type":"none"}`), "none", nil
	case "bearer", "apikey":
		token, _ := cfg["token"].(string)
		if strings.TrimSpace(token) == "" {
			return nil, "", httpx.Validation("auth.token is required for bearer auth")
		}
		sealed, err := security.IronSeal(token, h.Config.IronSecret)
		if err != nil {
			return nil, "", err
		}
		stored["type"], stored["token"] = "bearer", sealed
	case "header":
		header, _ := cfg["header"].(string)
		token, _ := cfg["token"].(string)
		if strings.TrimSpace(header) == "" || strings.TrimSpace(token) == "" {
			return nil, "", httpx.Validation("auth.header and auth.token are required for header auth")
		}
		sealed, err := security.IronSeal(token, h.Config.IronSecret)
		if err != nil {
			return nil, "", err
		}
		stored["header"], stored["token"] = header, sealed
	case "basic":
		username, _ := cfg["username"].(string)
		password, _ := cfg["password"].(string)
		if strings.TrimSpace(username) == "" {
			return nil, "", httpx.Validation("auth.username is required for basic auth")
		}
		sealed, err := security.IronSeal(password, h.Config.IronSecret)
		if err != nil {
			return nil, "", err
		}
		stored["username"], stored["password"] = username, sealed
	default:
		return nil, "", httpx.Validation("auth.type must be none, bearer, header or basic")
	}
	encoded, err := json.Marshal(stored)
	if err != nil {
		return nil, "", err
	}
	return encoded, "apikey", nil
}

func authShape(raw []byte) map[string]any {
	out := map[string]any{"type": "none"}
	if len(raw) == 0 {
		return out
	}
	var cfg map[string]any
	if json.Unmarshal(raw, &cfg) != nil {
		return out
	}
	for _, key := range []string{"type", "header", "username"} {
		if v, ok := cfg[key]; ok && v != "" {
			out[key] = v
		}
	}
	return out
}

// baseURL picks the body's base_url, else what the document declares.
func baseURL(body map[string]any, api *openapitools.API) (string, error) {
	raw := strings.TrimSpace(httpx.StringOr(body, "base_url", ""))
	if raw == "" {
		raw = strings.TrimSpace(api.BaseURL)
	}
	if raw == "" {
		return "", httpx.Validation("base_url is required (send base_url or declare servers[0].url)")
	}
	if err := a2a.ValidateURL(raw); err != nil {
		return "", httpx.Validation("base_url " + err.Error())
	}
	return strings.TrimRight(raw, "/"), nil
}

// toolsMetadata mirrors discovery's shape so gate.LoadRules classifies the
// generated tools (read/write/destructive) without a database round trip to
// the API.
func toolsMetadata(serverName string, api *openapitools.API) []byte {
	prefix := gate.ServerToolPrefix(serverName)
	tools := make([]map[string]any, 0, len(api.Tools))
	for _, tool := range api.Tools {
		tools = append(tools, map[string]any{
			"name":        prefix + tool.Name,
			"annotations": api.Annotations()[tool.Name],
		})
	}
	raw, _ := json.Marshal(map[string]any{"tools": tools})
	return raw
}

// registryTools is the server's allowed_tools list: every operation enabled,
// in the shape profile installations validate a tool selection against.
func registryTools(api *openapitools.API) []byte {
	out := make([]map[string]any, 0, len(api.Tools))
	for _, tool := range api.Tools {
		out = append(out, map[string]any{
			"name": tool.Name, "enabled": true, "description": tool.Description, "inputSchema": tool.InputSchema,
		})
	}
	raw, _ := json.Marshal(out)
	return raw
}

// pinTools returns the tools as the pin table wants them (upstream names).
func pinTools(api *openapitools.API) []toolpins.Tool {
	out := make([]toolpins.Tool, 0, len(api.Tools))
	for _, tool := range api.Tools {
		raw, _ := json.Marshal(tool.InputSchema)
		out = append(out, toolpins.Tool{Name: tool.Name, Description: tool.Description, InputSchema: raw})
	}
	return out
}

func toolJSON(api *openapitools.API) []map[string]any {
	out := make([]map[string]any, 0, len(api.Tools))
	for _, tool := range api.Tools {
		out = append(out, map[string]any{
			"name":         tool.Name,
			"description":  tool.Description,
			"method":       tool.Method,
			"path":         tool.Path,
			"risk":         tool.Risk,
			"input_schema": tool.InputSchema,
		})
	}
	return out
}

func (h *Handler) preview(w http.ResponseWriter, r *http.Request) {
	if h.user(w, r) == nil {
		return
	}
	body, err := httpx.DecodeMap(r)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	input, err := h.readSpec(r, body)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	api, err := openapitools.Parse(input.Spec)
	if err != nil {
		httpx.WriteError(w, httpx.BadRequest(err.Error()))
		return
	}
	base, err := baseURL(body, api)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{
		"title": api.Title, "version": api.Version, "base_url": base,
		"spec_url": input.SpecURL, "tools": toolJSON(api),
	})
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request) {
	user := h.user(w, r)
	if user == nil {
		return
	}
	body, err := httpx.DecodeMap(r)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	name := strings.ToLower(strings.TrimSpace(httpx.StringOr(body, "name", "")))
	if !namePattern.MatchString(name) {
		httpx.WriteError(w, httpx.Validation("name must be 1-64 characters: a-z, 0-9, _ or -"))
		return
	}
	var exists bool
	if err := h.DB.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM mcp_servers WHERE name = $1)`, name).Scan(&exists); err != nil {
		h.fail(w, "Failed to create OpenAPI server", err)
		return
	}
	if exists {
		httpx.JSON(w, http.StatusBadRequest, map[string]any{"error": fmt.Sprintf("Server with name '%s' already exists", name)})
		return
	}

	input, err := h.readSpec(r, body)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	api, err := openapitools.Parse(input.Spec)
	if err != nil {
		httpx.WriteError(w, httpx.BadRequest(err.Error()))
		return
	}
	base, err := baseURL(body, api)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	authConfig, authType, err := h.sealAuth(body["auth"])
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	description := strings.TrimSpace(httpx.StringOr(body, "description", ""))
	var descriptionArg any
	if description != "" {
		descriptionArg = description
	}
	status := "pending"
	if h.manager(r, user.ID) {
		status = "published"
	}
	metadata := toolsMetadata(name, api)

	var id string
	err = h.DB.QueryRow(r.Context(), `
		INSERT INTO mcp_servers (name, description, endpoint, transport, auth_type, auth_config,
		                         headers, allowed_tools, representative_queries, submitter_id, status,
		                         tools_metadata, kind, openapi_spec, openapi_spec_url, base_url)
		VALUES ($1, $2, $3, 'http', $4, $5, '{}', $12, '[]', $6, $7, $8, 'openapi', $9, NULLIF($10, ''), $11)
		RETURNING id`,
		name, descriptionArg, base, authType, string(authConfig), user.ID, status,
		string(metadata), string(input.Spec), input.SpecURL, base, string(registryTools(api))).Scan(&id)
	if err != nil {
		h.fail(w, "Failed to create OpenAPI server", err)
		return
	}
	if status == "pending" {
		snapshot, _ := json.Marshal(map[string]any{
			"name": name, "endpoint": base, "transport": "http", "auth_type": authType,
			"auth_config": json.RawMessage(authConfig), "headers": map[string]any{},
			"allowed_tools": json.RawMessage(registryTools(api)), "logo_key": nil,
			"submitted_at": httpx.NowISO(), "submitted_by": user.ID,
			"description": descriptionArg,
		})
		if _, err := h.DB.Exec(r.Context(), `
			INSERT INTO mcp_server_reviews (server_id, old_status, new_status, config_snapshot)
			VALUES ($1, 'draft', 'submitted', $2)`, id, string(snapshot)); err != nil {
			h.fail(w, "Failed to submit OpenAPI server for review", err)
			return
		}
	}
	if _, err := toolpins.Sync(r.Context(), h.DB, id, pinTools(api)); err != nil {
		h.fail(w, "Failed to pin the registered tools", err)
		return
	}
	h.logAudit(r.Context(), audit.EventOpenAPIServerRegistered, user.ID, map[string]any{
		"server_id": id, "server_name": name, "base_url": base, "spec_url": input.SpecURL,
		"tools": len(api.Tools), "status": status,
	})
	h.respond(w, r, id, http.StatusCreated)
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	user := h.user(w, r)
	if user == nil {
		return
	}
	query := `SELECT id, name, description, status, base_url, openapi_spec_url, modified_at,
	                 jsonb_array_length(COALESCE(tools_metadata->'tools', '[]'::jsonb))
	            FROM mcp_servers WHERE kind = 'openapi'`
	args := []any{}
	if !h.manager(r, user.ID) {
		args = append(args, user.ID)
		query += fmt.Sprintf(` AND (status = 'published' OR submitter_id = $%d)`, len(args))
	}
	if httpx.QueryBool(r, "my", false) {
		args = append(args, user.ID)
		query += fmt.Sprintf(` AND submitter_id = $%d`, len(args))
	}
	query += ` ORDER BY modified_at DESC`
	rows, err := h.DB.Query(r.Context(), query, args...)
	if err != nil {
		h.fail(w, "Failed to list OpenAPI servers", err)
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var (
			id, name, status              string
			description, specURL, baseURL *string
			modified                      time.Time
			count                         int
		)
		if err := rows.Scan(&id, &name, &description, &status, &baseURL, &specURL, &modified, &count); err != nil {
			h.fail(w, "Failed to list OpenAPI servers", err)
			return
		}
		out = append(out, map[string]any{
			"id": id, "name": name, "description": nullable(description), "status": status,
			"base_url": nullable(baseURL), "spec_url": nullable(specURL),
			"tool_count": count, "modified_at": httpx.ISOString(modified), "kind": "openapi",
		})
	}
	if err := rows.Err(); err != nil {
		h.fail(w, "Failed to list OpenAPI servers", err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"servers": out})
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request) {
	user := h.user(w, r)
	if user == nil {
		return
	}
	h.respond(w, r, httpx.PathParam(r, "id"), http.StatusOK)
}

func (h *Handler) respond(w http.ResponseWriter, r *http.Request, id string, status int) {
	user := auth.UserFrom(r.Context())
	row, err := h.loadServer(r.Context(), id)
	if errors.Is(err, pgx.ErrNoRows) {
		httpx.JSON(w, http.StatusNotFound, map[string]any{"error": "OpenAPI server not found"})
		return
	}
	if err != nil {
		h.fail(w, "Failed to load OpenAPI server", err)
		return
	}
	if row.Status != "published" && row.SubmitterID != user.ID && !h.manager(r, user.ID) {
		httpx.JSON(w, http.StatusNotFound, map[string]any{"error": "OpenAPI server not found"})
		return
	}
	api, err := openapitools.Parse(row.Spec)
	if err != nil {
		h.fail(w, "Stored OpenAPI document is invalid", err)
		return
	}
	var changed int
	_ = h.DB.QueryRow(r.Context(),
		`SELECT count(*) FROM tool_pins WHERE server_id = $1 AND state = 'changed'`, id).Scan(&changed)
	httpx.JSON(w, status, map[string]any{
		"id": row.ID, "name": row.Name, "description": nullable(row.Description),
		"status": row.Status, "kind": "openapi", "base_url": nullable(row.BaseURL),
		"spec_url": nullable(row.SpecURL), "auth": authShape(row.AuthConfig),
		"title": api.Title, "version": api.Version, "tools": toolJSON(api),
		"tool_changes": changed, "submitter_id": row.SubmitterID,
		"created_at": httpx.ISOString(row.CreatedAt), "modified_at": httpx.ISOString(row.ModifiedAt),
	})
}

func (h *Handler) refresh(w http.ResponseWriter, r *http.Request) {
	user := h.user(w, r)
	if user == nil {
		return
	}
	id := httpx.PathParam(r, "id")
	row, err := h.loadServer(r.Context(), id)
	if errors.Is(err, pgx.ErrNoRows) {
		httpx.JSON(w, http.StatusNotFound, map[string]any{"error": "OpenAPI server not found"})
		return
	}
	if err != nil {
		h.fail(w, "Failed to load OpenAPI server", err)
		return
	}
	if row.SubmitterID != user.ID && !h.manager(r, user.ID) {
		httpx.JSON(w, http.StatusForbidden, map[string]any{"error": "Only the owner or a registry manager may refresh this server"})
		return
	}
	body, err := httpx.DecodeMap(r)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	spec := row.Spec
	specURL := ""
	if row.SpecURL != nil {
		specURL = *row.SpecURL
	}
	inputBody := map[string]any{}
	if raw, ok := body["spec"]; ok {
		inputBody["spec"] = raw
	}
	if value := httpx.StringOr(body, "spec_url", ""); value != "" {
		inputBody["spec_url"] = value
	}
	if len(inputBody) > 0 {
		// Explicit re-upload, same rules as create.
		input, err := h.readSpec(r, inputBody)
		if err != nil {
			httpx.WriteError(w, err)
			return
		}
		if len(input.Spec) > 0 {
			spec, specURL = input.Spec, input.SpecURL
		}
	} else if specURL != "" {
		doc, err := h.fetch(r.Context(), specURL)
		if err != nil {
			httpx.JSON(w, http.StatusBadGateway, map[string]any{"error": "failed to fetch spec_url: " + err.Error()})
			return
		}
		spec = doc
	}
	api, err := openapitools.Parse(spec)
	if err != nil {
		httpx.WriteError(w, httpx.BadRequest(err.Error()))
		return
	}
	baseRaw := map[string]any{}
	if row.BaseURL != nil {
		baseRaw["base_url"] = *row.BaseURL
	}
	if value := httpx.StringOr(body, "base_url", ""); value != "" {
		baseRaw["base_url"] = value
	}
	base, err := baseURL(baseRaw, api)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	if _, err := h.DB.Exec(r.Context(), `
		UPDATE mcp_servers SET openapi_spec = $2, openapi_spec_url = NULLIF($3, ''), base_url = $4,
		                       endpoint = $4, tools_metadata = $5, allowed_tools = $6, modified_at = now()
		 WHERE id = $1`,
		id, string(spec), specURL, base, string(toolsMetadata(row.Name, api)), string(registryTools(api))); err != nil {
		h.fail(w, "Failed to refresh OpenAPI server", err)
		return
	}
	pins, err := toolpins.Sync(r.Context(), h.DB, id, pinTools(api))
	if err != nil {
		h.fail(w, "Failed to pin refreshed tools", err)
		return
	}
	changed := 0
	for _, pin := range pins {
		if pin.State == toolpins.StateChanged {
			changed++
		}
	}
	h.logAudit(r.Context(), audit.EventOpenAPIServerRefreshed, user.ID, map[string]any{
		"server_id": id, "server_name": row.Name, "tools": len(api.Tools), "changed": changed,
	})
	h.respond(w, r, id, http.StatusOK)
}

func (h *Handler) remove(w http.ResponseWriter, r *http.Request) {
	user := h.user(w, r)
	if user == nil {
		return
	}
	id := httpx.PathParam(r, "id")
	row, err := h.loadServer(r.Context(), id)
	if errors.Is(err, pgx.ErrNoRows) {
		httpx.JSON(w, http.StatusNotFound, map[string]any{"error": "OpenAPI server not found"})
		return
	}
	if err != nil {
		h.fail(w, "Failed to load OpenAPI server", err)
		return
	}
	if row.SubmitterID != user.ID && !h.manager(r, user.ID) {
		httpx.JSON(w, http.StatusForbidden, map[string]any{"error": "Only the owner or a registry manager may delete this server"})
		return
	}
	if _, err := h.DB.Exec(r.Context(), `DELETE FROM mcp_servers WHERE id = $1`, id); err != nil {
		h.fail(w, "Failed to delete OpenAPI server", err)
		return
	}
	h.logAudit(r.Context(), audit.EventOpenAPIServerDeleted, user.ID, map[string]any{
		"server_id": id, "server_name": row.Name,
	})
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) fail(w http.ResponseWriter, message string, err error) {
	if h.Log != nil {
		h.Log.Error(message, "error", err)
	}
	httpx.JSON(w, http.StatusInternalServerError, map[string]any{"error": message})
}

func nullable(s *string) any {
	if s == nil || *s == "" {
		return nil
	}
	return *s
}
