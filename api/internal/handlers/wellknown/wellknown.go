// Package wellknown serves the OAuth/OIDC discovery documents (/.well-known/*).
package wellknown

import (
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"

	"mcp-relay/api/internal/config"
	"mcp-relay/api/internal/database"
	"mcp-relay/api/internal/httpx"
)

// Handler serves discovery routes.
type Handler struct {
	DB     *database.DB
	Config *config.Config
	Log    *slog.Logger
}

// Register mounts the discovery routes. Paths are absolute, matching the
// original server which registers well-known routes without a prefix.
func (h *Handler) Register(r chi.Router) {
	r.Get("/.well-known/oauth-authorization-server", h.authorizationServer)
	r.Get("/.well-known/oauth-protected-resource", h.protectedResource)
	r.Get("/profiles/{profileId}/.well-known/oauth-protected-resource", h.profileProtectedResource)
	r.Get("/api/profiles/{profileId}/.well-known/oauth-protected-resource", h.profileProtectedResource)
	r.Get("/.well-known/oauth-protected-resource/api/profiles/{profileId}/mcp", h.protectedResourceShim)
	r.Get("/.well-known/openid-configuration", h.openIDConfiguration)
}

type authorizationServerMetadata struct {
	Issuer                            string   `json:"issuer"`
	AuthorizationEndpoint             string   `json:"authorization_endpoint"`
	TokenEndpoint                     string   `json:"token_endpoint"`
	RevocationEndpoint                string   `json:"revocation_endpoint"`
	RegistrationEndpoint              string   `json:"registration_endpoint"`
	ResponseTypesSupported            []string `json:"response_types_supported"`
	GrantTypesSupported               []string `json:"grant_types_supported"`
	CodeChallengeMethodsSupported     []string `json:"code_challenge_methods_supported"`
	TokenEndpointAuthMethodsSupported []string `json:"token_endpoint_auth_methods_supported"`
	ResourceIndicatorsSupported       bool     `json:"resource_indicators_supported"`
	ScopesSupported                   []string `json:"scopes_supported"`
}

func (h *Handler) authorizationServer(w http.ResponseWriter, r *http.Request) {
	base := h.Config.CORSOrigin
	httpx.JSON(w, http.StatusOK, authorizationServerMetadata{
		Issuer:                            base,
		AuthorizationEndpoint:             base + "/api/oauth/authorize",
		TokenEndpoint:                     base + "/api/oauth/token",
		RevocationEndpoint:                base + "/api/oauth/revoke",
		RegistrationEndpoint:              base + "/api/oauth/register",
		ResponseTypesSupported:            []string{"code"},
		GrantTypesSupported:               []string{"authorization_code", "refresh_token"},
		CodeChallengeMethodsSupported:     []string{"S256"},
		TokenEndpointAuthMethodsSupported: []string{"client_secret_post", "client_secret_basic", "none"},
		ResourceIndicatorsSupported:       true,
		ScopesSupported:                   []string{},
	})
}

type resourceServerInfo struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Version     string `json:"version"`
}

type profileResourceServerInfo struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	ProfileID   string `json:"profile_id"`
	ProfileName string `json:"profile_name"`
	IsPublic    any    `json:"is_public"`
}

type protectedResourceMetadata struct {
	Resource               string   `json:"resource"`
	AuthorizationServers   []string `json:"authorization_servers"`
	BearerMethodsSupported []string `json:"bearer_methods_supported"`
	ScopesSupported        []string `json:"scopes_supported"`
	ResourceDocumentation  string   `json:"resource_documentation"`
	ResourceServer         any      `json:"resource_server"`
}

func (h *Handler) protectedResource(w http.ResponseWriter, r *http.Request) {
	base := h.Config.CORSOrigin
	httpx.JSON(w, http.StatusOK, protectedResourceMetadata{
		Resource:               base + "/api/profiles/{profile_id}/mcp",
		AuthorizationServers:   []string{base},
		BearerMethodsSupported: []string{"header"},
		ScopesSupported:        []string{},
		ResourceDocumentation:  base + "/docs/oauth/profiles",
		ResourceServer: resourceServerInfo{
			Name:        "MCP Relay Server",
			Description: "MCP server with OAuth 2.1 authorization using profile-based resources",
			Version:     "1.0.0",
		},
	})
}

func (h *Handler) profileProtectedResource(w http.ResponseWriter, r *http.Request) {
	profileID := httpx.PathParam(r, "profileId")
	if h.DB == nil {
		httpx.JSON(w, http.StatusInternalServerError, map[string]any{
			"error":             "server_error",
			"error_description": "Unable to retrieve profile metadata",
		})
		return
	}
	var (
		id       string
		name     string
		isPublic *bool
	)
	err := h.DB.QueryRow(r.Context(), `SELECT id, name, is_public FROM profiles WHERE id = $1`, profileID).
		Scan(&id, &name, &isPublic)
	if err != nil {
		if database.IsNoRows(err) {
			httpx.JSON(w, http.StatusNotFound, map[string]any{
				"error":             "profile_not_found",
				"error_description": "The requested profile does not exist",
			})
			return
		}
		if h.Log != nil {
			h.Log.Error("well-known: profile metadata lookup failed", "error", err)
		}
		httpx.JSON(w, http.StatusInternalServerError, map[string]any{
			"error":             "server_error",
			"error_description": "Unable to retrieve profile metadata",
		})
		return
	}
	base := h.Config.CORSOrigin
	var public any
	if isPublic != nil {
		public = *isPublic
	}
	httpx.JSON(w, http.StatusOK, protectedResourceMetadata{
		Resource:               base + "/api/profiles/" + id + "/mcp",
		AuthorizationServers:   []string{base},
		BearerMethodsSupported: []string{"header"},
		ScopesSupported:        []string{},
		ResourceDocumentation:  base + "/docs/oauth/profiles",
		ResourceServer: profileResourceServerInfo{
			Name:        "Profile: " + name,
			Description: `MCP server for profile "` + name + `"`,
			ProfileID:   id,
			ProfileName: name,
			IsPublic:    public,
		},
	})
}

func (h *Handler) protectedResourceShim(w http.ResponseWriter, r *http.Request) {
	profileID := httpx.PathParam(r, "profileId")
	w.Header().Set("Location", "/api/profiles/"+profileID+"/.well-known/oauth-protected-resource")
	w.WriteHeader(http.StatusMovedPermanently)
}

type openIDConfiguration struct {
	Issuer                            string   `json:"issuer"`
	AuthorizationEndpoint             string   `json:"authorization_endpoint"`
	TokenEndpoint                     string   `json:"token_endpoint"`
	RevocationEndpoint                string   `json:"revocation_endpoint"`
	RegistrationEndpoint              string   `json:"registration_endpoint"`
	ResponseTypesSupported            []string `json:"response_types_supported"`
	SubjectTypesSupported             []string `json:"subject_types_supported"`
	IDTokenSigningAlgValuesSupported  []string `json:"id_token_signing_alg_values_supported"`
	ScopesSupported                   []string `json:"scopes_supported"`
	TokenEndpointAuthMethodsSupported []string `json:"token_endpoint_auth_methods_supported"`
	CodeChallengeMethodsSupported     []string `json:"code_challenge_methods_supported"`
	ResourceIndicatorsSupported       bool     `json:"resource_indicators_supported"`
}

func (h *Handler) openIDConfiguration(w http.ResponseWriter, r *http.Request) {
	base := h.Config.CORSOrigin
	httpx.JSON(w, http.StatusOK, openIDConfiguration{
		Issuer:                            base,
		AuthorizationEndpoint:             base + "/api/oauth/authorize",
		TokenEndpoint:                     base + "/api/oauth/token",
		RevocationEndpoint:                base + "/api/oauth/revoke",
		RegistrationEndpoint:              base + "/api/oauth/register",
		ResponseTypesSupported:            []string{"code"},
		SubjectTypesSupported:             []string{"public"},
		IDTokenSigningAlgValuesSupported:  []string{},
		ScopesSupported:                   []string{"openid"},
		TokenEndpointAuthMethodsSupported: []string{"client_secret_post", "client_secret_basic", "none"},
		CodeChallengeMethodsSupported:     []string{"S256"},
		ResourceIndicatorsSupported:       true,
	})
}
