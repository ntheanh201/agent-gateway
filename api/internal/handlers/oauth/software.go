package oauth

import (
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5"

	"mcp-relay/api/internal/httpx"
	"mcp-relay/api/internal/oauthserver"
)

// adminSoftwareStatementForClient implements
// POST /api/admin/oauth/clients/:id/software-statement.
func (h *Handler) adminSoftwareStatementForClient(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	id := httpx.PathParam(r, "id")
	var (
		clientID string
		metaRaw  []byte
	)
	if err := h.DB.QueryRow(r.Context(),
		`SELECT client_id, meta FROM oauth_clients WHERE id = $1`, id).
		Scan(&clientID, &metaRaw); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeErrorOnly(w, http.StatusNotFound, "Client not found")
			return
		}
		writeErrorOnly(w, http.StatusInternalServerError, "Failed to generate software statement")
		return
	}
	meta := decodeMeta(metaRaw)

	softwareID := oauthserver.RandomUUID()
	if v, ok := meta["software_id"].(string); ok && v != "" {
		softwareID = v
	}
	clientName, _ := meta["client_name"].(string)
	if clientName == "" {
		clientName = "MCP Client"
	}
	claims := oauthserver.NewSoftwareStatement(
		h.Config.CORSOrigin, softwareID, clientName, metaStringSlice(meta, "redirect_uris"))
	if v, ok := meta["grant_types"].([]any); ok && len(v) > 0 {
		if list, ok := stringSliceValue(meta, "grant_types"); ok {
			claims.GrantTypes = list
		}
	}
	if list, ok := stringSliceValue(meta, "response_types"); ok {
		claims.ResponseTypes = list
	}
	if v, ok := meta["token_endpoint_auth_method"].(string); ok && v != "" {
		claims.TokenEndpointAuthMethod = v
	}
	claims.ClientURI = metaStringPtr(meta, "client_uri")
	claims.LogoURI = metaStringPtr(meta, "logo_uri")
	claims.Scope = metaStringPtr(meta, "scope")
	if contacts, ok := stringSliceValue(meta, "contacts"); ok {
		claims.Contacts = contacts
	}
	claims.TosURI = metaStringPtr(meta, "tos_uri")
	claims.PolicyURI = metaStringPtr(meta, "policy_uri")
	claims.SoftwareVersion = metaStringPtr(meta, "software_version")

	jwt, metadata, err := h.Engine.GenerateSoftwareStatement(claims)
	if err != nil {
		writeErrorOnly(w, http.StatusInternalServerError, "Failed to generate software statement")
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{
		"software_statement": jwt,
		"software_id":        softwareID,
		"metadata":           metadata,
	})
}

// adminSoftwareStatement implements POST /api/admin/oauth/software-statement.
func (h *Handler) adminSoftwareStatement(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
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
	contacts, valid := optionalStringArray(w, body, "contacts")
	if !valid {
		return
	}

	softwareID := oauthserver.RandomUUID()
	claims := oauthserver.NewSoftwareStatement(h.Config.CORSOrigin, softwareID, clientName, redirectURIs)
	if v, ok := body["client_uri"].(string); ok && v != "" {
		claims.ClientURI = &v
	}
	if v, ok := body["logo_uri"].(string); ok && v != "" {
		claims.LogoURI = &v
	}
	if v, ok := body["scope"].(string); ok && v != "" {
		claims.Scope = &v
	}
	if len(contacts) > 0 {
		claims.Contacts = contacts
	}

	jwt, metadata, err := h.Engine.GenerateSoftwareStatement(claims)
	if err != nil {
		writeErrorOnly(w, http.StatusInternalServerError, "Failed to generate software statement")
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{
		"software_statement": jwt,
		"software_id":        softwareID,
		"metadata":           metadata,
	})
}
