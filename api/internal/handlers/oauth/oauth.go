// Package oauth implements the /api/oauth/* and /api/admin/oauth/* routes and
// the outbound OAuth flows.
package oauth

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"mcp-relay/api/internal/audit"
	"mcp-relay/api/internal/auth"
	"mcp-relay/api/internal/config"
	"mcp-relay/api/internal/database"
	"mcp-relay/api/internal/httpx"
	"mcp-relay/api/internal/oauthdiscovery"
	"mcp-relay/api/internal/oauthserver"
	"mcp-relay/api/internal/oidc"
	"mcp-relay/api/internal/rbac"
	"mcp-relay/api/internal/session"
)

// Handler serves OAuth routes.
type Handler struct {
	DB     *database.DB
	Config *config.Config
	Auth   *auth.Service
	RBAC   *rbac.Service
	Audit  *audit.Service
	OIDC   *oidc.Client
	Log    *slog.Logger

	// Engine is optional; when nil Register builds one from DB/Config/Log.
	Engine *oauthserver.Service
	// Discovery is optional; tests can inject a stub. When nil the handler
	// builds one with SSRF protection.
	Discovery *oauthdiscovery.Discoverer
}

// Register mounts every OAuth route. Paths are absolute (the original server
// registers this handler under the /api prefix).
func (h *Handler) Register(r chi.Router) {
	if h.Engine == nil {
		engine, err := oauthserver.New(h.DB, h.Config, h.Log)
		if err != nil {
			// Mirrors the Node module-load failure for a missing signing secret
			// in production.
			panic("oauth handlers: " + err.Error())
		}
		h.Engine = engine
	}

	authed := func(fn http.HandlerFunc) http.HandlerFunc {
		if h.Auth == nil {
			return fn
		}
		next := h.Auth.Authenticate(fn)
		return func(w http.ResponseWriter, req *http.Request) { next.ServeHTTP(w, req) }
	}

	// Outbound/test flows.
	r.Get("/api/oauth/test/authorize", authed(h.testAuthorize))
	r.Get("/api/oauth/test/status", authed(h.testStatus))
	r.Get("/api/oauth/login/{serverId}", authed(h.loginServer))
	r.Get("/api/oauth/login/installation/{installationId}", authed(h.loginInstallation))
	r.Get("/api/oauth/callback", authed(h.callback))
	r.Post("/api/oauth/revoke/installation/{installationId}", authed(h.revokeInstallationToken))
	r.Get("/api/oauth/status/installation/{installationId}", authed(h.installationTokenStatus))
	r.Post("/api/oauth/discover", authed(h.discoverOAuth))

	// Public authorization-server endpoints.
	r.Post("/api/oauth/register", h.register)
	r.Get("/api/oauth/authorize", h.authorizeGet)
	r.Post("/api/oauth/authorize", h.authorizePost)
	r.Post("/api/oauth/token", h.token)
	r.Post("/api/oauth/revoke", h.revoke)
	r.Get("/api/oauth/consent-data", h.consentData)

	// User-facing client management.
	r.Get("/api/oauth/clients", authed(h.listClients))
	r.Delete("/api/oauth/clients/revoke", authed(h.revokeClientAuthorization))

	// Admin client management.
	r.Get("/api/admin/oauth/clients", authed(h.adminListClients))
	r.Post("/api/admin/oauth/clients", authed(h.adminCreateClient))
	r.Get("/api/admin/oauth/clients/{id}", authed(h.adminGetClient))
	r.Put("/api/admin/oauth/clients/{id}", authed(h.adminUpdateClient))
	r.Delete("/api/admin/oauth/clients/{id}", authed(h.adminDeleteClient))
	r.Post("/api/admin/oauth/clients/{id}/software-statement", authed(h.adminSoftwareStatementForClient))
	r.Post("/api/admin/oauth/software-statement", authed(h.adminSoftwareStatement))
}

// --- shared helpers -----------------------------------------------------

type errorBody struct {
	Error            string `json:"error"`
	ErrorDescription string `json:"error_description,omitempty"`
}

func writeErrorBody(w http.ResponseWriter, status int, name, description string) {
	httpx.JSON(w, status, errorBody{Error: name, ErrorDescription: description})
}

func writeErrorOnly(w http.ResponseWriter, status int, message string) {
	httpx.JSON(w, status, map[string]any{"error": message})
}

// sessionUser returns the session user, falling back to an auth context user
// exactly like getAuthenticatedUser().
func (h *Handler) sessionUser(r *http.Request) *auth.User {
	if sess := session.From(r.Context()); sess != nil {
		if raw := sess.User(); raw != nil {
			return auth.SessionUser(raw)
		}
	}
	return auth.UserFrom(r.Context())
}

// requireAdmin enforces the e-mail-domain admin gate (configurable via
// ADMIN_EMAIL_DOMAIN, defaulting to example.com).
func (h *Handler) requireAdmin(w http.ResponseWriter, r *http.Request) (*auth.User, bool) {
	user := auth.UserFrom(r.Context())
	if user == nil {
		httpx.WriteError(w, httpx.Unauthorized("Unauthorized"))
		return nil, false
	}
	domain := h.Engine.AdminEmailDomain
	if domain == "" {
		domain = oauthserver.AdminDomain()
	}
	if !strings.HasSuffix(strings.ToLower(user.Email), "@"+domain) {
		httpx.JSON(w, http.StatusForbidden, map[string]any{"error": "Admin access required"})
		return nil, false
	}
	return user, true
}

// parseFormBody reads an application/x-www-form-urlencoded body.
func parseFormBody(r *http.Request) (map[string]string, error) {
	out := map[string]string{}
	if r.Body == nil {
		return out, nil
	}
	defer r.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(r.Body, httpx.MaxJSONBodyBytes))
	if err != nil {
		return nil, err
	}
	values, err := url.ParseQuery(string(raw))
	if err != nil {
		return nil, err
	}
	for k, v := range values {
		if len(v) > 0 {
			out[k] = v[len(v)-1]
		}
	}
	return out, nil
}

// parseJSONStringMap decodes a JSON object into a string map (used for the
// revoke endpoint when a JSON body is posted).
func parseJSONStringMap(r *http.Request) (map[string]string, error) {
	raw, err := httpx.DecodeMap(r)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for k, v := range raw {
		if s, ok := v.(string); ok {
			out[k] = s
		}
	}
	return out, nil
}

// parseMultipartFields collects all non-file fields (last value wins).
func parseMultipartFields(r *http.Request) (map[string]string, error) {
	contentType := strings.ToLower(r.Header.Get("Content-Type"))
	if !strings.HasPrefix(contentType, "multipart/form-data") {
		return nil, errNotMultipart
	}
	reader, err := r.MultipartReader()
	if err != nil {
		return nil, err
	}
	fields := map[string]string{}
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		name := part.FormName()
		if name != "" && part.FileName() == "" {
			value, readErr := io.ReadAll(io.LimitReader(part, httpx.MaxJSONBodyBytes))
			if readErr != nil {
				_ = part.Close()
				return nil, readErr
			}
			fields[name] = string(value)
		}
		_ = part.Close()
	}
	return fields, nil
}

var errNotMultipart = errors.New("not multipart")

// queryPresent reports whether a query parameter was supplied (as opposed to
// being absent), which matters for the Node.js `undefined` interpolation quirks.
func queryPresent(r *http.Request, name string) bool {
	_, ok := r.URL.Query()[name]
	return ok
}

func queryValue(r *http.Request, name string) string { return r.URL.Query().Get(name) }

// rawQueryValue returns "undefined" when the parameter is absent, matching
// JavaScript template interpolation of an undefined value.
func rawQueryValue(r *http.Request, name string) string {
	if !queryPresent(r, name) {
		return "undefined"
	}
	return queryValue(r, name)
}

// jsTruthy mirrors JavaScript truthiness for the values we read from JSON.
func jsTruthy(v any) bool {
	switch t := v.(type) {
	case nil:
		return false
	case bool:
		return t
	case string:
		return t != ""
	case float64:
		return t != 0
	case map[string]any:
		return true
	case []any:
		return true
	}
	return true
}

func stringValue(m map[string]any, key string) (string, bool) {
	v, ok := m[key]
	if !ok || v == nil {
		return "", false
	}
	s, ok := v.(string)
	return s, ok
}

func stringSliceValue(m map[string]any, key string) ([]string, bool) {
	raw, ok := m[key]
	if !ok || raw == nil {
		return nil, false
	}
	arr, ok := raw.([]any)
	if !ok {
		return nil, false
	}
	out := make([]string, 0, len(arr))
	for _, item := range arr {
		s, ok := item.(string)
		if !ok {
			return nil, false
		}
		out = append(out, s)
	}
	return out, true
}

// metaStringPtr returns a pointer to a metadata string, or nil when absent.
func metaStringPtr(meta map[string]any, key string) *string {
	if s, ok := stringValue(meta, key); ok {
		return &s
	}
	return nil
}

// metaStringSlice returns a metadata string array (empty when absent).
func metaStringSlice(meta map[string]any, key string) []string {
	if v, ok := stringSliceValue(meta, key); ok {
		return v
	}
	return []string{}
}

// pagination-free integer helper.
func parseIntString(v any) int {
	switch t := v.(type) {
	case float64:
		return int(t)
	case int64:
		return int(t)
	case int:
		return t
	case string:
		n, _ := strconv.Atoi(t)
		return n
	}
	return 0
}
