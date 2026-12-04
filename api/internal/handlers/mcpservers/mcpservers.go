package mcpservers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"mcp-relay/api/internal/audit"
	"mcp-relay/api/internal/auth"
	"mcp-relay/api/internal/config"
	"mcp-relay/api/internal/database"
	"mcp-relay/api/internal/httpx"
	"mcp-relay/api/internal/mcpclient"
	"mcp-relay/api/internal/rbac"
	"mcp-relay/api/internal/security"
	"mcp-relay/api/internal/session"
	"mcp-relay/api/internal/storage"
)

// Handler serves the MCP registry routes (/api/mcp/servers*).
type Handler struct {
	DB      *database.DB
	Config  *config.Config
	Auth    *auth.Service
	RBAC    *rbac.Service
	Audit   *audit.Service
	Storage *storage.Service
	Log     *slog.Logger
}

// NewHandler builds the registry handler.
func NewHandler(db *database.DB, cfg *config.Config, a *auth.Service, rb *rbac.Service, au *audit.Service, st *storage.Service, log *slog.Logger) *Handler {
	return &Handler{DB: db, Config: cfg, Auth: a, RBAC: rb, Audit: au, Storage: st, Log: log}
}

// Register mounts the registry routes on r. Static segments are registered
// before the parametric {id} routes.
func (h *Handler) Register(r chi.Router) {
	authenticated := h.Auth.Authenticate
	r.With(authenticated).Get("/api/mcp/servers", h.listServers)
	r.With(authenticated).Post("/api/mcp/servers", h.createServer)
	r.With(authenticated).Get("/api/mcp/servers/check-name", h.checkName)
	r.With(authenticated).Post("/api/mcp/servers/test-connection", h.testConnection)
	r.With(authenticated, h.RBAC.RequireRegistryManager).Put("/api/mcp/servers/{id}", h.updateServer)
	r.With(authenticated).Get("/api/mcp/servers/{id}", h.getServer)
	r.With(authenticated, h.RBAC.RequireRegistryManager).Post("/api/mcp/servers/{id}/review", h.reviewServer)
	r.With(authenticated, h.RBAC.RequireRegistryManager).Delete("/api/mcp/servers/{id}", h.deleteServer)
}

func (h *Handler) currentUser(w http.ResponseWriter, r *http.Request) *auth.User {
	u := auth.UserFrom(r.Context())
	if u == nil || u.ID == "" {
		httpx.JSON(w, http.StatusUnauthorized, map[string]any{"error": "Unauthorized"})
		return nil
	}
	return u
}

func (h *Handler) logAudit(ctx context.Context, event, userID string, details map[string]any) {
	if h.Audit == nil {
		return
	}
	if err := h.Audit.Log(ctx, event, userID, details); err != nil && h.Log != nil {
		h.Log.Error("failed to write audit event", "event", event, "error", err)
	}
}

type listServerRow struct {
	ID                string
	Name              string
	Description       *string
	Endpoint          string
	Transport         string
	AuthType          string
	LogoKey           *string
	AllowedTools      []byte
	Status            string
	CreatedAt         time.Time
	ModifiedAt        time.Time
	AuthConfig        []byte
	Headers           []byte
	SubmitterEmail    *string
	SubmitterUsername *string
	SubmissionNote    *string
	ProposedConfig    []byte
	ReviewType        string
}

func (h *Handler) listServers(w http.ResponseWriter, r *http.Request) {
	user := h.currentUser(w, r)
	if user == nil {
		return
	}
	status := httpx.Query(r, "status", "")
	my := httpx.Query(r, "my", "")

	query := `
		SELECT ms.id, ms.name, ms.description, ms.endpoint, ms.transport, ms.auth_type,
		       ms.logo_key, ms.allowed_tools, ms.status, ms.created_at, ms.modified_at,
		       ms.auth_config, ms.headers,
		       u.email AS submitter_email, u.username AS submitter_username,
		       sr.reason AS submission_note, sr.config_snapshot AS proposed_config,
		       CASE WHEN sr.old_status = 'published' THEN 'update' ELSE 'new' END AS review_type
		  FROM mcp_servers ms
		  LEFT JOIN users u ON ms.submitter_id = u.id
	`
	reviewJoin := `
		LEFT JOIN mcp_server_reviews sr ON ms.id = sr.server_id
		      AND sr.new_status = 'submitted'
		      AND sr.created_at = (SELECT MIN(created_at) FROM mcp_server_reviews sr2
		                            WHERE sr2.server_id = ms.id AND sr2.new_status = 'submitted')
	`
	if status == "pending" {
		reviewJoin = `
		INNER JOIN mcp_server_reviews sr ON ms.id = sr.server_id
		      AND sr.new_status = 'submitted'
		      AND sr.created_at = (SELECT MIN(created_at) FROM mcp_server_reviews sr2
		                            WHERE sr2.server_id = ms.id AND sr2.new_status = 'submitted')
		`
	}
	query += reviewJoin

	params := []any{}
	where := []string{}
	if my == "true" {
		params = append(params, user.ID)
		where = append(where, fmt.Sprintf("submitter_id = $%d", len(params)))
	}
	switch {
	case status == "pending":
		// INNER JOIN already restricts rows.
	case status != "" && status != "all":
		params = append(params, status)
		where = append(where, fmt.Sprintf("ms.status = $%d", len(params)))
	case status == "" && my != "true":
		params = append(params, "published")
		where = append(where, fmt.Sprintf("ms.status = $%d", len(params)))
	}
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ")
	}
	query += " ORDER BY created_at DESC"

	rows, err := h.DB.Query(r.Context(), query, params...)
	if err != nil {
		h.serverError(w, "Failed to list servers", err)
		return
	}
	defer rows.Close()

	out := []map[string]any{}
	for rows.Next() {
		var row listServerRow
		if err := rows.Scan(
			&row.ID, &row.Name, &row.Description, &row.Endpoint, &row.Transport, &row.AuthType,
			&row.LogoKey, &row.AllowedTools, &row.Status, &row.CreatedAt, &row.ModifiedAt,
			&row.AuthConfig, &row.Headers,
			&row.SubmitterEmail, &row.SubmitterUsername, &row.SubmissionNote, &row.ProposedConfig,
			&row.ReviewType,
		); err != nil {
			h.serverError(w, "Failed to list servers", err)
			return
		}
		logoURL, err := h.presign(r.Context(), row.LogoKey)
		if err != nil {
			h.serverError(w, "Failed to list servers", err)
			return
		}
		item := map[string]any{
			"id":                 row.ID,
			"name":               row.Name,
			"description":        nullableString(row.Description),
			"endpoint":           row.Endpoint,
			"transport":          row.Transport,
			"auth_type":          row.AuthType,
			"logo_key":           nullableString(row.LogoKey),
			"allowed_tools":      decodeJSONArray(row.AllowedTools),
			"status":             row.Status,
			"created_at":         httpx.ISOString(row.CreatedAt),
			"modified_at":        httpx.ISOString(row.ModifiedAt),
			"auth_config":        maskSecrets(decodeJSONObject(row.AuthConfig)),
			"headers":            maskSecrets(decodeJSONObject(row.Headers)),
			"submitter_email":    nullableString(row.SubmitterEmail),
			"submitter_username": nullableString(row.SubmitterUsername),
			"submission_note":    nullableString(row.SubmissionNote),
			"review_type":        row.ReviewType,
			"logo_url":           logoURL,
		}
		if len(row.ProposedConfig) > 0 {
			decoded, derr := decodeJSONValue(row.ProposedConfig)
			proposed, _ := decoded.(map[string]any)
			if derr == nil && proposed != nil {
				var proposedLogoKey *string
				if s, ok := proposed["logo_key"].(string); ok {
					proposedLogoKey = &s
				}
				proposedLogoURL, err := h.presign(r.Context(), proposedLogoKey)
				if err != nil {
					h.serverError(w, "Failed to list servers", err)
					return
				}
				proposed["logo_url"] = proposedLogoURL
				item["proposed_config"] = maskSecrets(proposed)
			}
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		h.serverError(w, "Failed to list servers", err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"servers": out})
}

func (h *Handler) serverError(w http.ResponseWriter, message string, err error) {
	if h.Log != nil {
		h.Log.Error(message, "error", err)
	}
	httpx.JSON(w, http.StatusInternalServerError, map[string]any{"error": message})
}

func marshalOr(v any, fallback string) string {
	if v == nil {
		return fallback
	}
	b, err := json.Marshal(v)
	if err != nil {
		return fallback
	}
	return string(b)
}

// sanitizeAuthConfig seals the clientSecret like the create route.
func (h *Handler) sanitizeAuthConfig(cfg map[string]any) (map[string]any, error) {
	out := make(map[string]any, len(cfg))
	for k, v := range cfg {
		out[k] = v
	}
	secret, _ := out["clientSecret"].(string)
	if secret != "" {
		sealed, err := security.IronSeal(secret, h.Config.IronSecret)
		if err != nil {
			return nil, err
		}
		out["clientSecret"] = sealed
	}
	return out, nil
}

// sanitizeAuthConfigForUpdate preserves the existing sealed client secret
// (pending review first, then the stored server row) when none is supplied.
func (h *Handler) sanitizeAuthConfigForUpdate(ctx context.Context, cfg map[string]any, serverID string) map[string]any {
	sanitized := make(map[string]any, len(cfg))
	for k, v := range cfg {
		sanitized[k] = v
	}
	secret, _ := sanitized["clientSecret"].(string)
	if secret == "" || strings.TrimSpace(secret) == "" {
		var snapshot []byte
		err := h.DB.QueryRow(ctx,
			`SELECT config_snapshot FROM mcp_server_reviews
			  WHERE server_id = $1 AND new_status = $2
			  ORDER BY created_at DESC LIMIT 1`,
			serverID, "submitted").Scan(&snapshot)
		if err == nil && len(snapshot) > 0 {
			if decoded, derr := decodeJSONValue(snapshot); derr == nil {
				if reviewConfig, ok := decoded.(map[string]any); ok {
					if authConfig, ok := reviewConfig["auth_config"].(map[string]any); ok {
						if existing, ok := authConfig["clientSecret"].(string); ok && existing != "" {
							sanitized["clientSecret"] = existing
							return sanitized
						}
					}
				}
			}
		}

		var authRaw []byte
		err = h.DB.QueryRow(ctx, `SELECT auth_config FROM mcp_servers WHERE id = $1`, serverID).Scan(&authRaw)
		if err == nil {
			existing := decodeJSONObject(authRaw)
			if s, ok := existing["clientSecret"].(string); ok && s != "" {
				sanitized["clientSecret"] = s
			}
		} else {
			if h.Log != nil {
				h.Log.Error("failed to preserve existing client secret", "server_id", serverID, "error", err)
			}
			delete(sanitized, "clientSecret")
		}
		return sanitized
	}
	sealed, err := security.IronSeal(secret, h.Config.IronSecret)
	if err != nil {
		if h.Log != nil {
			h.Log.Error("failed to seal client secret", "server_id", serverID, "error", err)
		}
		delete(sanitized, "clientSecret")
		return sanitized
	}
	sanitized["clientSecret"] = sealed
	return sanitized
}

func (h *Handler) createServer(w http.ResponseWriter, r *http.Request) {
	user := h.currentUser(w, r)
	if user == nil {
		return
	}
	form, err := parseMultipart(r, true)
	if err != nil {
		var ue *uploadError
		if errors.As(err, &ue) {
			httpx.JSON(w, ue.status, map[string]any{"error": ue.message})
			return
		}
		h.serverError(w, "Failed to create server", err)
		return
	}

	name := stringField(form.fields, "name")
	endpoint := stringField(form.fields, "endpoint")
	representativeQueries := stringField(form.fields, "representative_queries")
	transport := stringField(form.fields, "transport")
	authType := stringField(form.fields, "auth_type")
	description := stringField(form.fields, "description")
	submissionNote := stringField(form.fields, "submission_note")
	if name == "" || endpoint == "" || transport == "" || authType == "" {
		httpx.JSON(w, http.StatusBadRequest, map[string]any{"error": "Missing required fields: name, endpoint, transport, auth_type"})
		return
	}
	if submissionNote != "" && utf16Len(submissionNote) > 1000 {
		httpx.JSON(w, http.StatusBadRequest, map[string]any{"error": "Submission note must be less than 1000 characters"})
		return
	}

	var existingID string
	err = h.DB.QueryRow(r.Context(), `SELECT id FROM mcp_servers WHERE name = $1`, name).Scan(&existingID)
	if err == nil {
		httpx.JSON(w, http.StatusBadRequest, map[string]any{"error": fmt.Sprintf("Server with name '%s' already exists", name)})
		return
	}
	if !database.IsNoRows(err) {
		h.serverError(w, "Failed to create server", err)
		return
	}

	authConfig, authConfigProvided := form.fields["auth_config"]
	headers, headersProvided := form.fields["headers"]
	allowedTools, allowedToolsProvided := form.fields["allowed_tools"]

	var logoKey *string
	if len(form.logo) > 0 && form.logoFilename != "" {
		tempID := randomUUID()
		key := logoObjectKey(tempID, form.logoFilename)
		metadata := map[string]string{"uploaded-by": user.ID, "server-name": name}
		if _, err := h.Storage.Upload(r.Context(), key, form.logo, logoContentTypeCreate(form.logoFilename), metadata); err != nil {
			h.serverError(w, "Failed to create server", err)
			return
		}
		logoKey = &key
	}

	// Only registry managers may skip review: others can register a server as pending or draft, never published.
	initialStatus := "pending"
	if s := stringField(form.fields, "status"); s != "" && s != "pending" && s != "draft" {
		if h.RBAC == nil || !h.RBAC.HasCapability(r.Context(), user.ID, rbac.ManageRegistry) {
			httpx.JSON(w, http.StatusForbidden, map[string]any{"error": "Only registry managers can set the status of a new server"})
			return
		}
		initialStatus = s
	} else if s != "" {
		initialStatus = s
	}

	storedAuthConfig := "{}"
	if authConfigProvided && jsTruthyAuthConfig(authConfig) {
		cfgMap, ok := authConfig.(map[string]any)
		if !ok {
			cfgMap = map[string]any{}
		}
		sanitized, err := h.sanitizeAuthConfig(cfgMap)
		if err != nil {
			h.serverError(w, "Failed to create server", err)
			return
		}
		storedAuthConfig = marshalOr(sanitized, "{}")
	}
	storedHeaders := "{}"
	if headersProvided {
		storedHeaders = marshalOr(headers, "{}")
	}
	storedAllowedTools := "[]"
	if allowedToolsProvided {
		storedAllowedTools = marshalOr(allowedTools, "[]")
	}
	storedRepresentativeQueries := "[]"
	if representativeQueries != "" {
		// Validate JSON; fall back to an empty array when malformed.
		var parsed any
		if json.Unmarshal([]byte(representativeQueries), &parsed) == nil {
			storedRepresentativeQueries = representativeQueries
		}
	}

	var (
		recID          string
		recName        string
		recDescription *string
		recEndpoint    string
		recTransport   string
		recAuthType    string
		recLogoKey     *string
		recStatus      string
		recCreated     time.Time
		recModified    time.Time
	)
	var descriptionArg any
	if description != "" {
		descriptionArg = description
	}
	err = h.DB.QueryRow(r.Context(), `
		INSERT INTO mcp_servers (name, description, endpoint, transport, auth_type, auth_config, headers, logo_key, allowed_tools, representative_queries, submitter_id, status)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)
		RETURNING id, name, description, endpoint, transport, auth_type, logo_key, status, created_at, modified_at`,
		name, descriptionArg, endpoint, transport, authType, storedAuthConfig, storedHeaders, logoKey,
		storedAllowedTools, storedRepresentativeQueries, user.ID, initialStatus,
	).Scan(&recID, &recName, &recDescription, &recEndpoint, &recTransport, &recAuthType, &recLogoKey, &recStatus, &recCreated, &recModified)
	if err != nil {
		h.serverError(w, "Failed to create server", err)
		return
	}

	if initialStatus == "pending" {
		storedAuthConfigSnapshot := map[string]any{}
		if authConfigProvided && jsTruthyAuthConfig(authConfig) {
			cfgMap, ok := authConfig.(map[string]any)
			if !ok {
				cfgMap = map[string]any{}
			}
			sanitized, err := h.sanitizeAuthConfig(cfgMap)
			if err != nil {
				h.serverError(w, "Failed to create server", err)
				return
			}
			storedAuthConfigSnapshot = sanitized
		}
		snapshot := map[string]any{
			"name":         name,
			"endpoint":     endpoint,
			"transport":    transport,
			"auth_type":    authType,
			"auth_config":  storedAuthConfigSnapshot,
			"logo_key":     nullableString(logoKey),
			"submitted_at": httpx.NowISO(),
			"submitted_by": user.ID,
		}
		if description != "" {
			snapshot["description"] = description
		}
		if headersProvided && jsTruthy(headers) {
			snapshot["headers"] = headers
		} else {
			snapshot["headers"] = map[string]any{}
		}
		if allowedToolsProvided && jsTruthy(allowedTools) {
			snapshot["allowed_tools"] = allowedTools
		} else {
			snapshot["allowed_tools"] = []any{}
		}
		if rq, ok := form.fields["representative_queries"].(string); ok && rq != "" {
			var parsed any
			if json.Unmarshal([]byte(rq), &parsed) == nil {
				snapshot["representative_queries"] = parsed
			}
		} else {
			snapshot["representative_queries"] = []any{}
		}
		reason := submissionNote
		if reason == "" {
			reason = "Server submitted for review"
		}
		if _, err := h.DB.Exec(r.Context(), `
			INSERT INTO mcp_server_reviews (server_id, old_status, new_status, reason, config_snapshot)
			VALUES ($1, $2, $3, $4, $5)`,
			recID, "", "submitted", reason, marshalOr(snapshot, "{}")); err != nil {
			h.serverError(w, "Failed to create server", err)
			return
		}
	}

	logoURL, err := h.presign(r.Context(), recLogoKey)
	if err != nil {
		h.serverError(w, "Failed to create server", err)
		return
	}
	response := map[string]any{
		"id":          recID,
		"name":        recName,
		"description": nullableString(recDescription),
		"endpoint":    recEndpoint,
		"transport":   recTransport,
		"auth_type":   recAuthType,
		"logo_key":    nullableString(recLogoKey),
		"status":      recStatus,
		"created_at":  httpx.ISOString(recCreated),
		"modified_at": httpx.ISOString(recModified),
		"logo_url":    logoURL,
	}
	if authConfigProvided && jsTruthyAuthConfig(authConfig) {
		cfgMap, ok := authConfig.(map[string]any)
		if !ok {
			cfgMap = map[string]any{}
		}
		response["auth_config"] = maskSecrets(cfgMap)
	}

	h.logAudit(r.Context(), audit.EventServerRegistrationSubmitted, user.ID, map[string]any{
		"server_id":      recID,
		"server_name":    name,
		"endpoint":       endpoint,
		"auth_type":      authType,
		"transport":      transport,
		"initial_status": initialStatus,
	})

	httpx.JSON(w, http.StatusOK, map[string]any{"server": response})
}

// jsTruthyAuthConfig treats an empty string (JSON parse fallback) as falsy but
// empty objects as truthy, matching JS.
func jsTruthyAuthConfig(v any) bool {
	if s, ok := v.(string); ok {
		return s != ""
	}
	return jsTruthy(v)
}

func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		if r > 0xFFFF {
			n += 2
		} else {
			n++
		}
	}
	return n
}

type currentServerRow struct {
	Status       string
	Name         string
	Description  *string
	Endpoint     string
	Transport    string
	AuthType     string
	AuthConfig   []byte
	Headers      []byte
	AllowedTools []byte
	LogoKey      *string
	SubmitterID  string

	RepresentativeQueries string
}

func (h *Handler) updateServer(w http.ResponseWriter, r *http.Request) {
	user := h.currentUser(w, r)
	if user == nil {
		return
	}
	id := httpx.PathParam(r, "id")
	form, err := parseMultipart(r, false)
	if err != nil {
		var ue *uploadError
		if errors.As(err, &ue) {
			httpx.JSON(w, ue.status, map[string]any{"error": ue.message})
			return
		}
		h.serverError(w, "Failed to update server", err)
		return
	}

	var current currentServerRow
	err = h.DB.QueryRow(r.Context(), `
		SELECT status, name, description, endpoint, transport, auth_type,
		       auth_config, headers, allowed_tools, logo_key, submitter_id,
		       COALESCE(representative_queries, '[]'::jsonb)::text
		  FROM mcp_servers WHERE id = $1`, id).Scan(
		&current.Status, &current.Name, &current.Description, &current.Endpoint,
		&current.Transport, &current.AuthType, &current.AuthConfig, &current.Headers,
		&current.AllowedTools, &current.LogoKey, &current.SubmitterID,
		&current.RepresentativeQueries)
	if database.IsNoRows(err) {
		httpx.JSON(w, http.StatusNotFound, map[string]any{"error": "Server not found"})
		return
	}
	if err != nil {
		h.serverError(w, "Failed to update server", err)
		return
	}

	newLogoKey := current.LogoKey
	logoUploaded := len(form.logo) > 0 && form.logoFilename != ""
	if logoUploaded {
		key := logoObjectKey(id, form.logoFilename)
		metadata := map[string]string{"uploaded-by": user.ID, "server-id": id}
		if _, err := h.Storage.Upload(r.Context(), key, form.logo, logoContentTypeUpdate(form.logoFilename), metadata); err != nil {
			h.serverError(w, "Failed to upload logo", err)
			return
		}
		newLogoKey = &key
	}

	var (
		existingReviewID    string
		existingSnapshotRaw []byte
		hasExistingReview   bool
		pendingDescription  string
	)
	err = h.DB.QueryRow(r.Context(), `
		SELECT id, config_snapshot FROM mcp_server_reviews
		 WHERE server_id = $1 AND new_status = 'submitted' AND reviewer_id IS NULL
		 ORDER BY created_at DESC LIMIT 1`, id).Scan(&existingReviewID, &existingSnapshotRaw)
	switch {
	case err == nil:
		hasExistingReview = true
	case database.IsNoRows(err):
	default:
		h.serverError(w, "Failed to update server", err)
		return
	}
	if hasExistingReview {
		if len(existingSnapshotRaw) == 0 {
			// Literal behaviour: spreading a NULL snapshot throws.
			h.serverError(w, "Failed to update server", errors.New("config_snapshot is null"))
			return
		}
		decoded, derr := decodeJSONValue(existingSnapshotRaw)
		reviewConfig, _ := decoded.(map[string]any)
		if derr != nil || reviewConfig == nil {
			h.serverError(w, "Failed to update server", derr)
			return
		}
		if submittedBy, _ := reviewConfig["submitted_by"].(string); submittedBy != user.ID {
			httpx.JSON(w, http.StatusBadRequest, map[string]any{
				"error": "Cannot update server while it has an active review. Please wait for the current review to be completed.",
			})
			return
		}
		// A pending edit that uploaded a logo must keep it when the user saves
		// other fields without re-selecting the file. Otherwise the logo key
		// would be overwritten with the published server's (possibly empty) key.
		if !logoUploaded {
			if key, ok := reviewConfig["logo_key"].(string); ok && key != "" {
				newLogoKey = &key
			}
		}
		if description, ok := reviewConfig["description"].(string); ok {
			pendingDescription = description
		}
	}

	name := stringField(form.fields, "name")
	if name == "" {
		name = current.Name
	}
	description := stringField(form.fields, "description")
	if description == "" && pendingDescription != "" {
		description = pendingDescription
	}
	endpoint := stringField(form.fields, "endpoint")
	if endpoint == "" {
		endpoint = current.Endpoint
	}
	transport := stringField(form.fields, "transport")
	if transport == "" {
		transport = current.Transport
	}
	authType := stringField(form.fields, "auth_type")
	if authType == "" {
		authType = current.AuthType
	}

	proposed := map[string]any{
		"name":      name,
		"endpoint":  endpoint,
		"transport": transport,
		"auth_type": authType,
		"logo_key":  nullableString(newLogoKey),
	}
	if description != "" {
		proposed["description"] = description
	} else if current.Description != nil {
		proposed["description"] = *current.Description
	} else {
		proposed["description"] = nil
	}

	if v, ok := form.fields["auth_config"]; ok && jsTruthyAuthConfig(v) {
		proposed["auth_config"] = h.sanitizeAuthConfigForUpdate(r.Context(), spreadObject(v), id)
	} else {
		proposed["auth_config"] = decodeJSONObject(current.AuthConfig)
	}
	if v, ok := form.fields["headers"]; ok && jsTruthy(v) {
		proposed["headers"] = v
	} else {
		proposed["headers"] = decodeJSONObject(current.Headers)
	}
	if v, ok := form.fields["allowed_tools"]; ok && jsTruthy(v) {
		proposed["allowed_tools"] = v
	} else {
		proposed["allowed_tools"] = decodeJSONArray(current.AllowedTools)
	}
	if v, ok := form.fields["representative_queries"]; ok {
		if s, isStr := v.(string); isStr && s != "" {
			var parsed any
			if json.Unmarshal([]byte(s), &parsed) == nil {
				proposed["representative_queries"] = parsed
			}
		} else if !isStr {
			proposed["representative_queries"] = v
		}
	} else if current.RepresentativeQueries != "" {
		var parsed any
		if json.Unmarshal([]byte(current.RepresentativeQueries), &parsed) == nil {
			proposed["representative_queries"] = parsed
		}
	}
	proposed["submitted_at"] = httpx.NowISO()
	proposed["submitted_by"] = user.ID

	updateType := "new_review"
	if hasExistingReview {
		updateType = "modify_existing_review"
		if _, err := h.DB.Exec(r.Context(), `
			UPDATE mcp_server_reviews
			   SET config_snapshot = $2, reason = $3, created_at = NOW()
			 WHERE id = $1`, existingReviewID, marshalOr(proposed, "{}"), "Server update request"); err != nil {
			h.serverError(w, "Failed to update server", err)
			return
		}
	} else {
		oldStatus := "draft"
		if current.Status == "published" {
			oldStatus = "published"
		}
		if _, err := h.DB.Exec(r.Context(), `
			INSERT INTO mcp_server_reviews (server_id, old_status, new_status, reason, config_snapshot)
			VALUES ($1, $2, $3, $4, $5)`,
			id, oldStatus, "submitted", "Server update request", marshalOr(proposed, "{}")); err != nil {
			h.serverError(w, "Failed to update server", err)
			return
		}
	}

	currentLogoURL, err := h.presign(r.Context(), current.LogoKey)
	if err != nil {
		h.serverError(w, "Failed to update server", err)
		return
	}
	var proposedLogoKey *string
	if s, ok := proposed["logo_key"].(string); ok {
		proposedLogoKey = &s
	}
	proposedLogoURL, err := h.presign(r.Context(), proposedLogoKey)
	if err != nil {
		h.serverError(w, "Failed to update server", err)
		return
	}

	h.logAudit(r.Context(), audit.EventServerRegistrationUpdated, user.ID, map[string]any{
		"server_id":     id,
		"server_name":   name,
		"endpoint":      endpoint,
		"auth_type":     authType,
		"transport":     transport,
		"was_published": current.Status == "published",
		"update_type":   updateType,
	})

	response := map[string]any{
		"status":         current.Status,
		"name":           current.Name,
		"description":    nullableString(current.Description),
		"endpoint":       current.Endpoint,
		"transport":      current.Transport,
		"auth_type":      current.AuthType,
		"auth_config":    decodeJSONObject(current.AuthConfig),
		"headers":        decodeJSONObject(current.Headers),
		"allowed_tools":  decodeJSONArray(current.AllowedTools),
		"logo_key":       nullableString(current.LogoKey),
		"submitter_id":   current.SubmitterID,
		"id":             id,
		"logo_url":       currentLogoURL,
		"pending_review": true,
		"proposed_changes": func() map[string]any {
			cp := make(map[string]any, len(proposed)+1)
			for k, v := range proposed {
				cp[k] = v
			}
			cp["logo_url"] = proposedLogoURL
			return cp
		}(),
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"server": response})
}

type serverDetailRow struct {
	ID                    string
	Name                  string
	Description           *string
	Endpoint              string
	Transport             string
	AuthType              string
	AuthConfig            []byte
	LogoKey               *string
	AllowedTools          []byte
	Status                string
	CreatedAt             time.Time
	ModifiedAt            time.Time
	Headers               []byte
	RepresentativeQueries string
	SubmitterEmail        *string
	SubmitterUsername     *string
	SubmissionNote        *string
	ProposedConfig        []byte
	ReviewType            string
}

func (h *Handler) getServer(w http.ResponseWriter, r *http.Request) {
	if h.currentUser(w, r) == nil {
		return
	}
	id := httpx.PathParam(r, "id")

	var (
		userReviewSnapshot []byte
		userReviewReason   *string
	)
	err := h.DB.QueryRow(r.Context(), `
		SELECT config_snapshot, reason FROM mcp_server_reviews
		 WHERE server_id = $1 AND new_status = 'submitted' AND reviewer_id IS NULL
		 ORDER BY created_at DESC LIMIT 1`, id).Scan(&userReviewSnapshot, &userReviewReason)
	hasReview := err == nil
	if err != nil && !database.IsNoRows(err) {
		h.serverError(w, "Failed to get server", err)
		return
	}

	var row serverDetailRow
	err = h.DB.QueryRow(r.Context(), `
		SELECT ms.id, ms.name, ms.description, ms.endpoint, ms.transport, ms.auth_type,
		       ms.auth_config, ms.logo_key, ms.allowed_tools, ms.status, ms.created_at,
		       ms.modified_at, ms.headers,
		       COALESCE(ms.representative_queries, '[]'::jsonb)::text AS representative_queries,
		       u.email AS submitter_email, u.username AS submitter_username,
		       sr.reason AS submission_note, sr.config_snapshot AS proposed_config,
		       CASE WHEN sr.old_status = 'published' THEN 'update' ELSE 'new' END AS review_type
		  FROM mcp_servers ms
		  LEFT JOIN users u ON ms.submitter_id = u.id
		  LEFT JOIN mcp_server_reviews sr ON ms.id = sr.server_id
		       AND sr.new_status = 'submitted'
		       AND sr.created_at = (SELECT MIN(created_at) FROM mcp_server_reviews sr2
		                             WHERE sr2.server_id = ms.id AND sr2.new_status = 'submitted')
		 WHERE ms.id = $1`, id).Scan(
		&row.ID, &row.Name, &row.Description, &row.Endpoint, &row.Transport, &row.AuthType,
		&row.AuthConfig, &row.LogoKey, &row.AllowedTools, &row.Status, &row.CreatedAt,
		&row.ModifiedAt, &row.Headers, &row.RepresentativeQueries, &row.SubmitterEmail, &row.SubmitterUsername,
		&row.SubmissionNote, &row.ProposedConfig, &row.ReviewType)
	if database.IsNoRows(err) {
		httpx.JSON(w, http.StatusNotFound, map[string]any{"error": "Server not found"})
		return
	}
	if err != nil {
		h.serverError(w, "Failed to get server", err)
		return
	}

	var (
		configToUse    map[string]any
		logoKeyToUse   *string
		submissionNote any
	)
	if hasReview {
		if len(userReviewSnapshot) == 0 {
			h.serverError(w, "Failed to get server", errors.New("config_snapshot is null"))
			return
		}
		decoded, derr := decodeJSONValue(userReviewSnapshot)
		configToUse, _ = decoded.(map[string]any)
		if derr != nil || configToUse == nil {
			h.serverError(w, "Failed to get server", derr)
			return
		}
		if s, ok := configToUse["logo_key"].(string); ok {
			logoKeyToUse = &s
		}
		submissionNote = nullableString(userReviewReason)
	} else {
		configToUse = map[string]any{
			"name":          row.Name,
			"description":   nullableString(row.Description),
			"endpoint":      row.Endpoint,
			"transport":     row.Transport,
			"auth_type":     row.AuthType,
			"auth_config":   decodeJSONObject(row.AuthConfig),
			"headers":       decodeJSONObject(row.Headers),
			"allowed_tools": decodeJSONArray(row.AllowedTools),
			"logo_key":      nullableString(row.LogoKey),
		}
		logoKeyToUse = row.LogoKey
		submissionNote = nullableString(row.SubmissionNote)
	}

	logoURL, err := h.presign(r.Context(), logoKeyToUse)
	if err != nil {
		h.serverError(w, "Failed to get server", err)
		return
	}

	var representativeQueries []any
	if err := json.Unmarshal([]byte(row.RepresentativeQueries), &representativeQueries); err != nil || representativeQueries == nil {
		representativeQueries = []any{}
	}

	response := map[string]any{
		"id":                     row.ID,
		"name":                   row.Name,
		"description":            nullableString(row.Description),
		"endpoint":               row.Endpoint,
		"transport":              row.Transport,
		"auth_type":              row.AuthType,
		"auth_config":            maskSecrets(decodeJSONObject(row.AuthConfig)),
		"logo_key":               nullableString(row.LogoKey),
		"allowed_tools":          decodeJSONArray(row.AllowedTools),
		"representative_queries": representativeQueries,
		"status":                 row.Status,
		"created_at":             httpx.ISOString(row.CreatedAt),
		"modified_at":            httpx.ISOString(row.ModifiedAt),
		"headers":                maskSecrets(decodeJSONObject(row.Headers)),
		"submitter_email":        nullableString(row.SubmitterEmail),
		"submitter_username":     nullableString(row.SubmitterUsername),
		"submission_note":        submissionNote,
		"proposed_config":        nil,
		"review_type":            row.ReviewType,
	}
	for _, key := range []string{"name", "description", "endpoint", "transport", "auth_type", "allowed_tools", "representative_queries"} {
		if v, ok := configToUse[key]; ok {
			response[key] = v
		}
	}
	if v, ok := configToUse["auth_config"]; ok {
		response["auth_config"] = maskSecrets(v)
	} else {
		delete(response, "auth_config")
	}
	if v, ok := configToUse["headers"]; ok {
		response["headers"] = maskSecrets(v)
	} else {
		delete(response, "headers")
	}
	response["logo_url"] = logoURL

	if len(row.ProposedConfig) > 0 {
		decoded, derr := decodeJSONValue(row.ProposedConfig)
		proposed, _ := decoded.(map[string]any)
		if derr == nil && proposed != nil {
			var proposedKey *string
			if s, ok := proposed["logo_key"].(string); ok {
				proposedKey = &s
			}
			proposedURL, err := h.presign(r.Context(), proposedKey)
			if err != nil {
				h.serverError(w, "Failed to get server", err)
				return
			}
			proposed["logo_url"] = proposedURL
			response["proposed_config"] = maskSecrets(proposed)
		}
	}
	if _, ok := response["proposed_config"]; !ok || response["proposed_config"] == nil {
		delete(response, "proposed_config")
	}
	response["user_has_pending_review"] = hasReview

	httpx.JSON(w, http.StatusOK, map[string]any{"server": response})
}

var errReviewServerNotFound = errors.New("review: server not found")

func (h *Handler) reviewServer(w http.ResponseWriter, r *http.Request) {
	user := h.currentUser(w, r)
	if user == nil {
		return
	}
	id := httpx.PathParam(r, "id")
	body, err := httpx.DecodeMap(r)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	for key := range body {
		if key != "status" && key != "reason" {
			httpx.WriteError(w, httpx.Validation("body must NOT have additional properties"))
			return
		}
	}
	rawStatus, ok := body["status"]
	if !ok {
		httpx.WriteError(w, httpx.Validation("body must have required property 'status'"))
		return
	}
	newStatus, _ := rawStatus.(string)
	if newStatus != "approved" && newStatus != "rejected" {
		httpx.WriteError(w, httpx.Validation("body/status must be equal to one of the allowed values"))
		return
	}
	reason := ""
	reasonProvided := false
	if rawReason, ok := body["reason"]; ok {
		s, isString := rawReason.(string)
		if !isString {
			httpx.WriteError(w, httpx.Validation("body/reason must be string"))
			return
		}
		reason = s
		reasonProvided = true
	}

	err = h.DB.Transaction(r.Context(), func(tx pgx.Tx) error {
		var serverID string
		if err := tx.QueryRow(r.Context(), `SELECT id FROM mcp_servers WHERE id = $1`, id).Scan(&serverID); err != nil {
			if database.IsNoRows(err) {
				return errReviewServerNotFound
			}
			return err
		}
		var (
			snapshotRaw []byte
			oldStatus   string
		)
		if err := tx.QueryRow(r.Context(), `
			SELECT config_snapshot, old_status FROM mcp_server_reviews
			 WHERE server_id = $1 AND new_status = 'submitted'
			 ORDER BY created_at DESC LIMIT 1`, id).Scan(&snapshotRaw, &oldStatus); err != nil {
			return err
		}
		if len(snapshotRaw) == 0 {
			return errors.New("config_snapshot is null")
		}
		decoded, derr := decodeJSONValue(snapshotRaw)
		snapshot, _ := decoded.(map[string]any)
		if derr != nil || snapshot == nil {
			return errors.New("config_snapshot is invalid")
		}

		if newStatus == "approved" {
			descriptionArg := jsonbValue(snapshot, "description")
			logoKeyArg := jsonbValue(snapshot, "logo_key")
			if _, err := tx.Exec(r.Context(), `
				UPDATE mcp_servers SET
				  name = $2, description = $3, endpoint = $4, transport = $5,
				  auth_type = $6, auth_config = $7, headers = $8, allowed_tools = $9,
				  logo_key = $10, representative_queries = COALESCE($11::jsonb, mcp_servers.representative_queries),
				  status = 'published', modified_at = NOW()
				WHERE id = $1`,
				id,
				jsonbValue(snapshot, "name"),
				descriptionArg,
				jsonbValue(snapshot, "endpoint"),
				jsonbValue(snapshot, "transport"),
				jsonbValue(snapshot, "auth_type"),
				jsonbText(snapshot, "auth_config", "{}"),
				jsonbText(snapshot, "headers", "{}"),
				jsonbText(snapshot, "allowed_tools", "[]"),
				logoKeyArg,
				jsonbText(snapshot, "representative_queries", "null"),
			); err != nil {
				return err
			}
		}

		var reasonArg any
		if reasonProvided {
			reasonArg = reason
		}
		if _, err := tx.Exec(r.Context(), `
			UPDATE mcp_server_reviews
			   SET reviewer_id = $1, new_status = $2, reason = $3
			 WHERE server_id = $4 AND new_status = 'submitted'`,
			user.ID, newStatus, reasonArg, id); err != nil {
			return err
		}

		event := audit.EventServerRegistrationRejected
		if newStatus == "approved" {
			event = audit.EventServerRegistrationApproved
		}
		details := map[string]any{
			"server_id":     id,
			"server_name":   snapshot["name"],
			"review_reason": reasonArg,
			"was_update":    oldStatus == "published",
		}
		rawDetails, _ := json.Marshal(details)
		// Audit failures must never roll the transaction back.
		_, _ = tx.Exec(r.Context(),
			`INSERT INTO audit_logs (event, user_id, details) VALUES ($1, $2, $3)`,
			event, user.ID, string(rawDetails))
		return nil
	})
	if errors.Is(err, errReviewServerNotFound) {
		httpx.JSON(w, http.StatusNotFound, map[string]any{"error": "Server not found"})
		return
	}
	if err != nil {
		h.serverError(w, "Failed to review server", err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"success": true})
}

func jsonbValue(m map[string]any, key string) any {
	v, ok := m[key]
	if !ok {
		return nil
	}
	if v == nil {
		return nil
	}
	return v
}

func jsonbText(m map[string]any, key, fallback string) string {
	v, ok := m[key]
	if !ok || v == nil {
		if fallback == "null" {
			return "null"
		}
		b, _ := json.Marshal(v)
		if string(b) == "null" {
			return "null"
		}
		return fallback
	}
	b, err := json.Marshal(v)
	if err != nil {
		return fallback
	}
	return string(b)
}

func (h *Handler) deleteServer(w http.ResponseWriter, r *http.Request) {
	if h.currentUser(w, r) == nil {
		return
	}
	id := httpx.PathParam(r, "id")
	tag, err := h.DB.Exec(r.Context(), `DELETE FROM mcp_servers WHERE id = $1`, id)
	if err != nil {
		h.serverError(w, "Failed to delete server", err)
		return
	}
	if tag.RowsAffected() == 0 {
		httpx.JSON(w, http.StatusNotFound, map[string]any{"error": "Server not found"})
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"success": true})
}

func (h *Handler) checkName(w http.ResponseWriter, r *http.Request) {
	user := h.currentUser(w, r)
	if user == nil {
		return
	}
	name := httpx.Query(r, "name", "")
	if name == "" {
		httpx.JSON(w, http.StatusBadRequest, map[string]any{"error": "Name parameter is required"})
		return
	}
	var (
		id          string
		submitterID string
		status      string
	)
	err := h.DB.QueryRow(r.Context(), `
		SELECT id, submitter_id, status FROM mcp_servers
		 WHERE LOWER(name) = LOWER($1) LIMIT 1`, name).Scan(&id, &submitterID, &status)
	if database.IsNoRows(err) {
		httpx.JSON(w, http.StatusOK, map[string]any{"exists": false})
		return
	}
	if err != nil {
		h.serverError(w, "Failed to check server name", err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{
		"exists":   true,
		"serverId": id,
		"isOwner":  submitterID == user.ID,
		"status":   status,
	})
}

func (h *Handler) testConnection(w http.ResponseWriter, r *http.Request) {
	user := h.currentUser(w, r)
	if user == nil {
		return
	}
	body, err := httpx.DecodeMap(r)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	endpoint, _ := body["endpoint"].(string)
	if endpoint == "" {
		httpx.JSON(w, http.StatusBadRequest, map[string]any{"error": "Missing endpoint parameter"})
		return
	}
	authType, _ := body["auth_type"].(string)
	authConfig, _ := body["auth_config"].(map[string]any)

	headers := map[string]string{}
	var accessToken string
	var testTokens map[string]any
	if authType == "oauth" {
		if sess := session.From(r.Context()); sess != nil {
			if raw, ok := sess.Get("testOAuthTokens").(map[string]any); ok {
				testTokens = raw
			}
		}
		if testTokens == nil {
			httpx.JSON(w, http.StatusBadRequest, map[string]any{
				"error": "No OAuth test tokens found. Please sign in with OAuth first.",
			})
			return
		}
		accessToken, _ = testTokens["accessToken"].(string)
	} else if authType == "apikey" {
		testAPIKey, _ := body["test_api_key"].(string)
		apiKeyHeader, _ := body["api_key_header"].(string)
		if testAPIKey == "" || apiKeyHeader == "" {
			httpx.JSON(w, http.StatusBadRequest, map[string]any{"error": "API key and header name required for testing"})
			return
		}
		headers[apiKeyHeader] = testAPIKey
	}

	var clientSecret string
	if authType == "oauth" {
		if s, ok := testTokens["clientSecret"].(string); ok && s != "" {
			clientSecret = s
			if strings.Contains(clientSecret, "Fe26.2") {
				var plain string
				if err := security.IronUnseal(clientSecret, h.Config.IronSecret, &plain); err == nil {
					clientSecret = plain
				}
			}
		} else if authConfig != nil {
			clientSecret, _ = authConfig["clientSecret"].(string)
		}
	}
	_ = clientSecret

	serverConfig := mcpclient.ServerConfig{
		Name:        "test-server",
		Endpoint:    endpoint,
		Headers:     headers,
		AccessToken: accessToken,
	}
	proxy := mcpclient.NewProxy([]mcpclient.ServerConfig{serverConfig})
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	tools, err := proxy.ListTools(ctx)
	if err != nil {
		h.writeTestConnectionError(w, err, authType)
		return
	}
	clean := make([]map[string]any, 0, len(tools))
	for _, tool := range tools {
		name, _ := tool["name"].(string)
		name = strings.TrimPrefix(name, "test-server_")
		description, _ := tool["description"].(string)
		description = strings.TrimPrefix(description, "[test-server] ")
		item := map[string]any{"name": name, "description": description}
		if schema, ok := tool["inputSchema"]; ok {
			item["inputSchema"] = schema
		}
		clean = append(clean, item)
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"success": true, "tools": clean})
}

func (h *Handler) writeTestConnectionError(w http.ResponseWriter, err error, authType string) {
	message := "Connection test failed"
	if err != nil {
		msg := err.Error()
		switch {
		case strings.Contains(msg, "Connection timeout"):
			message = "Connection timed out. Please check the server URL and try again."
		case strings.Contains(msg, "Failed to create client"):
			message = "Unable to connect to the MCP server. Please verify the endpoint URL."
		case strings.Contains(msg, "401") || strings.Contains(msg, "Unauthorized"):
			if authType == "oauth" {
				httpx.JSON(w, http.StatusOK, map[string]any{
					"success": true,
					"message": "OAuth server responded correctly. Ready for authentication flow.",
					"tools":   []any{},
				})
				return
			}
			message = "Authentication failed. Please check your credentials."
		case strings.Contains(msg, "403") || strings.Contains(msg, "Forbidden"):
			message = "Access forbidden. Please check your permissions."
		case strings.Contains(msg, "404") || strings.Contains(msg, "Not Found"):
			message = "Server not found. Please verify the endpoint URL."
		default:
			message = "Connection failed: " + msg
		}
	}
	httpx.JSON(w, http.StatusBadRequest, map[string]any{"error": message})
}
