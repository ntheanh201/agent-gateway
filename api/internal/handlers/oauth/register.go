package oauth

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"mcp-relay/api/internal/database"
	"mcp-relay/api/internal/httpx"
	"mcp-relay/api/internal/oauthserver"
)

// register implements POST /api/oauth/register (RFC 7591 self-service DCR).
func (h *Handler) register(w http.ResponseWriter, r *http.Request) {
	data, err := httpx.DecodeMap(r)
	if err != nil {
		httpx.JSON(w, http.StatusBadRequest, map[string]any{"error": "Invalid JSON body"})
		return
	}
	redirectURIs, ok := stringSliceValue(data, "redirect_uris")
	if !ok {
		writeErrorBody(w, http.StatusBadRequest, "invalid_redirect_uri",
			"redirect_uris is required and must be an array")
		return
	}

	clientID, err := h.Engine.GenerateKey(oauthserver.PrefixClientID)
	if err != nil {
		writeErrorBody(w, http.StatusInternalServerError, "server_error", "Failed to register OAuth client")
		return
	}
	clientSecret, err := h.Engine.GenerateKey(oauthserver.PrefixClientSecret)
	if err != nil {
		writeErrorBody(w, http.StatusInternalServerError, "server_error", "Failed to register OAuth client")
		return
	}

	metadata := map[string]any{
		"client_name":                "MCP Client",
		"redirect_uris":              redirectURIs,
		"scope":                      "",
		"grant_types":                []any{"authorization_code", "refresh_token"},
		"response_types":             []any{"code"},
		"token_endpoint_auth_method": "client_secret_post",
	}
	for k, v := range data {
		metadata[k] = v
	}

	prepped, err := h.Engine.PrepKeyForStorage(clientSecret, oauthserver.PrefixClientSecret)
	if err != nil {
		writeErrorBody(w, http.StatusInternalServerError, "server_error", "Failed to register OAuth client")
		return
	}
	secrets, _ := json.Marshal([]oauthserver.StoredSecret{*prepped})
	metaJSON, err := json.Marshal(metadata)
	if err != nil {
		writeErrorBody(w, http.StatusInternalServerError, "server_error", "Failed to register OAuth client")
		return
	}
	if _, err := h.DB.Exec(r.Context(), `
		INSERT INTO oauth_clients (client_id, meta, secrets, created_at, modified_at)
		VALUES ($1, $2::jsonb, $3::jsonb, NOW(), NOW())`,
		clientID, string(metaJSON), string(secrets)); err != nil {
		if h.Log != nil {
			h.Log.Error("oauth: client registration failed", "error", err)
		}
		writeErrorBody(w, http.StatusInternalServerError, "server_error", "Failed to register OAuth client")
		return
	}

	// The original spreads clientMetadata last, so request fields override the
	// generated credentials in the response only.
	response := map[string]any{
		"client_id":                 clientID,
		"client_secret":             clientSecret,
		"client_secret_expires_at":  0,
		"registration_access_token": nil,
		"registration_client_uri":   nil,
		"client_id_issued_at":       time.Now().Unix(),
	}
	for k, v := range metadata {
		response[k] = v
	}
	httpx.JSON(w, http.StatusCreated, response)
}

// token implements POST /api/oauth/token.
func (h *Handler) token(w http.ResponseWriter, r *http.Request) {
	body := map[string]string{}
	if strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "application/x-www-form-urlencoded") {
		parsed, err := parseFormBody(r)
		if err != nil {
			writeErrorBody(w, http.StatusBadRequest, "invalid_request", "Invalid request: unable to parse form body")
			return
		}
		body = parsed
	}
	query := map[string]string{}
	for k, v := range r.URL.Query() {
		if len(v) > 0 {
			query[k] = v[0]
		}
	}
	resp, oerr := h.Engine.Token(r.Context(), oauthserver.TokenRequest{
		Method:        r.Method,
		ContentType:   r.Header.Get("Content-Type"),
		Authorization: r.Header.Get("Authorization"),
		Body:          body,
		Query:         query,
	})
	if oerr != nil {
		writeErrorBody(w, oerr.Status, oerr.Name, oerr.Message)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	httpx.JSON(w, http.StatusOK, resp)
}

// revoke implements POST /api/oauth/revoke (RFC 7009).
func (h *Handler) revoke(w http.ResponseWriter, r *http.Request) {
	body := map[string]string{}
	contentType := strings.ToLower(r.Header.Get("Content-Type"))
	switch {
	case strings.HasPrefix(contentType, "application/x-www-form-urlencoded"):
		parsed, err := parseFormBody(r)
		if err != nil {
			httpx.JSON(w, http.StatusOK, map[string]any{})
			return
		}
		body = parsed
	case strings.HasPrefix(contentType, "application/json"):
		parsed, err := parseJSONStringMap(r)
		if err != nil {
			httpx.JSON(w, http.StatusOK, map[string]any{})
			return
		}
		body = parsed
	}
	if oerr := h.Engine.Revoke(r.Context(), oauthserver.RevokeRequest{
		Authorization: r.Header.Get("Authorization"),
		Body:          body,
	}); oerr != nil {
		writeErrorBody(w, oerr.Status, oerr.Name, oerr.Message)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{})
}

// consentData implements GET /api/oauth/consent-data.
func (h *Handler) consentData(w http.ResponseWriter, r *http.Request) {
	clientID := queryValue(r, "client_id")
	resource := queryValue(r, "resource")

	if clientID == "" {
		writeErrorBody(w, http.StatusBadRequest, "invalid_request", "Missing required parameter: client_id")
		return
	}

	var profileID string
	if resource != "" {
		id, parsed, matched := oauthserver.ProfileIDFromResource(resource)
		if !parsed {
			writeErrorBody(w, http.StatusInternalServerError, "server_error", "Invalid URL")
			return
		}
		if !matched {
			writeErrorBody(w, http.StatusBadRequest, "invalid_resource", "Resource must be profile MCP endpoint")
			return
		}
		profileID = id
	}

	record, err := h.Engine.GetClientRecordByClientID(r.Context(), clientID)
	if err != nil {
		writeErrorBody(w, http.StatusInternalServerError, "server_error", err.Error())
		return
	}
	if record == nil {
		writeErrorBody(w, http.StatusNotFound, "invalid_client", "Unknown client")
		return
	}
	user := h.sessionUser(r)
	if user == nil {
		writeErrorBody(w, http.StatusUnauthorized, "authentication_required", "User must be authenticated")
		return
	}

	type profileJSON struct {
		ID          string  `json:"id"`
		Name        string  `json:"name"`
		Description *string `json:"description"`
	}
	var profile *profileJSON
	available := []profileJSON{}
	if profileID != "" {
		var (
			id          string
			name        string
			description *string
			ownerID     string
		)
		err := h.DB.QueryRow(r.Context(),
			`SELECT id, name, description, user_id FROM profiles WHERE id = $1`, profileID).
			Scan(&id, &name, &description, &ownerID)
		if err != nil {
			if database.IsNoRows(err) {
				writeErrorBody(w, http.StatusNotFound, "invalid_resource", "Profile not found")
				return
			}
			writeErrorBody(w, http.StatusInternalServerError, "server_error", err.Error())
			return
		}
		if ownerID != user.ID {
			writeErrorBody(w, http.StatusForbidden, "access_denied", "Profile access denied")
			return
		}
		profile = &profileJSON{ID: profileID, Name: name, Description: description}
	} else {
		rows, err := h.DB.Query(r.Context(),
			`SELECT id, name, description FROM profiles WHERE user_id = $1 ORDER BY name`, user.ID)
		if err != nil {
			writeErrorBody(w, http.StatusInternalServerError, "server_error", err.Error())
			return
		}
		defer rows.Close()
		for rows.Next() {
			var item profileJSON
			if err := rows.Scan(&item.ID, &item.Name, &item.Description); err != nil {
				writeErrorBody(w, http.StatusInternalServerError, "server_error", err.Error())
				return
			}
			available = append(available, item)
		}
	}

	clientJSON := map[string]any{"id": clientID}
	if name := metaStringPtr(record.Meta, "client_name"); name != nil {
		clientJSON["name"] = *name
	}
	if uri := metaStringPtr(record.Meta, "client_uri"); uri != nil {
		clientJSON["uri"] = *uri
	}
	if logo := metaStringPtr(record.Meta, "logo_uri"); logo != nil {
		clientJSON["logo_uri"] = *logo
	}

	authorization := map[string]any{}
	for _, key := range []string{"redirect_uri", "resource", "scope", "state", "code_challenge", "code_challenge_method", "response_type"} {
		if v, ok := r.URL.Query()[key]; ok && len(v) > 0 {
			authorization[key] = v[0]
		}
	}

	permissions := []string{
		"Access MCP tools and resources in the selected profile",
		"Execute MCP requests on your behalf",
		"Read MCP server responses and data",
	}
	if profile != nil {
		permissions[0] = `Access MCP tools and resources in the "` + profile.Name + `" profile`
	}

	httpx.JSON(w, http.StatusOK, map[string]any{
		"client":            clientJSON,
		"profile":           profile,
		"availableProfiles": available,
		"authorization":     authorization,
		"permissions":       permissions,
	})
}
