package oauth

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"mcp-relay/api/internal/audit"
	"mcp-relay/api/internal/auth"
	"mcp-relay/api/internal/httpx"
	"mcp-relay/api/internal/oauthserver"
)

type authorizedClientJSON struct {
	ID             string  `json:"id"`
	ClientID       string  `json:"clientId"`
	Name           string  `json:"name"`
	ClientURI      *string `json:"clientUri,omitempty"`
	LogoURI        *string `json:"logoUri,omitempty"`
	AuthorizedAt   string  `json:"authorizedAt"`
	LastUsed       *string `json:"lastUsed"`
	ResourceURI    string  `json:"resourceUri"`
	Scope          string  `json:"scope"`
	HasActiveToken *bool   `json:"hasActiveToken"`
	TokenExpiresAt *string `json:"tokenExpiresAt"`
}

// listClients implements GET /api/oauth/clients.
func (h *Handler) listClients(w http.ResponseWriter, r *http.Request) {
	user := auth.UserFrom(r.Context())
	if user == nil {
		httpx.WriteError(w, httpx.Unauthorized("Unauthorized"))
		return
	}
	rows, err := h.DB.Query(r.Context(), `
		SELECT DISTINCT
			c.id, c.client_id, c.meta, a.granted_at, a.resource_uri, a.scope,
			t.created_at AS token_created_at, t.access_token_expires_at
		FROM oauth_authorizations a
		JOIN oauth_clients c ON a.client_id = c.id
		LEFT JOIN oauth_tokens t ON t.client_id = c.id
			AND t.user_id = a.user_id
			AND t.resource_uri = a.resource_uri
			AND t.revoked_at IS NULL
		WHERE a.user_id = $1
		ORDER BY a.granted_at DESC`, user.ID)
	if err != nil {
		writeErrorOnly(w, http.StatusInternalServerError, "Failed to fetch authorized clients")
		return
	}
	defer rows.Close()

	clients := []authorizedClientJSON{}
	for rows.Next() {
		var (
			id           string
			clientID     string
			metaRaw      []byte
			grantedAt    time.Time
			resourceURI  string
			scope        *string
			tokenCreated *time.Time
			tokenExpires *time.Time
		)
		if err := rows.Scan(&id, &clientID, &metaRaw, &grantedAt, &resourceURI, &scope, &tokenCreated, &tokenExpires); err != nil {
			writeErrorOnly(w, http.StatusInternalServerError, "Failed to fetch authorized clients")
			return
		}
		meta := decodeMeta(metaRaw)
		name := "Unnamed Application"
		if v := metaStringPtr(meta, "client_name"); v != nil {
			name = *v
		}
		item := authorizedClientJSON{
			ID:           id,
			ClientID:     clientID,
			Name:         name,
			ClientURI:    metaStringPtr(meta, "client_uri"),
			LogoURI:      metaStringPtr(meta, "logo_uri"),
			AuthorizedAt: httpx.ISOString(grantedAt),
			ResourceURI:  resourceURI,
			Scope:        deref(scope),
		}
		if tokenCreated != nil {
			formatted := httpx.ISOString(*tokenCreated)
			item.LastUsed = &formatted
		}
		if tokenExpires != nil {
			formatted := httpx.ISOString(*tokenExpires)
			item.TokenExpiresAt = &formatted
			active := tokenExpires.After(time.Now())
			item.HasActiveToken = &active
		}
		clients = append(clients, item)
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"clients": clients})
}

var (
	errClientNotFound  = errors.New("client not found")
	errNoAuthorization = errors.New("no authorization found")
)

// revokeClientAuthorization implements DELETE /api/oauth/clients/revoke.
func (h *Handler) revokeClientAuthorization(w http.ResponseWriter, r *http.Request) {
	user := auth.UserFrom(r.Context())
	if user == nil {
		httpx.WriteError(w, httpx.Unauthorized("Unauthorized"))
		return
	}
	if !queryPresent(r, "clientId") {
		httpx.WriteError(w, httpx.Validation("querystring must have required property 'clientId'"))
		return
	}
	clientID := queryValue(r, "clientId")

	var (
		internalID string
		rowClient  string
		meta       map[string]any
	)
	err := h.DB.Transaction(r.Context(), func(tx pgx.Tx) error {
		var metaRaw []byte
		if err := tx.QueryRow(r.Context(),
			`SELECT id, client_id, meta FROM oauth_clients WHERE client_id = $1`, clientID).
			Scan(&internalID, &rowClient, &metaRaw); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return errClientNotFound
			}
			return err
		}
		meta = decodeMeta(metaRaw)
		if _, err := tx.Exec(r.Context(),
			`UPDATE oauth_tokens SET revoked_at = NOW()
			 WHERE client_id = $1 AND user_id = $2 AND revoked_at IS NULL`, internalID, user.ID); err != nil {
			return err
		}
		tag, err := tx.Exec(r.Context(),
			`DELETE FROM oauth_authorizations WHERE client_id = $1 AND user_id = $2`, internalID, user.ID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return errNoAuthorization
		}
		return nil
	})
	switch {
	case errors.Is(err, errClientNotFound):
		writeErrorOnly(w, http.StatusNotFound, "Client not found")
		return
	case errors.Is(err, errNoAuthorization):
		writeErrorOnly(w, http.StatusNotFound, "No authorization found for this client")
		return
	case err != nil:
		if h.Log != nil {
			h.Log.Error("oauth: revoking client authorization failed", "error", err)
		}
		writeErrorOnly(w, http.StatusInternalServerError, "Failed to revoke client authorization")
		return
	}

	if h.Audit != nil {
		details := map[string]any{
			"client_internal_id": internalID,
			"client_id":          rowClient,
			"client_name":        metaStringOr(meta, "client_name", "Unknown Client"),
			"method":             r.Method,
			"ip":                 httpx.ClientIP(r),
		}
		if ua := r.Header.Get("User-Agent"); ua != "" {
			details["user_agent"] = ua
		}
		h.Audit.MustLog(r.Context(), audit.EventAuthClientAuthorizationRevoked, user.ID, details)
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"success": true})
}

type adminClientJSON struct {
	ID                      string   `json:"id"`
	ClientID                string   `json:"clientId"`
	Name                    string   `json:"name"`
	ClientURI               *string  `json:"clientUri,omitempty"`
	LogoURI                 *string  `json:"logoUri,omitempty"`
	RedirectURIs            []string `json:"redirectUris"`
	GrantTypes              []string `json:"grantTypes"`
	TokenEndpointAuthMethod *string  `json:"tokenEndpointAuthMethod,omitempty"`
	Contacts                []string `json:"contacts"`
	TosURI                  *string  `json:"tosUri,omitempty"`
	PolicyURI               *string  `json:"policyUri,omitempty"`
	SoftwareID              *string  `json:"softwareId,omitempty"`
	SoftwareVersion         *string  `json:"softwareVersion,omitempty"`
	OwnerID                 *string  `json:"ownerId"`
	OwnerEmail              *string  `json:"ownerEmail"`
	CreatedAt               string   `json:"createdAt"`
	ModifiedAt              string   `json:"modifiedAt"`
	AuthorizationCount      int      `json:"authorizationCount"`
	ActiveTokenCount        int      `json:"activeTokenCount"`
}

const adminClientSelect = `
	SELECT
		c.id, c.client_id, c.meta, c.owner_id, c.created_at, c.modified_at,
		u.email AS owner_email,
		COUNT(DISTINCT a.user_id) AS authorization_count,
		COUNT(DISTINCT CASE WHEN t.revoked_at IS NULL AND t.access_token_expires_at > NOW() THEN t.user_id END) AS active_token_count
	FROM oauth_clients c
	LEFT JOIN users u ON c.owner_id = u.id
	LEFT JOIN oauth_authorizations a ON c.id = a.client_id
	LEFT JOIN oauth_tokens t ON c.id = t.client_id
`

func scanAdminClient(row pgx.Row) (*adminClientJSON, error) {
	var (
		id          string
		clientID    string
		metaRaw     []byte
		ownerID     *string
		createdAt   time.Time
		modifiedAt  time.Time
		ownerEmail  *string
		authCount   int64
		activeCount int64
	)
	if err := row.Scan(&id, &clientID, &metaRaw, &ownerID, &createdAt, &modifiedAt,
		&ownerEmail, &authCount, &activeCount); err != nil {
		return nil, err
	}
	meta := decodeMeta(metaRaw)
	name := "Unnamed Application"
	if v := metaStringPtr(meta, "client_name"); v != nil {
		name = *v
	}
	return &adminClientJSON{
		ID:                      id,
		ClientID:                clientID,
		Name:                    name,
		ClientURI:               metaStringPtr(meta, "client_uri"),
		LogoURI:                 metaStringPtr(meta, "logo_uri"),
		RedirectURIs:            metaStringSlice(meta, "redirect_uris"),
		GrantTypes:              metaStringSlice(meta, "grant_types"),
		TokenEndpointAuthMethod: metaStringPtr(meta, "token_endpoint_auth_method"),
		Contacts:                metaStringSlice(meta, "contacts"),
		TosURI:                  metaStringPtr(meta, "tos_uri"),
		PolicyURI:               metaStringPtr(meta, "policy_uri"),
		SoftwareID:              metaStringPtr(meta, "software_id"),
		SoftwareVersion:         metaStringPtr(meta, "software_version"),
		OwnerID:                 ownerID,
		OwnerEmail:              ownerEmail,
		CreatedAt:               httpx.ISOString(createdAt),
		ModifiedAt:              httpx.ISOString(modifiedAt),
		AuthorizationCount:      int(authCount),
		ActiveTokenCount:        int(activeCount),
	}, nil
}

// adminListClients implements GET /api/admin/oauth/clients.
func (h *Handler) adminListClients(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	rows, err := h.DB.Query(r.Context(), adminClientSelect+`
		WHERE c.owner_id IS NOT NULL
		GROUP BY c.id, c.client_id, c.meta, c.owner_id, c.created_at, c.modified_at, u.email
		ORDER BY c.created_at DESC`)
	if err != nil {
		writeErrorOnly(w, http.StatusInternalServerError, "Failed to fetch OAuth clients")
		return
	}
	defer rows.Close()
	clients := []*adminClientJSON{}
	for rows.Next() {
		item, err := scanAdminClient(rows)
		if err != nil {
			writeErrorOnly(w, http.StatusInternalServerError, "Failed to fetch OAuth clients")
			return
		}
		clients = append(clients, item)
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"clients": clients})
}

// adminGetClient implements GET /api/admin/oauth/clients/:id.
func (h *Handler) adminGetClient(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	id := httpx.PathParam(r, "id")
	row := h.DB.QueryRow(r.Context(), adminClientSelect+`
		WHERE c.id = $1
		GROUP BY c.id, c.client_id, c.meta, c.owner_id, c.created_at, c.modified_at, u.email`, id)
	client, err := scanAdminClient(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeErrorOnly(w, http.StatusNotFound, "Client not found")
			return
		}
		writeErrorOnly(w, http.StatusInternalServerError, "Failed to fetch OAuth client")
		return
	}
	httpx.JSON(w, http.StatusOK, client)
}

// adminCreateClient implements POST /api/admin/oauth/clients.
func (h *Handler) adminCreateClient(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireAdmin(w, r)
	if !ok {
		return
	}
	body, err := httpx.DecodeMap(r)
	if err != nil {
		httpx.WriteError(w, httpx.Validation("Invalid JSON body"))
		return
	}
	clientName, ok := requireString(w, body, "client_name")
	if !ok {
		return
	}
	redirectURIs, ok := requireStringArray(w, body, "redirect_uris")
	if !ok {
		return
	}
	grantTypes, _ := optionalStringArray(w, body, "grant_types")
	if grantTypes == nil {
		grantTypes = []string{"authorization_code", "refresh_token"}
	}
	authMethod := "client_secret_post"
	if value, present, ok := optionalString(w, body, "token_endpoint_auth_method"); !ok {
		return
	} else if present && value != "" {
		authMethod = value
	}

	var ownerID *string
	if ownerEmail, ok := body["owner_email"].(string); ok && ownerEmail != "" {
		var id string
		if err := h.DB.QueryRow(r.Context(), `SELECT id FROM users WHERE email = $1`, ownerEmail).Scan(&id); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				writeErrorOnly(w, http.StatusBadRequest, "Owner user not found")
				return
			}
			writeErrorOnly(w, http.StatusInternalServerError, "Failed to create OAuth client")
			return
		}
		ownerID = &id
	}

	clientID, err := h.Engine.GenerateKey(oauthserver.PrefixClientID)
	if err != nil {
		writeErrorOnly(w, http.StatusInternalServerError, "Failed to create OAuth client")
		return
	}
	clientSecret, err := h.Engine.GenerateKey(oauthserver.PrefixClientSecret)
	if err != nil {
		writeErrorOnly(w, http.StatusInternalServerError, "Failed to create OAuth client")
		return
	}

	metadata := map[string]any{
		"client_name":                clientName,
		"redirect_uris":              redirectURIs,
		"grant_types":                grantTypes,
		"response_types":             []string{"code"},
		"token_endpoint_auth_method": authMethod,
	}
	for _, key := range []string{"client_uri", "logo_uri", "scope", "tos_uri", "policy_uri", "software_id", "software_version"} {
		value, present, ok := optionalString(w, body, key)
		if !ok {
			return
		}
		if present && value != "" {
			metadata[key] = value
		}
	}
	if contacts, valid := optionalStringArray(w, body, "contacts"); !valid {
		return
	} else if len(contacts) > 0 {
		metadata["contacts"] = contacts
	}

	prepped, err := h.Engine.PrepKeyForStorage(clientSecret, oauthserver.PrefixClientSecret)
	if err != nil {
		writeErrorOnly(w, http.StatusInternalServerError, "Failed to create OAuth client")
		return
	}
	secrets, _ := json.Marshal([]any{prepped})
	metaJSON, _ := json.Marshal(metadata)

	var (
		createdID string
		createdAt time.Time
	)
	err = h.DB.QueryRow(r.Context(), `
		INSERT INTO oauth_clients (client_id, meta, secrets, owner_id, created_at, modified_at)
		VALUES ($1, $2::jsonb, $3::jsonb, $4, NOW(), NOW())
		RETURNING id, created_at`,
		clientID, string(metaJSON), string(secrets), ownerID).Scan(&createdID, &createdAt)
	if err != nil {
		if h.Log != nil {
			h.Log.Error("oauth: admin client create failed", "error", err)
		}
		writeErrorOnly(w, http.StatusInternalServerError, "Failed to create OAuth client")
		return
	}

	if h.Audit != nil {
		h.Audit.MustLog(r.Context(), audit.EventAuthClientRegistered, user.ID, map[string]any{
			"client_id":        clientID,
			"client_name":      clientName,
			"redirect_uris":    redirectURIs,
			"grant_types":      grantTypes,
			"owner_id":         ownerID,
			"created_by_admin": true,
			"has_owner":        ownerID != nil,
		})
	}

	response := map[string]any{
		"id":                       createdID,
		"client_id":                clientID,
		"client_secret":            clientSecret,
		"client_secret_expires_at": 0,
	}
	for k, v := range metadata {
		response[k] = v
	}
	response["created_at"] = httpx.ISOString(createdAt)
	httpx.JSON(w, http.StatusCreated, response)
}

// adminUpdateClient implements PUT /api/admin/oauth/clients/:id.
func (h *Handler) adminUpdateClient(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireAdmin(w, r)
	if !ok {
		return
	}
	id := httpx.PathParam(r, "id")
	body, err := httpx.DecodeMap(r)
	if err != nil {
		httpx.WriteError(w, httpx.Validation("Invalid JSON body"))
		return
	}
	clientName, ok := requireString(w, body, "client_name")
	if !ok {
		return
	}
	redirectURIs, ok := requireStringArray(w, body, "redirect_uris")
	if !ok {
		return
	}

	var (
		existingID string
		metaRaw    []byte
		ownerID    *string
	)
	if err := h.DB.QueryRow(r.Context(),
		`SELECT id, meta, owner_id FROM oauth_clients WHERE id = $1`, id).
		Scan(&existingID, &metaRaw, &ownerID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeErrorOnly(w, http.StatusNotFound, "Client not found")
			return
		}
		writeErrorOnly(w, http.StatusInternalServerError, "Failed to update OAuth client")
		return
	}
	existingMeta := decodeMeta(metaRaw)

	updated := map[string]any{}
	for k, v := range existingMeta {
		updated[k] = v
	}
	updated["client_name"] = clientName
	updated["redirect_uris"] = redirectURIs
	if value, present, ok := optionalString(w, body, "token_endpoint_auth_method"); !ok {
		return
	} else if present && value != "" {
		updated["token_endpoint_auth_method"] = value
	} else if existing, ok := existingMeta["token_endpoint_auth_method"].(string); ok && existing != "" {
		updated["token_endpoint_auth_method"] = existing
	} else {
		updated["token_endpoint_auth_method"] = "client_secret_post"
	}
	for _, key := range []string{"client_uri", "logo_uri", "scope", "tos_uri", "policy_uri", "software_id", "software_version"} {
		value, present, ok := optionalString(w, body, key)
		if !ok {
			return
		}
		if !present {
			continue
		}
		if value != "" {
			updated[key] = value
		} else {
			delete(updated, key)
		}
	}
	if contacts, valid := optionalStringArray(w, body, "contacts"); !valid {
		return
	} else if _, present := body["contacts"]; present {
		if len(contacts) > 0 {
			updated["contacts"] = contacts
		} else {
			delete(updated, "contacts")
		}
	}
	for key, value := range updated {
		if value == nil {
			delete(updated, key)
		}
	}

	var (
		updatedClientID string
		createdAt       time.Time
		modifiedAt      time.Time
	)
	updatedJSON, _ := json.Marshal(updated)
	if err := h.DB.QueryRow(r.Context(), `
		UPDATE oauth_clients
		SET meta = $2::jsonb, modified_at = NOW()
		WHERE id = $1
		RETURNING client_id, created_at, modified_at`,
		id, string(updatedJSON)).Scan(&updatedClientID, &createdAt, &modifiedAt); err != nil {
		writeErrorOnly(w, http.StatusInternalServerError, "Failed to update OAuth client")
		return
	}

	if h.Audit != nil {
		h.Audit.MustLog(r.Context(), audit.EventAuthClientUpdated, user.ID, map[string]any{
			"client_internal_id": id,
			"client_id":          updatedClientID,
			"client_name":        clientName,
			"redirect_uris":      redirectURIs,
			"updated_by_admin":   true,
			"changes": map[string]any{
				"name":          !jsEqual(clientName, existingMeta["client_name"]),
				"redirect_uris": !jsEqualSlice(redirectURIs, existingMeta["redirect_uris"]),
				"client_uri":    !jsEqual(body["client_uri"], existingMeta["client_uri"]),
				"logo_uri":      !jsEqual(body["logo_uri"], existingMeta["logo_uri"]),
			},
		})
	}

	response := map[string]any{
		"id":        existingID,
		"client_id": updatedClientID,
	}
	for k, v := range updated {
		response[k] = v
	}
	response["created_at"] = httpx.ISOString(createdAt)
	response["modified_at"] = httpx.ISOString(modifiedAt)
	httpx.JSON(w, http.StatusOK, response)
}

// adminDeleteClient implements DELETE /api/admin/oauth/clients/:id.
func (h *Handler) adminDeleteClient(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireAdmin(w, r)
	if !ok {
		return
	}
	id := httpx.PathParam(r, "id")
	var (
		internalID string
		clientID   string
		meta       map[string]any
	)
	err := h.DB.Transaction(r.Context(), func(tx pgx.Tx) error {
		var metaRaw []byte
		if err := tx.QueryRow(r.Context(),
			`SELECT id, client_id, meta FROM oauth_clients WHERE id = $1`, id).
			Scan(&internalID, &clientID, &metaRaw); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return errClientNotFound
			}
			return err
		}
		meta = decodeMeta(metaRaw)
		if _, err := tx.Exec(r.Context(),
			`UPDATE oauth_tokens SET revoked_at = NOW() WHERE client_id = $1 AND revoked_at IS NULL`, internalID); err != nil {
			return err
		}
		if _, err := tx.Exec(r.Context(),
			`DELETE FROM oauth_authorizations WHERE client_id = $1`, internalID); err != nil {
			return err
		}
		if _, err := tx.Exec(r.Context(),
			`DELETE FROM oauth_codes WHERE client_id = $1`, internalID); err != nil {
			return err
		}
		tag, err := tx.Exec(r.Context(), `DELETE FROM oauth_clients WHERE id = $1`, internalID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return errClientNotFound
		}
		return nil
	})
	if errors.Is(err, errClientNotFound) {
		writeErrorOnly(w, http.StatusNotFound, "Client not found")
		return
	}
	if err != nil {
		if h.Log != nil {
			h.Log.Error("oauth: admin client delete failed", "error", err)
		}
		writeErrorOnly(w, http.StatusInternalServerError, "Failed to delete OAuth client")
		return
	}
	if h.Audit != nil {
		details := map[string]any{
			"client_internal_id": internalID,
			"client_id":          clientID,
			"client_name":        metaStringOr(meta, "client_name", "Unknown Client"),
			"method":             r.Method,
			"ip":                 httpx.ClientIP(r),
		}
		if ua := r.Header.Get("User-Agent"); ua != "" {
			details["user_agent"] = ua
		}
		h.Audit.MustLog(r.Context(), audit.EventAuthClientDeleted, user.ID, details)
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"success": true})
}

// --- small helpers ------------------------------------------------------

func requireString(w http.ResponseWriter, body map[string]any, key string) (string, bool) {
	raw, ok := body[key]
	if !ok {
		httpx.WriteError(w, httpx.Validation(fmt.Sprintf("body must have required property '%s'", key)))
		return "", false
	}
	value, ok := raw.(string)
	if !ok {
		httpx.WriteError(w, httpx.Validation(fmt.Sprintf("body/%s must be string", key)))
		return "", false
	}
	return value, true
}

func requireStringArray(w http.ResponseWriter, body map[string]any, key string) ([]string, bool) {
	raw, ok := body[key]
	if !ok {
		httpx.WriteError(w, httpx.Validation(fmt.Sprintf("body must have required property '%s'", key)))
		return nil, false
	}
	arr, ok := raw.([]any)
	if !ok {
		httpx.WriteError(w, httpx.Validation(fmt.Sprintf("body/%s must be array", key)))
		return nil, false
	}
	out := make([]string, 0, len(arr))
	for i, item := range arr {
		s, ok := item.(string)
		if !ok {
			httpx.WriteError(w, httpx.Validation(fmt.Sprintf("body/%s/%d must be string", key, i)))
			return nil, false
		}
		out = append(out, s)
	}
	return out, true
}

// optionalString reads an optional string body field. The second return value
// reports presence; the third reports validity (a Fastify validation error is
// written when the value is not a string).
func optionalString(w http.ResponseWriter, body map[string]any, key string) (string, bool, bool) {
	raw, present := body[key]
	if !present || raw == nil {
		return "", present, true
	}
	value, ok := raw.(string)
	if !ok {
		httpx.WriteError(w, httpx.Validation(fmt.Sprintf("body/%s must be string", key)))
		return "", true, false
	}
	return value, true, true
}

func optionalStringArray(w http.ResponseWriter, body map[string]any, key string) ([]string, bool) {
	raw, present := body[key]
	if !present {
		return nil, true
	}
	arr, ok := raw.([]any)
	if !ok {
		httpx.WriteError(w, httpx.Validation(fmt.Sprintf("body/%s must be array", key)))
		return nil, false
	}
	out := make([]string, 0, len(arr))
	for i, item := range arr {
		s, ok := item.(string)
		if !ok {
			httpx.WriteError(w, httpx.Validation(fmt.Sprintf("body/%s/%d must be string", key, i)))
			return nil, false
		}
		out = append(out, s)
	}
	return out, true
}

func decodeMeta(raw []byte) map[string]any {
	meta := map[string]any{}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &meta)
	}
	if meta == nil {
		meta = map[string]any{}
	}
	return meta
}

func metaStringOr(meta map[string]any, key, fallback string) string {
	if v, ok := meta[key].(string); ok && v != "" {
		return v
	}
	return fallback
}

func deref(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}

func jsEqual(a, b any) bool {
	return fmt.Sprint(a) == fmt.Sprint(b)
}

func jsEqualSlice(a []string, b any) bool {
	arr, ok := b.([]any)
	if !ok {
		return false
	}
	if len(arr) != len(a) {
		return false
	}
	for i, item := range arr {
		s, _ := item.(string)
		if s != a[i] {
			return false
		}
	}
	return true
}
