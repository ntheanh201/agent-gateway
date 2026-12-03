package oauth

import (
	"net/http"
	"net/url"

	"mcp-relay/api/internal/database"
	"mcp-relay/api/internal/httpx"
	"mcp-relay/api/internal/oauthserver"
)

// redirect writes a bare 302/301 response (no body, no content type), matching
// Fastify's reply.redirect.
func redirect(w http.ResponseWriter, status int, location string) {
	w.Header().Set("Location", location)
	w.WriteHeader(status)
}

// authorizeGet implements GET /api/oauth/authorize.
func (h *Handler) authorizeGet(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	responseType := q.Get("response_type")
	clientID := q.Get("client_id")
	redirectURI, hasRedirect := q["redirect_uri"]
	redirectValue := ""
	if hasRedirect && len(redirectURI) > 0 {
		redirectValue = redirectURI[0]
	}
	state := q.Get("state")
	resource := q.Get("resource")
	codeChallenge := q.Get("code_challenge")

	base := redirectValue
	if base == "" {
		base = "/"
	}

	if responseType != "code" {
		redirect(w, http.StatusFound, base+
			"?error=unsupported_response_type&error_description=Only+code+response+type+supported&state="+state)
		return
	}
	if clientID == "" {
		redirect(w, http.StatusFound, base+
			"?error=invalid_request&error_description=Missing+required+parameters&state="+state)
		return
	}

	profileID := ""
	if resource != "" {
		id, parsed, matched := oauthserver.ProfileIDFromResource(resource)
		if !parsed {
			redirect(w, http.StatusFound, base+
				"?error=invalid_resource&error_description=Invalid+resource+URI&state="+state)
			return
		}
		if !matched {
			redirect(w, http.StatusFound, base+
				"?error=invalid_resource&error_description=Resource+must+be+profile+MCP+endpoint&state="+state)
			return
		}
		profileID = id
	}

	if codeChallenge == "" {
		redirect(w, http.StatusFound, base+
			"?error=invalid_request&error_description=PKCE+required&state="+state)
		return
	}

	record, err := h.Engine.GetClientRecordByClientID(r.Context(), clientID)
	if err != nil {
		if redirectValue != "" {
			redirect(w, http.StatusFound, redirectValue+"?error=server_error&state="+state)
			return
		}
		writeErrorOnly(w, http.StatusInternalServerError, "server_error")
		return
	}
	if record == nil {
		redirect(w, http.StatusFound, base+
			"?error=invalid_client&error_description=Unknown+client&state="+state)
		return
	}

	var (
		profileOwner string
		profileName  string
	)
	if profileID != "" {
		var description *string
		err := h.DB.QueryRow(r.Context(),
			`SELECT id, name, description, user_id FROM profiles WHERE id = $1`, profileID).
			Scan(&profileID, &profileName, &description, &profileOwner)
		if err != nil {
			if database.IsNoRows(err) {
				// Deliberate parity with the raw `undefined?` interpolation.
				redirect(w, http.StatusFound, rawQueryValue(r, "redirect_uri")+
					"?error=invalid_resource&error_description=Profile+not+found&state="+state)
				return
			}
			if redirectValue != "" {
				redirect(w, http.StatusFound, redirectValue+"?error=server_error&state="+state)
				return
			}
			writeErrorOnly(w, http.StatusInternalServerError, "server_error")
			return
		}
	}

	registered := metaStringSlice(record.Meta, "redirect_uris")
	normalized := oauthserver.NormalizeRedirectURI(redirectValue)
	valid := false
	for _, candidate := range registered {
		if oauthserver.NormalizeRedirectURI(candidate) == normalized {
			valid = true
			break
		}
	}
	if !valid {
		writeErrorBody(w, http.StatusBadRequest, "invalid_redirect_uri",
			"Redirect URI not registered for this client")
		return
	}

	user := h.sessionUser(r)
	if user == nil {
		redirect(w, http.StatusFound,
			"/api/auth/login?return_to="+oauthserver.EncodeURIComponent(r.URL.RequestURI()))
		return
	}
	if profileID != "" && profileOwner != user.ID {
		redirect(w, http.StatusFound, redirectValue+
			"?error=access_denied&error_description=Profile+access+denied&state="+state)
		return
	}

	redirect(w, http.StatusFound, consentURL(h.Config.CORSOrigin, r.URL.RawQuery))
}

// consentURL mirrors new URL("/oauth/authorize", base) with the request's raw
// query string applied.
func consentURL(base, rawQuery string) string {
	u, err := url.Parse(base)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return base + "/oauth/authorize?" + rawQuery
	}
	u.Path = "/oauth/authorize"
	u.RawPath = ""
	u.RawQuery = rawQuery
	u.Fragment = ""
	return u.String()
}

// rawField returns the field value or "undefined" when absent, matching
// JavaScript template interpolation.
func rawField(body map[string]string, key string) string {
	if v, ok := body[key]; ok {
		return v
	}
	return "undefined"
}

// authorizePost implements POST /api/oauth/authorize (consent submission).
func (h *Handler) authorizePost(w http.ResponseWriter, r *http.Request) {
	body, err := parseMultipartFields(r)
	if err != nil {
		// Non-multipart bodies are rejected by @fastify/multipart and answered
		// with the catch-all URL.
		httpx.JSON(w, http.StatusOK, map[string]any{"url": "/?error=server_error&state="})
		return
	}

	state := body["state"]
	if body["action"] == "deny" {
		httpx.JSON(w, http.StatusOK, map[string]any{
			"url": rawField(body, "redirect_uri") + "?error=access_denied&state=" + state,
		})
		return
	}
	if body["action"] != "approve" {
		httpx.JSON(w, http.StatusOK, map[string]any{
			"url": rawField(body, "redirect_uri") + "?error=invalid_request&state=" + state,
		})
		return
	}

	user := h.sessionUser(r)
	if user == nil {
		redirect(w, http.StatusFound,
			"/api/auth/login?return_to="+oauthserver.EncodeURIComponent(r.URL.RequestURI()))
		return
	}

	resource := body["resource"]
	if resource == "" && body["selected_profile_id"] != "" {
		selected := body["selected_profile_id"]
		if !oauthserver.IsProfileID(selected) {
			httpx.JSON(w, http.StatusOK, map[string]any{
				"url": rawField(body, "redirect_uri") +
					"?error=invalid_request&error_description=Invalid+profile+ID+format&state=" + state,
			})
			return
		}
		var (
			id   string
			name string
		)
		err := h.DB.QueryRow(r.Context(),
			`SELECT id, name FROM profiles WHERE id = $1 AND user_id = $2`, selected, user.ID).
			Scan(&id, &name)
		if err != nil {
			if !database.IsNoRows(err) && h.Log != nil {
				h.Log.Error("oauth: profile selection lookup failed", "error", err)
			}
			httpx.JSON(w, http.StatusOK, map[string]any{
				"url": rawField(body, "redirect_uri") +
					"?error=invalid_request&error_description=Profile+not+found+or+access+denied&state=" + state,
			})
			return
		}
		resource = h.Config.CORSOrigin + "/api/profiles/" + selected + "/mcp"
	}
	if resource == "" {
		httpx.JSON(w, http.StatusOK, map[string]any{
			"url": rawField(body, "redirect_uri") +
				"?error=invalid_request&error_description=Profile+selection+required&state=" + state,
		})
		return
	}

	clientID := body["client_id"]
	record, err := h.Engine.GetClientRecordByClientID(r.Context(), clientID)
	if err != nil {
		httpx.JSON(w, http.StatusOK, map[string]any{
			"url": rawField(body, "redirect_uri") + "?error=server_error&state=" + state,
		})
		return
	}
	if record == nil {
		httpx.JSON(w, http.StatusOK, map[string]any{
			"url": rawField(body, "redirect_uri") + "?error=invalid_client&state=" + state,
		})
		return
	}

	// Consent is recorded before the remaining validation (documented quirk).
	scope := body["scope"]
	if err := h.Engine.UpsertAuthorization(r.Context(), user.ID, record.ID, resource, scope); err != nil {
		if h.Log != nil {
			h.Log.Error("oauth: consent upsert failed", "error", err)
		}
		httpx.JSON(w, http.StatusOK, map[string]any{
			"url": rawField(body, "redirect_uri") + "?error=server_error&state=" + state,
		})
		return
	}

	if body["response_type"] == "" || body["client_id"] == "" || body["redirect_uri"] == "" {
		httpx.JSON(w, http.StatusOK, map[string]any{
			"url": rawField(body, "redirect_uri") +
				"?error=invalid_request&error_description=Missing+required+parameters&state=" + state,
		})
		return
	}
	if body["code_challenge"] == "" || body["code_challenge_method"] == "" {
		httpx.JSON(w, http.StatusOK, map[string]any{
			"url": body["redirect_uri"] +
				"?error=invalid_request&error_description=PKCE+required&state=" + state,
		})
		return
	}

	_, hasScope := body["scope"]
	location, oerr := h.Engine.CompleteAuthorization(r.Context(), oauthserver.ConsentRequest{
		User:     &oauthserver.User{ID: user.ID, Username: user.Username, Email: user.Email},
		Body:     body,
		Scope:    scope,
		HasScope: hasScope,
	})
	if oerr != nil {
		httpx.JSON(w, http.StatusOK, map[string]any{
			"url": body["redirect_uri"] + "?error=" + oerr.Name +
				"&error_description=" + oauthserver.EncodeURIComponent(oerr.Message) +
				"&state=" + state,
		})
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"url": location})
}
