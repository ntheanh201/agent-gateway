// Package profiles implements the profile CRUD and profile-server installation
// routes (/api/profiles*).
package profiles

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgconn"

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

// Handler serves the profile routes.
type Handler struct {
	DB      *database.DB
	Config  *config.Config
	Auth    *auth.Service
	RBAC    *rbac.Service
	Audit   *audit.Service
	Storage *storage.Service
	Log     *slog.Logger
}

// NewHandler builds the profile handler.
func NewHandler(db *database.DB, cfg *config.Config, a *auth.Service, rb *rbac.Service, au *audit.Service, st *storage.Service, log *slog.Logger) *Handler {
	return &Handler{DB: db, Config: cfg, Auth: a, RBAC: rb, Audit: au, Storage: st, Log: log}
}

// Register mounts the profile routes. The static /public route is registered
// before /{id}.
func (h *Handler) Register(r chi.Router) {
	authenticated := h.Auth.Authenticate
	r.Get("/api/profiles/public", h.listPublic)
	r.With(authenticated).Get("/api/profiles", h.list)
	r.With(authenticated).Post("/api/profiles", h.create)
	r.With(authenticated).Get("/api/profiles/{id}", h.get)
	r.With(authenticated).Put("/api/profiles/{id}", h.update)
	r.With(authenticated).Delete("/api/profiles/{id}", h.remove)
	r.With(authenticated).Post("/api/profiles/{id}/servers", h.installServer)
	r.With(authenticated).Put("/api/profiles/{profileId}/servers/{serverId}", h.updateInstallation)
	r.With(authenticated).Delete("/api/profiles/{profileId}/servers/{serverId}", h.deleteInstallation)
	r.With(authenticated).Get("/api/profiles/{profileId}/servers/{serverId}/config", h.getInstallationConfig)
	r.With(authenticated, h.RBAC.RequireUserProfileManager).Post("/api/profiles/{id}/deactivate", h.deactivate)
	r.With(authenticated, h.RBAC.RequireUserProfileManager).Post("/api/profiles/{id}/reactivate", h.reactivate)
}

func (h *Handler) currentUser(w http.ResponseWriter, r *http.Request) *auth.User {
	u := auth.UserFrom(r.Context())
	if u == nil || u.ID == "" {
		httpx.JSON(w, http.StatusUnauthorized, map[string]any{"error": "Unauthorized"})
		return nil
	}
	return u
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

type profileRow struct {
	ID          string
	Name        string
	Description *string
	UserID      string
	IsPublic    *bool
	CreatedAt   time.Time
	ModifiedAt  time.Time
}

func profileJSON(p profileRow) map[string]any {
	var isPublic any
	if p.IsPublic != nil {
		isPublic = *p.IsPublic
	}
	return map[string]any{
		"id":          p.ID,
		"name":        p.Name,
		"description": nullable(p.Description),
		"user_id":     p.UserID,
		"is_public":   isPublic,
		"created_at":  httpx.ISOString(p.CreatedAt),
		"modified_at": httpx.ISOString(p.ModifiedAt),
	}
}

func nullable[T any](v *T) any {
	if v == nil {
		return nil
	}
	return *v
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	user := h.currentUser(w, r)
	if user == nil {
		return
	}
	rows, err := h.DB.Query(r.Context(), `
		SELECT p.id, p.name, p.description, p.user_id, p.is_public, p.created_at, p.modified_at,
		       COUNT(CASE WHEN ps.status != 'draft' THEN 1 END) AS server_count,
		       COUNT(CASE WHEN ps.status = 'active' THEN 1 END) AS enabled_server_count
		  FROM profiles p
		  LEFT JOIN profile_servers ps ON p.id = ps.profile_id
		 WHERE p.user_id = $1
		 GROUP BY p.id
		 ORDER BY p.name = 'default' DESC, p.created_at ASC`, user.ID)
	if err != nil {
		h.fail(w, "Failed to list profiles", err)
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var (
			p          profileRow
			serverCnt  int64
			enabledCnt int64
		)
		if err := rows.Scan(&p.ID, &p.Name, &p.Description, &p.UserID, &p.IsPublic,
			&p.CreatedAt, &p.ModifiedAt, &serverCnt, &enabledCnt); err != nil {
			h.fail(w, "Failed to list profiles", err)
			return
		}
		item := profileJSON(p)
		// node-postgres serialises int8/COUNT as JSON strings.
		item["server_count"] = fmt.Sprintf("%d", serverCnt)
		item["enabled_server_count"] = fmt.Sprintf("%d", enabledCnt)
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		h.fail(w, "Failed to list profiles", err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"profiles": out})
}

func (h *Handler) listPublic(w http.ResponseWriter, r *http.Request) {
	rows, err := h.DB.Query(r.Context(), `
		SELECT p.id, p.name, p.description, p.created_at, u.username, COUNT(ps.id) AS server_count
		  FROM profiles p
		  JOIN users u ON p.user_id = u.id
		  LEFT JOIN profile_servers ps ON p.id = ps.profile_id AND ps.status = 'active'
		 WHERE p.is_public = true
		 GROUP BY p.id, u.username
		 ORDER BY p.created_at DESC`)
	if err != nil {
		h.fail(w, "Failed to list public profiles", err)
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var (
			id          string
			name        string
			description *string
			createdAt   time.Time
			username    string
			count       int64
		)
		if err := rows.Scan(&id, &name, &description, &createdAt, &username, &count); err != nil {
			h.fail(w, "Failed to list public profiles", err)
			return
		}
		out = append(out, map[string]any{
			"id":           id,
			"name":         name,
			"description":  nullable(description),
			"created_at":   httpx.ISOString(createdAt),
			"username":     username,
			"server_count": fmt.Sprintf("%d", count),
		})
	}
	if err := rows.Err(); err != nil {
		h.fail(w, "Failed to list public profiles", err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"profiles": out})
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request) {
	user := h.currentUser(w, r)
	if user == nil {
		return
	}
	id := chi.URLParam(r, "id")
	var (
		p        profileRow
		username string
	)
	err := h.DB.QueryRow(r.Context(), `
		SELECT p.id, p.name, p.description, p.user_id, p.is_public, p.created_at, p.modified_at, u.username
		  FROM profiles p
		  JOIN users u ON p.user_id = u.id
		 WHERE p.id = $1 AND (p.user_id = $2 OR p.is_public = true)`, id, user.ID).Scan(
		&p.ID, &p.Name, &p.Description, &p.UserID, &p.IsPublic, &p.CreatedAt, &p.ModifiedAt, &username)
	if database.IsNoRows(err) {
		httpx.JSON(w, http.StatusNotFound, map[string]any{"error": "Profile not found"})
		return
	}
	if err != nil {
		h.fail(w, "Failed to get profile", err)
		return
	}

	serverRows, err := h.DB.Query(r.Context(), `
		SELECT ps.id, ps.profile_id, ps.server_id, ps.name, ps.config, ps.status,
		       ps.oauth_token_id, ps.allowed_tools, ps.dcr_client, ps.created_at, ps.modified_at,
		       ms.name AS server_name, ms.description AS server_description,
		       ms.endpoint, ms.transport, ms.auth_type, ms.status AS server_status, ms.logo_key
		  FROM profile_servers ps
		  JOIN mcp_servers ms ON ps.server_id = ms.id
		 WHERE ps.profile_id = $1 AND ps.status != 'draft'
		 ORDER BY ps.name ASC`, id)
	if err != nil {
		h.fail(w, "Failed to get profile", err)
		return
	}
	defer serverRows.Close()
	servers := []map[string]any{}
	for serverRows.Next() {
		var (
			iID, iProfileID, iServerID, iName string
			configRaw, allowedTools, dcrRaw   []byte
			status                            string
			oauthTokenID                      *string
			createdAt, modifiedAt             time.Time
			serverName                        string
			serverDescription                 *string
			endpoint, transport, authType     string
			serverStatus                      string
			logoKey                           *string
		)
		if err := serverRows.Scan(&iID, &iProfileID, &iServerID, &iName, &configRaw, &status,
			&oauthTokenID, &allowedTools, &dcrRaw, &createdAt, &modifiedAt,
			&serverName, &serverDescription, &endpoint, &transport, &authType, &serverStatus, &logoKey); err != nil {
			h.fail(w, "Failed to get profile", err)
			return
		}
		tools, err := normalizeAllowedTools(allowedTools)
		if err != nil {
			h.fail(w, "Failed to get profile", err)
			return
		}
		var dcr any
		if len(dcrRaw) > 0 && string(dcrRaw) != "null" {
			var obj map[string]any
			if json.Unmarshal(dcrRaw, &obj) == nil {
				dcr = obj
			}
		}
		servers = append(servers, map[string]any{
			"id":                 iID,
			"profile_id":         iProfileID,
			"server_id":          iServerID,
			"name":               iName,
			"config":             decodeObject(configRaw),
			"status":             status,
			"oauth_token_id":     nullable(oauthTokenID),
			"allowed_tools":      tools,
			"dcr_client":         dcr,
			"created_at":         httpx.ISOString(createdAt),
			"modified_at":        httpx.ISOString(modifiedAt),
			"server_name":        serverName,
			"server_description": nullable(serverDescription),
			"endpoint":           endpoint,
			"transport":          transport,
			"auth_type":          authType,
			"server_status":      serverStatus,
			"logo_key":           nullable(logoKey),
		})
	}
	if err := serverRows.Err(); err != nil {
		h.fail(w, "Failed to get profile", err)
		return
	}

	body := profileJSON(p)
	body["username"] = username
	body["servers"] = servers
	httpx.JSON(w, http.StatusOK, map[string]any{"profile": body})
}

func decodeObject(raw []byte) map[string]any {
	out := map[string]any{}
	if len(raw) == 0 || string(raw) == "null" {
		return out
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return map[string]any{}
	}
	if out == nil {
		return map[string]any{}
	}
	return out
}

func decodeArray(raw []byte) []any {
	out := []any{}
	if len(raw) == 0 || string(raw) == "null" {
		return out
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return []any{}
	}
	if out == nil {
		return []any{}
	}
	return out
}

// parseConfigValue mirrors pg's jsonb parsing plus the Node post-processing
// (`typeof config === 'string' ? JSON.parse(config) : config`).
func parseConfigValue(raw []byte) (any, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return map[string]any{}, nil
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil, err
	}
	if s, ok := value.(string); ok {
		var parsed any
		if err := json.Unmarshal([]byte(s), &parsed); err != nil {
			return nil, err
		}
		return parsed, nil
	}
	if value == nil {
		return map[string]any{}, nil
	}
	return value, nil
}

func normalizeAllowedTools(raw []byte) (any, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return []any{}, nil
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil, err
	}
	if value == nil {
		return []any{}, nil
	}
	if s, ok := value.(string); ok {
		var parsed any
		if err := json.Unmarshal([]byte(s), &parsed); err != nil {
			return nil, err
		}
		if parsed == nil {
			return []any{}, nil
		}
		return parsed, nil
	}
	return value, nil
}

// ---------------------------------------------------------------------------
// Create / update / delete
// ---------------------------------------------------------------------------

func validationError(w http.ResponseWriter, message string) {
	httpx.WriteError(w, httpx.Validation(message))
}

func checkKeys(w http.ResponseWriter, body map[string]any, allowed ...string) bool {
	for key := range body {
		found := false
		for _, a := range allowed {
			if key == a {
				found = true
				break
			}
		}
		if !found {
			validationError(w, "body must NOT have additional properties")
			return false
		}
	}
	return true
}

func stringValue(body map[string]any, key string) (string, bool, bool) {
	raw, ok := body[key]
	if !ok {
		return "", false, true
	}
	s, isString := raw.(string)
	if !isString {
		return "", true, false
	}
	return s, true, true
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request) {
	user := h.currentUser(w, r)
	if user == nil {
		return
	}
	body, err := httpx.DecodeMap(r)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !checkKeys(w, body, "name", "description", "is_public") {
		return
	}
	name, present, valid := stringValue(body, "name")
	if !present {
		validationError(w, "body must have required property 'name'")
		return
	}
	if !valid || name == "" || utf8.RuneCountInString(name) > 100 {
		validationError(w, "body/name must be a string of 1 to 100 characters")
		return
	}
	description, descPresent, descValid := stringValue(body, "description")
	if descPresent && (!descValid || utf8.RuneCountInString(description) > 500) {
		validationError(w, "body/description must be a string of at most 500 characters")
		return
	}
	isPublic := false
	if raw, ok := body["is_public"]; ok {
		b, isBool := raw.(bool)
		if !isBool {
			validationError(w, "body/is_public must be boolean")
			return
		}
		isPublic = b
	}

	var descriptionArg any
	if descPresent && description != "" {
		descriptionArg = description
	}
	var p profileRow
	err = h.DB.QueryRow(r.Context(), `
		INSERT INTO profiles (name, description, user_id, is_public)
		VALUES ($1, $2, $3, $4)
		RETURNING id, name, description, user_id, is_public, created_at, modified_at`,
		name, descriptionArg, user.ID, isPublic).Scan(
		&p.ID, &p.Name, &p.Description, &p.UserID, &p.IsPublic, &p.CreatedAt, &p.ModifiedAt)
	if err != nil {
		if isUniqueViolation(err) {
			httpx.JSON(w, http.StatusBadRequest, map[string]any{
				"error": fmt.Sprintf("Profile with name '%s' already exists", name),
			})
			return
		}
		h.fail(w, "Failed to create profile", err)
		return
	}

	h.logAudit(r.Context(), audit.EventProfileCreated, user.ID, map[string]any{
		"profile_id":      p.ID,
		"profile_name":    name,
		"is_public":       isPublic,
		"has_description": descPresent && description != "",
	})
	httpx.JSON(w, http.StatusCreated, map[string]any{"profile": profileJSON(p)})
}

func (h *Handler) update(w http.ResponseWriter, r *http.Request) {
	user := h.currentUser(w, r)
	if user == nil {
		return
	}
	id := chi.URLParam(r, "id")
	body, err := httpx.DecodeMap(r)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !checkKeys(w, body, "name", "description", "is_public") {
		return
	}

	name, namePresent, nameValid := stringValue(body, "name")
	if namePresent && (!nameValid || name == "" || utf8.RuneCountInString(name) > 100) {
		validationError(w, "body/name must be a string of 1 to 100 characters")
		return
	}
	description, descPresent, descValid := stringValue(body, "description")
	if descPresent && (!descValid || utf8.RuneCountInString(description) > 500) {
		validationError(w, "body/description must be a string of at most 500 characters")
		return
	}
	var isPublicArg any
	if raw, ok := body["is_public"]; ok {
		b, isBool := raw.(bool)
		if !isBool {
			validationError(w, "body/is_public must be boolean")
			return
		}
		isPublicArg = b
	}

	var nameArg any
	if namePresent && name != "" {
		nameArg = name
	}
	var descriptionArg any
	if descPresent && description != "" {
		descriptionArg = description
	}

	var p profileRow
	err = h.DB.QueryRow(r.Context(), `
		UPDATE profiles
		   SET name = COALESCE($2, name),
		       description = COALESCE($3, description),
		       is_public = COALESCE($4, is_public),
		       modified_at = NOW()
		 WHERE id = $1 AND user_id = $5
		 RETURNING id, name, description, user_id, is_public, created_at, modified_at`,
		id, nameArg, descriptionArg, isPublicArg, user.ID).Scan(
		&p.ID, &p.Name, &p.Description, &p.UserID, &p.IsPublic, &p.CreatedAt, &p.ModifiedAt)
	if database.IsNoRows(err) {
		httpx.JSON(w, http.StatusNotFound, map[string]any{"error": "Profile not found"})
		return
	}
	if err != nil {
		if isUniqueViolation(err) {
			offered := name
			if !namePresent {
				offered = "undefined"
			}
			httpx.JSON(w, http.StatusBadRequest, map[string]any{
				"error": fmt.Sprintf("Profile with name '%s' already exists", offered),
			})
			return
		}
		h.fail(w, "Failed to update profile", err)
		return
	}

	updateDetails := map[string]any{"profile_id": id}
	if namePresent {
		updateDetails["new_name"] = name
	}
	if isPublicArg != nil {
		updateDetails["new_is_public"] = isPublicArg
	}
	h.logAudit(r.Context(), audit.EventProfileUpdated, user.ID, updateDetails)
	httpx.JSON(w, http.StatusOK, map[string]any{"profile": profileJSON(p)})
}

func (h *Handler) remove(w http.ResponseWriter, r *http.Request) {
	user := h.currentUser(w, r)
	if user == nil {
		return
	}
	id := chi.URLParam(r, "id")
	var name string
	err := h.DB.QueryRow(r.Context(),
		`SELECT name FROM profiles WHERE id = $1 AND user_id = $2`, id, user.ID).Scan(&name)
	if database.IsNoRows(err) {
		httpx.JSON(w, http.StatusNotFound, map[string]any{"error": "Profile not found"})
		return
	}
	if err != nil {
		h.fail(w, "Failed to delete profile", err)
		return
	}
	if name == "default" {
		httpx.JSON(w, http.StatusBadRequest, map[string]any{"error": "Cannot delete default profile"})
		return
	}
	tag, err := h.DB.Exec(r.Context(), `DELETE FROM profiles WHERE id = $1 AND user_id = $2`, id, user.ID)
	if err != nil {
		h.fail(w, "Failed to delete profile", err)
		return
	}
	if tag.RowsAffected() == 0 {
		httpx.JSON(w, http.StatusNotFound, map[string]any{"error": "Profile not found"})
		return
	}
	h.logAudit(r.Context(), audit.EventProfileDeleted, user.ID, map[string]any{
		"profile_id":   id,
		"profile_name": name,
	})
	httpx.JSON(w, http.StatusOK, map[string]any{"success": true})
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code == "23505"
	}
	return false
}

func uniqueConstraint(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.ConstraintName
	}
	return ""
}

var uuidPattern = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// ---------------------------------------------------------------------------
// Installations
// ---------------------------------------------------------------------------

type installationRow struct {
	ID           string
	ProfileID    string
	ServerID     string
	Name         string
	Config       []byte
	Status       string
	OAuthTokenID *string
	AllowedTools []byte
	DCRClient    []byte
	CreatedAt    time.Time
	ModifiedAt   time.Time
	ServerName   string
}

func scanInstallation(row interface{ Scan(...any) error }) (*installationRow, error) {
	var out installationRow
	err := row.Scan(&out.ID, &out.ProfileID, &out.ServerID, &out.Name, &out.Config, &out.Status,
		&out.OAuthTokenID, &out.AllowedTools, &out.DCRClient, &out.CreatedAt, &out.ModifiedAt, &out.ServerName)
	return &out, err
}

func installationJSON(i *installationRow, config any, dcr any, includeServerName bool) map[string]any {
	var dcrValue any
	if dcr != nil {
		dcrValue = dcr
	} else if len(i.DCRClient) > 0 && string(i.DCRClient) != "null" {
		var obj map[string]any
		if json.Unmarshal(i.DCRClient, &obj) == nil {
			dcrValue = obj
		}
	}
	out := map[string]any{
		"id":             i.ID,
		"profile_id":     i.ProfileID,
		"server_id":      i.ServerID,
		"name":           i.Name,
		"config":         config,
		"status":         i.Status,
		"oauth_token_id": nullable(i.OAuthTokenID),
		"allowed_tools":  decodeArray(i.AllowedTools),
		"dcr_client":     dcrValue,
		"created_at":     httpx.ISOString(i.CreatedAt),
		"modified_at":    httpx.ISOString(i.ModifiedAt),
	}
	if includeServerName {
		out["server_name"] = i.ServerName
	}
	return out
}

type toolEntry struct {
	Name        string
	Description *string
	InputSchema map[string]any
	Enabled     bool
}

func parseAllowedTools(raw any) ([]map[string]any, bool) {
	if raw == nil {
		return nil, true
	}
	arr, ok := raw.([]any)
	if !ok {
		return nil, false
	}
	out := make([]map[string]any, 0, len(arr))
	for _, item := range arr {
		obj, ok := item.(map[string]any)
		if !ok {
			return nil, false
		}
		out = append(out, obj)
	}
	return out, true
}

func validateToolEntries(w http.ResponseWriter, raw any) ([]map[string]any, bool) {
	tools, ok := parseAllowedTools(raw)
	if !ok {
		validationError(w, "body/allowed_tools must be an array of objects")
		return nil, false
	}
	for _, tool := range tools {
		for key := range tool {
			switch key {
			case "name", "description", "inputSchema", "enabled":
			default:
				validationError(w, "body/allowed_tools/0 must NOT have additional properties")
				return nil, false
			}
		}
		if _, ok := tool["name"].(string); !ok {
			validationError(w, "body/allowed_tools/0 must have required property 'name'")
			return nil, false
		}
		if _, ok := tool["enabled"].(bool); !ok {
			validationError(w, "body/allowed_tools/0 must have required property 'enabled'")
			return nil, false
		}
		if v, ok := tool["description"]; ok {
			if _, isString := v.(string); !isString {
				validationError(w, "body/allowed_tools/0/description must be string")
				return nil, false
			}
		}
		if v, ok := tool["inputSchema"]; ok {
			if _, isObject := v.(map[string]any); !isObject {
				validationError(w, "body/allowed_tools/0/inputSchema must be object")
				return nil, false
			}
		}
	}
	return tools, true
}

func enabledRegistryTools(raw []byte) map[string]struct{} {
	tools := map[string]struct{}{}
	for _, item := range decodeArray(raw) {
		obj, ok := item.(map[string]any)
		if !ok {
			continue
		}
		enabled, _ := obj["enabled"].(bool)
		if !enabled {
			continue
		}
		if name, _ := obj["name"].(string); name != "" {
			tools[name] = struct{}{}
		}
	}
	return tools
}

func validateToolsAvailable(w http.ResponseWriter, requested []map[string]any, available map[string]struct{}) bool {
	for _, tool := range requested {
		name, _ := tool["name"].(string)
		if _, ok := available[name]; !ok {
			httpx.JSON(w, http.StatusBadRequest, map[string]any{
				"error": fmt.Sprintf("Tool '%s' is not available for this server", name),
			})
			return false
		}
	}
	return true
}

func (h *Handler) installServer(w http.ResponseWriter, r *http.Request) {
	user := h.currentUser(w, r)
	if user == nil {
		return
	}
	profileID := chi.URLParam(r, "id")
	body, err := httpx.DecodeMap(r)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !checkKeys(w, body, "server_id", "name", "config", "status", "allowed_tools") {
		return
	}
	serverID, ok := body["server_id"].(string)
	if !ok || !uuidPattern.MatchString(serverID) {
		validationError(w, "body/server_id must match format \"uuid\"")
		return
	}
	name, ok := body["name"].(string)
	if !ok || name == "" || utf8.RuneCountInString(name) > 100 {
		validationError(w, "body/name must be a string of 1 to 100 characters")
		return
	}
	var config map[string]any
	configPresent := false
	if raw, ok := body["config"]; ok {
		obj, isObject := raw.(map[string]any)
		if !isObject {
			validationError(w, "body/config must be object")
			return
		}
		config = obj
		configPresent = true
	}
	status := "draft"
	if raw, ok := body["status"]; ok {
		s, isString := raw.(string)
		if !isString || (s != "draft" && s != "installed" && s != "active") {
			validationError(w, "body/status must be equal to one of the allowed values")
			return
		}
		status = s
	}
	var allowedTools []map[string]any
	if raw, ok := body["allowed_tools"]; ok {
		tools, valid := validateToolEntries(w, raw)
		if !valid {
			return
		}
		allowedTools = tools
	}

	var existing string
	err = h.DB.QueryRow(r.Context(),
		`SELECT id FROM profiles WHERE id = $1 AND user_id = $2`, profileID, user.ID).Scan(&existing)
	if database.IsNoRows(err) {
		httpx.JSON(w, http.StatusNotFound, map[string]any{"error": "Profile not found"})
		return
	}
	if err != nil {
		h.fail(w, "Failed to install server", err)
		return
	}

	var (
		registryName string
		authType     string
		registryRaw  []byte
	)
	err = h.DB.QueryRow(r.Context(), `
		SELECT id, name, auth_type, allowed_tools FROM mcp_servers
		 WHERE id = $1 AND status = $2`, serverID, "published").Scan(
		&existing, &registryName, &authType, &registryRaw)
	if database.IsNoRows(err) {
		httpx.JSON(w, http.StatusNotFound, map[string]any{"error": "Server not found or not published"})
		return
	}
	if err != nil {
		h.fail(w, "Failed to install server", err)
		return
	}

	if len(allowedTools) > 0 {
		if !validateToolsAvailable(w, allowedTools, enabledRegistryTools(registryRaw)) {
			return
		}
	}

	configJSON := "{}"
	if configPresent && len(config) > 0 {
		b, err := json.Marshal(config)
		if err != nil {
			h.fail(w, "Failed to install server", err)
			return
		}
		configJSON = string(b)
	}
	allowedToolsJSON, _ := json.Marshal(allowedTools)
	if allowedTools == nil {
		allowedToolsJSON = []byte("[]")
	}

	var installation *installationRow
	row := h.DB.QueryRow(r.Context(), `
		INSERT INTO profile_servers (profile_id, server_id, name, config, status, allowed_tools)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING id, profile_id, server_id, name, config, status, oauth_token_id,
		          allowed_tools, dcr_client, created_at, modified_at, $7 AS server_name`,
		profileID, serverID, name, configJSON, status, string(allowedToolsJSON), registryName)
	installation, err = scanInstallation(row)
	if err != nil {
		if isUniqueViolation(err) && strings.Contains(uniqueConstraint(err), "profile_servers_profile_id_name_key") {
			httpx.JSON(w, http.StatusBadRequest, map[string]any{
				"error": fmt.Sprintf("Server with name '%s' already exists in this profile", name),
			})
			return
		}
		h.fail(w, "Failed to install server", err)
		return
	}

	if authType == "oauth" {
		h.normalizeStaticCredentials(r.Context(), installation, serverID)
	}

	h.logAudit(r.Context(), audit.EventServerInstalledIntoProfile, user.ID, map[string]any{
		"profile_id":        profileID,
		"server_id":         serverID,
		"installation_id":   installation.ID,
		"installation_name": name,
		"initial_status":    status,
		"server_name":       registryName,
		"has_custom_config": configPresent && len(config) > 0,
		"tool_count":        len(allowedTools),
	})

	responseConfig := any(map[string]any{})
	if configPresent {
		responseConfig = config
	}
	response := installationJSON(installation, responseConfig, nil, true)
	httpx.JSON(w, http.StatusCreated, map[string]any{"installation": response})
}

// normalizeStaticCredentials copies static OAuth client credentials from the
// registry server into profile_servers.dcr_client, sealed with a
// per-installation key. Failures are warning-only.
func (h *Handler) normalizeStaticCredentials(ctx context.Context, installation *installationRow, serverID string) {
	var authRaw []byte
	if err := h.DB.QueryRow(ctx, `SELECT auth_config FROM mcp_servers WHERE id = $1`, serverID).Scan(&authRaw); err != nil {
		if h.Log != nil {
			h.Log.Warn("failed to normalize OAuth client credentials", "installation_id", installation.ID, "error", err)
		}
		return
	}
	authConfig := decodeObject(authRaw)
	if secret, ok := authConfig["clientSecret"].(string); ok && secret != "" {
		var plain string
		if err := security.IronUnseal(secret, h.Config.IronSecret, &plain); err == nil {
			authConfig["clientSecret"] = plain
		}
	}
	clientID, _ := authConfig["clientId"].(string)
	clientSecret, _ := authConfig["clientSecret"].(string)
	if clientID == "" || clientSecret == "" {
		return
	}
	sum := sha256.Sum256([]byte(h.Config.IronSecret + installation.ID))
	sealed, err := mcpclient.SealWithKey(clientSecret, sum[:])
	if err != nil {
		if h.Log != nil {
			h.Log.Warn("failed to seal static OAuth client credentials", "installation_id", installation.ID, "error", err)
		}
		return
	}
	staticDCR := map[string]any{
		"client_id":               clientID,
		"encrypted_client_secret": sealed,
		"is_static":               true,
	}
	raw, _ := json.Marshal(staticDCR)
	if _, err := h.DB.Exec(ctx,
		`UPDATE profile_servers SET dcr_client = $2, modified_at = NOW() WHERE id = $1`,
		installation.ID, string(raw)); err != nil {
		if h.Log != nil {
			h.Log.Warn("failed to store static OAuth client credentials", "installation_id", installation.ID, "error", err)
		}
		return
	}
	installation.DCRClient = raw
}

func (h *Handler) updateInstallation(w http.ResponseWriter, r *http.Request) {
	user := h.currentUser(w, r)
	if user == nil {
		return
	}
	profileID := chi.URLParam(r, "profileId")
	serverID := chi.URLParam(r, "serverId")
	body, err := httpx.DecodeMap(r)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !checkKeys(w, body, "name", "config", "status", "allowed_tools") {
		return
	}
	name, namePresent, nameValid := stringValue(body, "name")
	if namePresent && (!nameValid || name == "" || utf8.RuneCountInString(name) > 100) {
		validationError(w, "body/name must be a string of 1 to 100 characters")
		return
	}
	var configArg any
	if raw, ok := body["config"]; ok {
		obj, isObject := raw.(map[string]any)
		if !isObject {
			validationError(w, "body/config must be object")
			return
		}
		enc, _ := json.Marshal(obj)
		configArg = string(enc)
	}
	var statusArg any
	if raw, ok := body["status"]; ok {
		s, isString := raw.(string)
		if !isString || (s != "draft" && s != "installed" && s != "active") {
			validationError(w, "body/status must be equal to one of the allowed values")
			return
		}
		statusArg = s
	}
	var allowedTools []map[string]any
	allowedToolsPresent := false
	if raw, ok := body["allowed_tools"]; ok {
		tools, valid := validateToolEntries(w, raw)
		if !valid {
			return
		}
		allowedTools = tools
		allowedToolsPresent = true
	}

	var profileExists string
	err = h.DB.QueryRow(r.Context(),
		`SELECT id FROM profiles WHERE id = $1 AND user_id = $2`, profileID, user.ID).Scan(&profileExists)
	if database.IsNoRows(err) {
		httpx.JSON(w, http.StatusNotFound, map[string]any{"error": "Profile not found"})
		return
	}
	if err != nil {
		h.fail(w, "Failed to update server configuration", err)
		return
	}

	if len(allowedTools) > 0 {
		var registryRaw []byte
		err := h.DB.QueryRow(r.Context(), `
			SELECT ms.allowed_tools
			  FROM profile_servers ps
			  JOIN mcp_servers ms ON ps.server_id = ms.id
			 WHERE ps.profile_id = $1 AND ps.id = $2`, profileID, serverID).Scan(&registryRaw)
		if err == nil {
			if !validateToolsAvailable(w, allowedTools, enabledRegistryTools(registryRaw)) {
				return
			}
		}
	}

	var nameArg any
	if namePresent {
		nameArg = name
	}
	var allowedToolsArg any
	if allowedToolsPresent {
		b, _ := json.Marshal(allowedTools)
		allowedToolsArg = string(b)
	}
	var installation *installationRow
	row := h.DB.QueryRow(r.Context(), `
		UPDATE profile_servers
		   SET name = COALESCE($3, name),
		       config = COALESCE($4, config),
		       status = COALESCE($5, status),
		       allowed_tools = COALESCE($6, allowed_tools),
		       modified_at = NOW()
		 WHERE profile_id = $1 AND id = $2
		 RETURNING id, profile_id, server_id, name, config, status, oauth_token_id,
		           allowed_tools, dcr_client, created_at, modified_at, '' AS server_name`,
		profileID, serverID, nameArg, configArg, statusArg, allowedToolsArg)
	installation, err = scanInstallation(row)
	if database.IsNoRows(err) {
		httpx.JSON(w, http.StatusNotFound, map[string]any{"error": "Server installation not found"})
		return
	}
	if err != nil {
		if isUniqueViolation(err) && strings.Contains(uniqueConstraint(err), "profile_servers_profile_id_name_key") {
			httpx.JSON(w, http.StatusBadRequest, map[string]any{
				"error": fmt.Sprintf("Server with name '%s' already exists in this profile", name),
			})
			return
		}
		h.fail(w, "Failed to update server configuration", err)
		return
	}

	event := audit.EventProfileUpdated
	if statusArg != nil {
		switch statusArg {
		case "active":
			event = audit.EventProfileServerEnabled
		case "draft":
			event = audit.EventProfileServerDisabled
		}
	}
	updateDetails := map[string]any{
		"profile_id":             profileID,
		"server_installation_id": serverID,
	}
	if statusArg != nil {
		updateDetails["new_status"] = statusArg
	}
	if namePresent {
		updateDetails["new_name"] = name
	}
	if allowedToolsPresent {
		updateDetails["tool_count"] = len(allowedTools)
	}
	h.logAudit(r.Context(), event, user.ID, updateDetails)

	responseConfig := any(map[string]any{})
	if len(installation.Config) > 0 && string(installation.Config) != "{}" {
		if parsed, err := parseConfigValue(installation.Config); err == nil {
			responseConfig = parsed
		}
	}
	httpx.JSON(w, http.StatusOK, map[string]any{
		"installation": installationJSON(installation, responseConfig, nil, false),
	})
}

func (h *Handler) deleteInstallation(w http.ResponseWriter, r *http.Request) {
	user := h.currentUser(w, r)
	if user == nil {
		return
	}
	profileID := chi.URLParam(r, "profileId")
	serverID := chi.URLParam(r, "serverId")
	tag, err := h.DB.Exec(r.Context(), `
		DELETE FROM profile_servers ps
		 USING profiles p
		 WHERE ps.profile_id = p.id
		   AND p.id = $1 AND ps.id = $2 AND p.user_id = $3`, profileID, serverID, user.ID)
	if err != nil {
		h.fail(w, "Failed to remove server from profile", err)
		return
	}
	if tag.RowsAffected() == 0 {
		httpx.JSON(w, http.StatusNotFound, map[string]any{"error": "Profile or server installation not found"})
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"success": true})
}

func (h *Handler) getInstallationConfig(w http.ResponseWriter, r *http.Request) {
	user := h.currentUser(w, r)
	if user == nil {
		return
	}
	profileID := chi.URLParam(r, "profileId")
	serverID := chi.URLParam(r, "serverId")
	var (
		configRaw []byte
		authType  string
	)
	err := h.DB.QueryRow(r.Context(), `
		SELECT ps.config, ms.auth_type
		  FROM profile_servers ps
		  JOIN profiles p ON ps.profile_id = p.id
		  JOIN mcp_servers ms ON ps.server_id = ms.id
		 WHERE p.id = $1 AND ps.id = $2 AND p.user_id = $3`, profileID, serverID, user.ID).Scan(&configRaw, &authType)
	if database.IsNoRows(err) {
		httpx.JSON(w, http.StatusNotFound, map[string]any{"error": "Profile or server installation not found"})
		return
	}
	if err != nil {
		h.fail(w, "Failed to get server configuration", err)
		return
	}

	config := any(map[string]any{})
	if len(configRaw) > 0 && string(configRaw) != "{}" {
		parsed, err := parseConfigValue(configRaw)
		if err != nil {
			h.fail(w, "Failed to parse configuration", err)
			return
		}
		config = parsed
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"config": config, "auth_type": authType})
}

func (h *Handler) deactivate(w http.ResponseWriter, r *http.Request) {
	if h.currentUser(w, r) == nil {
		return
	}
	id := chi.URLParam(r, "id")
	var (
		existingID string
		name       string
	)
	err := h.DB.QueryRow(r.Context(), `SELECT id, name FROM profiles WHERE id = $1`, id).Scan(&existingID, &name)
	if database.IsNoRows(err) {
		httpx.JSON(w, http.StatusNotFound, map[string]any{"error": "Profile not found"})
		return
	}
	if err != nil {
		h.fail(w, "Failed to deactivate profile", err)
		return
	}
	if _, err := h.DB.Exec(r.Context(), `
		UPDATE profile_servers SET status = 'draft', modified_at = NOW()
		 WHERE profile_id = $1 AND status != 'draft'`, id); err != nil {
		h.fail(w, "Failed to deactivate profile", err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"success": true})
}

func (h *Handler) reactivate(w http.ResponseWriter, r *http.Request) {
	if h.currentUser(w, r) == nil {
		return
	}
	id := chi.URLParam(r, "id")
	var (
		existingID string
		name       string
	)
	err := h.DB.QueryRow(r.Context(), `SELECT id, name FROM profiles WHERE id = $1`, id).Scan(&existingID, &name)
	if database.IsNoRows(err) {
		httpx.JSON(w, http.StatusNotFound, map[string]any{"error": "Profile not found"})
		return
	}
	if err != nil {
		h.fail(w, "Failed to reactivate profile", err)
		return
	}
	tag, err := h.DB.Exec(r.Context(), `
		UPDATE profile_servers SET status = 'installed', modified_at = NOW()
		 WHERE profile_id = $1 AND status = 'draft'`, id)
	if err != nil {
		h.fail(w, "Failed to reactivate profile", err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{
		"success":            true,
		"serversReactivated": tag.RowsAffected(),
	})
}
