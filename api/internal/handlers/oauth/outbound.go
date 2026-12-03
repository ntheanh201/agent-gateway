package oauth

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"mcp-relay/api/internal/audit"
	"mcp-relay/api/internal/auth"
	"mcp-relay/api/internal/database"
	"mcp-relay/api/internal/httpx"
	"mcp-relay/api/internal/oauthserver"
	"mcp-relay/api/internal/session"
)

func (h *Handler) authUser(w http.ResponseWriter, r *http.Request) (*auth.User, bool) {
	user := auth.UserFrom(r.Context())
	if user == nil {
		httpx.WriteError(w, httpx.Unauthorized("Unauthorized"))
		return nil, false
	}
	return user, true
}

func validateUUIDParam(w http.ResponseWriter, r *http.Request, name string) (string, bool) {
	value := httpx.PathParam(r, name)
	if !oauthserver.IsUUID(value) {
		httpx.WriteError(w, httpx.Validation(fmt.Sprintf(
			`params/%s must match pattern "^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$"`, name)))
		return "", false
	}
	return value, true
}

func stateMap(sess *session.Session) map[string]any {
	if sess == nil {
		return map[string]any{}
	}
	if v, ok := sess.Get("oauth_states").(map[string]any); ok && v != nil {
		return v
	}
	return map[string]any{}
}

func setStateMap(sess *session.Session, states map[string]any) {
	if sess != nil {
		sess.Set("oauth_states", states)
	}
}

func stateString(state map[string]any, key string) string {
	if v, ok := state[key].(string); ok {
		return v
	}
	return ""
}

func stateBool(state map[string]any, key string) bool {
	if v, ok := state[key].(bool); ok {
		return v
	}
	return false
}

func stateMapValue(state map[string]any, key string) map[string]any {
	if v, ok := state[key].(map[string]any); ok {
		return v
	}
	return nil
}

// testAuthorize implements GET /api/oauth/test/authorize.
func (h *Handler) testAuthorize(w http.ResponseWriter, r *http.Request) {
	user, ok := h.authUser(w, r)
	if !ok {
		return
	}
	serverConfig := queryValue(r, "server_config")
	if serverConfig == "" {
		writeErrorOnly(w, http.StatusBadRequest, "Missing server_config parameter")
		return
	}
	sess := session.From(r.Context())
	if sess != nil && sess.Get("testOAuthTokens") != nil {
		sess.Delete("testOAuthTokens")
	}

	testConfig := map[string]any{}
	if err := json.Unmarshal([]byte(serverConfig), &testConfig); err != nil {
		writeErrorOnly(w, http.StatusBadRequest, "Invalid server_config JSON")
		return
	}

	authorizationEndpoint, _ := testConfig["authorizationEndpoint"].(string)
	tokenEndpoint, _ := testConfig["tokenEndpoint"].(string)
	clientID, _ := testConfig["clientId"].(string)
	clientSecret, _ := testConfig["clientSecret"].(string)
	registrationURL, _ := testConfig["registrationUrl"].(string)
	scope, _ := testConfig["scope"].(string)
	endpoint, _ := testConfig["endpoint"].(string)
	serverID, _ := testConfig["serverId"].(string)
	isEditMode := jsTruthy(testConfig["isEditMode"])

	if authorizationEndpoint == "" || tokenEndpoint == "" {
		writeErrorOnly(w, http.StatusBadRequest, "Authorization and token endpoints are required")
		return
	}
	if clientID == "" && registrationURL == "" {
		writeErrorOnly(w, http.StatusBadRequest, "Either client ID or registration URL is required")
		return
	}

	if isEditMode && serverID != "" && clientSecret == "" {
		var authConfigRaw []byte
		if err := h.DB.QueryRow(r.Context(), `SELECT auth_config FROM mcp_servers WHERE id = $1`, serverID).
			Scan(&authConfigRaw); err == nil && len(authConfigRaw) > 0 {
			var authConfig map[string]any
			if err := json.Unmarshal(authConfigRaw, &authConfig); err == nil {
				decrypted := h.Engine.DecryptAuthConfig(authConfig)
				if v, ok := decrypted["clientSecret"].(string); ok {
					clientSecret = v
				}
			}
		}
	}

	if clientID == "" && registrationURL != "" {
		meta := oauthserver.DCRMetadata{
			AuthorizationEndpoint: authorizationEndpoint,
			TokenEndpoint:         tokenEndpoint,
			RegistrationEndpoint:  registrationURL,
		}
		if scope != "" {
			meta.ScopesSupported = strings.Split(scope, " ")
		}
		result, err := h.Engine.PerformDCR(r.Context(), meta, endpoint, serverID, "")
		if err != nil {
			if h.Log != nil {
				h.Log.Error("oauth: test flow DCR failed", "error", err)
			}
			writeErrorOnly(w, http.StatusInternalServerError, "Dynamic client registration failed for test")
			return
		}
		clientID = result.ClientID
		clientSecret = result.ClientSecret
		h.auditDCR(r, user.ID, result, endpoint, serverID, "", meta.RegistrationEndpoint)
	}

	if clientID == "" {
		writeErrorOnly(w, http.StatusBadRequest, "No client credentials available for test")
		return
	}

	resource := ""
	if endpoint != "" {
		resource = oauthserver.CreateCanonicalURI(endpoint)
	}
	outbound := &oauthserver.OutboundClient{
		AuthorizationEndpoint: authorizationEndpoint,
		TokenEndpoint:         tokenEndpoint,
		ClientID:              clientID,
		ClientSecret:          clientSecret,
		Scope:                 scope,
		RedirectURI:           h.Config.CORSOrigin + "/api/oauth/callback",
		UsePKCE:               jsTruthy(testConfig["usePKCE"]),
		Resource:              resource,
	}
	authURL, state, verifier, err := outbound.CreateAuthorizationRequest()
	if err != nil {
		writeErrorOnly(w, http.StatusInternalServerError, "Failed to start OAuth test flow")
		return
	}

	finalConfig := map[string]any{}
	for k, v := range testConfig {
		finalConfig[k] = v
	}
	finalConfig["clientId"] = clientID
	if clientSecret != "" {
		finalConfig["clientSecret"] = clientSecret
	}
	nextURL := "/mcp-servers/register?oauth_test=success"
	if isEditMode && serverID != "" {
		nextURL = "/mcp-servers/register?edit=" + serverID + "&oauth_test=success"
	}
	states := stateMap(sess)
	stateEntry := map[string]any{
		"nextUrl":          nextURL,
		"isTest":           true,
		"testServerConfig": finalConfig,
		"isPopup":          queryValue(r, "popup") == "true",
	}
	if verifier != "" {
		stateEntry["codeVerifier"] = verifier
	}
	states[state] = stateEntry
	setStateMap(sess, states)
	redirect(w, http.StatusFound, authURL)
}

func (h *Handler) auditDCR(r *http.Request, userID string, result *oauthserver.DCRResult, endpoint, serverID, installationID, registrationEndpoint string) {
	if h.Audit == nil {
		return
	}
	var serverIDValue any
	if serverID != "" {
		serverIDValue = serverID
	}
	var installationValue any
	if installationID != "" {
		installationValue = installationID
	}
	details := map[string]any{
		"client_id":            result.ClientID,
		"registration_method":  "dynamic_client_registration",
		"endpoint":             endpoint,
		"server_id":            serverIDValue,
		"installation_id":      installationValue,
		"has_client_secret":    result.ClientSecret != "",
		"mcp_sdk_registration": true,
	}
	if registrationEndpoint != "" {
		details["registration_endpoint"] = registrationEndpoint
	}
	h.Audit.MustLog(r.Context(), audit.EventAuthClientRegistered, userID, details)
}

// testStatus implements GET /api/oauth/test/status.
func (h *Handler) testStatus(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.authUser(w, r); !ok {
		return
	}
	sess := session.From(r.Context())
	tokens := map[string]any(nil)
	if sess != nil {
		tokens, _ = sess.Get("testOAuthTokens").(map[string]any)
	}
	if tokens == nil {
		httpx.JSON(w, http.StatusOK, map[string]any{"status": "none", "hasTokens": false})
		return
	}
	accessToken := jsTruthy(tokens["accessToken"])
	refreshToken := jsTruthy(tokens["refreshToken"])
	clientID, _ := tokens["clientId"].(string)
	clientSecret, _ := tokens["clientSecret"].(string)
	httpx.JSON(w, http.StatusOK, map[string]any{
		"status":    "success",
		"hasTokens": true,
		"tokenInfo": map[string]any{
			"access_token":  accessToken,
			"refresh_token": refreshToken,
			"expires_at":    tokens["expiresAt"],
		},
		"clientCredentials": map[string]any{
			"clientId":     clientID,
			"clientSecret": clientSecret,
		},
	})
}

// loginServer implements GET /api/oauth/login/:serverId.
func (h *Handler) loginServer(w http.ResponseWriter, r *http.Request) {
	user, ok := h.authUser(w, r)
	if !ok {
		return
	}
	serverID, ok := validateUUIDParam(w, r, "serverId")
	if !ok {
		return
	}
	var (
		name          string
		endpoint      string
		authConfigRaw []byte
	)
	if err := h.DB.QueryRow(r.Context(),
		`SELECT name, endpoint, auth_config FROM mcp_servers WHERE id = $1 AND auth_type = 'oauth'`, serverID).
		Scan(&name, &endpoint, &authConfigRaw); err != nil {
		if database.IsNoRows(err) {
			writeErrorOnly(w, http.StatusNotFound, "Server not found or does not support OAuth")
			return
		}
		writeErrorOnly(w, http.StatusInternalServerError, "Failed to start OAuth flow")
		return
	}
	authConfig := map[string]any{}
	if len(authConfigRaw) > 0 {
		_ = json.Unmarshal(authConfigRaw, &authConfig)
	}
	decrypted := h.Engine.DecryptAuthConfig(authConfig)
	authorizationEndpoint, _ := decrypted["authorizationEndpoint"].(string)
	tokenEndpoint, _ := decrypted["tokenEndpoint"].(string)
	if authorizationEndpoint == "" || tokenEndpoint == "" {
		writeErrorOnly(w, http.StatusBadRequest, "Server OAuth configuration incomplete")
		return
	}
	clientID, _ := decrypted["clientId"].(string)
	clientSecret, _ := decrypted["clientSecret"].(string)
	revokeEndpoint, _ := decrypted["revokeEndpoint"].(string)

	if clientID == "" && revokeEndpoint != "" {
		meta := oauthserver.DCRMetadata{
			AuthorizationEndpoint: authorizationEndpoint,
			TokenEndpoint:         tokenEndpoint,
			RevocationEndpoint:    revokeEndpoint,
		}
		if scope, ok := decrypted["scope"].(string); ok && scope != "" {
			meta.ScopesSupported = strings.Split(scope, " ")
		}
		result, err := h.Engine.PerformDCR(r.Context(), meta, endpoint, serverID, "")
		if err != nil {
			writeErrorOnly(w, http.StatusInternalServerError, "Dynamic client registration failed")
			return
		}
		clientID = result.ClientID
		clientSecret = result.ClientSecret
		h.auditDCR(r, user.ID, result, endpoint, serverID, "", meta.RegistrationEndpoint)
	}
	if clientID == "" {
		writeErrorOnly(w, http.StatusBadRequest, "No client credentials available and DCR not possible")
		return
	}

	usePKCE := jsTruthy(decrypted["usePKCE"])
	outbound := &oauthserver.OutboundClient{
		AuthorizationEndpoint: authorizationEndpoint,
		TokenEndpoint:         tokenEndpoint,
		ClientID:              clientID,
		ClientSecret:          clientSecret,
		Scope:                 stringOr(decrypted["scope"]),
		RedirectURI:           h.Config.CORSOrigin + "/api/oauth/callback",
		UsePKCE:               usePKCE,
		Resource:              oauthserver.CreateCanonicalURI(endpoint),
	}
	authURL, state, verifier, err := outbound.CreateAuthorizationRequest()
	if err != nil {
		writeErrorOnly(w, http.StatusInternalServerError, "Failed to start OAuth flow")
		return
	}
	nextURL := queryValue(r, "next")
	if nextURL == "" {
		nextURL = "/profiles/manage"
	}
	states := stateMap(session.From(r.Context()))
	entry := map[string]any{"serverId": serverID, "nextUrl": nextURL}
	if verifier != "" {
		entry["codeVerifier"] = verifier
	}
	states[state] = entry
	setStateMap(session.From(r.Context()), states)
	redirect(w, http.StatusFound, authURL)
}

type installationRow struct {
	InstallationID   string
	InstallationName string
	ProfileID        string
	ServerName       string
	Endpoint         string
	AuthConfig       map[string]any
	DCRClient        map[string]any
}

func (h *Handler) loadInstallation(r *http.Request, installationID, userID string) (*installationRow, error) {
	var (
		row           installationRow
		authConfigRaw []byte
		dcrClientRaw  []byte
	)
	err := h.DB.QueryRow(r.Context(), `
		SELECT ps.id, ps.name, ps.dcr_client, s.name, s.endpoint, s.auth_config, ps.profile_id
		FROM profile_servers ps
		JOIN mcp_servers s ON ps.server_id = s.id
		JOIN profiles p ON ps.profile_id = p.id
		WHERE ps.id = $1 AND p.user_id = $2 AND s.auth_type = 'oauth'`,
		installationID, userID).Scan(
		&row.InstallationID, &row.InstallationName, &dcrClientRaw, &row.ServerName,
		&row.Endpoint, &authConfigRaw, &row.ProfileID)
	if err != nil {
		return nil, err
	}
	row.AuthConfig = map[string]any{}
	if len(authConfigRaw) > 0 {
		_ = json.Unmarshal(authConfigRaw, &row.AuthConfig)
	}
	if len(dcrClientRaw) > 0 {
		row.DCRClient = map[string]any{}
		_ = json.Unmarshal(dcrClientRaw, &row.DCRClient)
	}
	return &row, nil
}

// loginInstallation implements GET /api/oauth/login/installation/:installationId.
func (h *Handler) loginInstallation(w http.ResponseWriter, r *http.Request) {
	user, ok := h.authUser(w, r)
	if !ok {
		return
	}
	installationID, ok := validateUUIDParam(w, r, "installationId")
	if !ok {
		return
	}
	installation, err := h.loadInstallation(r, installationID, user.ID)
	if err != nil {
		if database.IsNoRows(err) {
			writeErrorOnly(w, http.StatusNotFound, "Installation not found or does not support OAuth")
			return
		}
		writeErrorOnly(w, http.StatusInternalServerError, "Failed to start OAuth flow")
		return
	}
	decrypted := h.Engine.DecryptAuthConfig(installation.AuthConfig)
	authorizationEndpoint, _ := decrypted["authorizationEndpoint"].(string)
	tokenEndpoint, _ := decrypted["tokenEndpoint"].(string)
	if authorizationEndpoint == "" || tokenEndpoint == "" {
		writeErrorOnly(w, http.StatusBadRequest, "Server OAuth configuration incomplete")
		return
	}
	clientID, _ := decrypted["clientId"].(string)
	clientSecret, _ := decrypted["clientSecret"].(string)

	if clientID == "" && installation.DCRClient != nil {
		clientID, _ = installation.DCRClient["client_id"].(string)
		if sealed, ok := installation.DCRClient["encrypted_client_secret"].(string); ok && sealed != "" {
			if unsealed, err := h.Engine.UnsealDCRSecret(sealed, "", installationID); err == nil {
				clientSecret = unsealed
			}
		}
	}
	if clientID == "" {
		meta := oauthserver.DCRMetadata{
			AuthorizationEndpoint: authorizationEndpoint,
			TokenEndpoint:         tokenEndpoint,
		}
		if scope, ok := decrypted["scope"].(string); ok && scope != "" {
			meta.ScopesSupported = strings.Split(scope, " ")
		}
		result, err := h.Engine.PerformDCR(r.Context(), meta, installation.Endpoint, "", installationID)
		if err != nil {
			if h.Log != nil {
				h.Log.Error("oauth: installation DCR failed", "error", err)
			}
			writeErrorOnly(w, http.StatusInternalServerError, "Dynamic client registration failed")
			return
		}
		clientID = result.ClientID
		clientSecret = result.ClientSecret
		dcrClient := map[string]any{"client_id": result.ClientID}
		if result.EncryptedClientSecret != "" {
			dcrClient["encrypted_client_secret"] = result.EncryptedClientSecret
		}
		dcrJSON, _ := json.Marshal(dcrClient)
		if _, err := h.DB.Exec(r.Context(),
			`UPDATE profile_servers SET dcr_client = $2, modified_at = NOW() WHERE id = $1`,
			installationID, string(dcrJSON)); err != nil && h.Log != nil {
			h.Log.Error("oauth: persisting DCR client failed", "error", err)
		}
		h.auditDCR(r, user.ID, result, installation.Endpoint, "", installationID, meta.RegistrationEndpoint)
	}
	if clientID == "" {
		writeErrorOnly(w, http.StatusBadRequest, "No client credentials available and DCR not possible")
		return
	}

	outbound := &oauthserver.OutboundClient{
		AuthorizationEndpoint: authorizationEndpoint,
		TokenEndpoint:         tokenEndpoint,
		ClientID:              clientID,
		ClientSecret:          clientSecret,
		Scope:                 stringOr(decrypted["scope"]),
		RedirectURI:           h.Config.CORSOrigin + "/api/oauth/callback",
		UsePKCE:               jsTruthy(decrypted["usePKCE"]),
		Resource:              oauthserver.CreateCanonicalURI(installation.Endpoint),
	}
	authURL, state, verifier, err := outbound.CreateAuthorizationRequest()
	if err != nil {
		writeErrorOnly(w, http.StatusInternalServerError, "Failed to start OAuth flow")
		return
	}
	nextURL := queryValue(r, "next")
	if nextURL == "" {
		nextURL = "/profiles/manage"
	}
	sess := session.From(r.Context())
	states := stateMap(sess)
	entry := map[string]any{"installationId": installationID, "nextUrl": nextURL}
	if verifier != "" {
		entry["codeVerifier"] = verifier
	}
	states[state] = entry
	setStateMap(sess, states)
	redirect(w, http.StatusFound, authURL)
}

// revokeInstallationToken implements POST
// /api/oauth/revoke/installation/:installationId.
func (h *Handler) revokeInstallationToken(w http.ResponseWriter, r *http.Request) {
	user, ok := h.authUser(w, r)
	if !ok {
		return
	}
	installationID, ok := validateUUIDParam(w, r, "installationId")
	if !ok {
		return
	}
	var tokenID string
	err := h.DB.QueryRow(r.Context(), `
		SELECT ps.oauth_token_id FROM profile_servers ps
		JOIN profiles p ON ps.profile_id = p.id
		WHERE ps.id = $1 AND p.user_id = $2 AND ps.oauth_token_id IS NOT NULL`,
		installationID, user.ID).Scan(&tokenID)
	if err != nil {
		writeErrorOnly(w, http.StatusNotFound, "No OAuth token found for this installation")
		return
	}
	tag, err := h.DB.Exec(r.Context(), `DELETE FROM mcp_oauth_tokens WHERE id = $1`, tokenID)
	if err != nil {
		writeErrorOnly(w, http.StatusInternalServerError, "Failed to revoke token")
		return
	}
	if tag.RowsAffected() == 0 {
		writeErrorOnly(w, http.StatusNotFound, "No OAuth token found for this installation")
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"success": true})
}

// installationTokenStatus implements GET
// /api/oauth/status/installation/:installationId.
func (h *Handler) installationTokenStatus(w http.ResponseWriter, r *http.Request) {
	user, ok := h.authUser(w, r)
	if !ok {
		return
	}
	installationID, ok := validateUUIDParam(w, r, "installationId")
	if !ok {
		return
	}
	var createdAt, modifiedAt *time.Time
	err := h.DB.QueryRow(r.Context(), `
		SELECT ot.created_at, ot.modified_at
		FROM mcp_oauth_tokens ot
		JOIN profile_servers ps ON ps.oauth_token_id = ot.id
		JOIN profiles p ON ps.profile_id = p.id
		WHERE ps.id = $1 AND p.user_id = $2`, installationID, user.ID).
		Scan(&createdAt, &modifiedAt)
	if err != nil {
		if database.IsNoRows(err) {
			httpx.JSON(w, http.StatusOK, map[string]any{"hasToken": false, "tokenInfo": nil})
			return
		}
		writeErrorOnly(w, http.StatusInternalServerError, "Failed to get OAuth status")
		return
	}
	tokenInfo := map[string]any{"createdAt": nil, "modifiedAt": nil}
	if createdAt != nil {
		tokenInfo["createdAt"] = httpx.ISOString(*createdAt)
	}
	if modifiedAt != nil {
		tokenInfo["modifiedAt"] = httpx.ISOString(*modifiedAt)
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"hasToken": true, "tokenInfo": tokenInfo})
}

func stringOr(v any) string {
	s, _ := v.(string)
	return s
}

// callback implements GET /api/oauth/callback (test and installation flows).
func (h *Handler) callback(w http.ResponseWriter, r *http.Request) {
	user, ok := h.authUser(w, r)
	if !ok {
		return
	}
	code := queryValue(r, "code")
	stateValue := queryValue(r, "state")
	errorValue := queryValue(r, "error")

	var currentInstallationID string

	if errorValue != "" {
		redirect(w, http.StatusFound, "/mcp-servers/register?error="+oauthserver.EncodeURIComponent(errorValue))
		return
	}
	if code == "" || stateValue == "" {
		writeErrorOnly(w, http.StatusBadRequest, "Missing code or state parameter")
		return
	}
	sess := session.From(r.Context())
	states := stateMap(sess)
	oauthState, ok := states[stateValue].(map[string]any)
	if !ok {
		writeErrorOnly(w, http.StatusBadRequest, "Invalid state parameter")
		return
	}
	codeVerifier := stateString(oauthState, "codeVerifier")
	nextURL := stateString(oauthState, "nextUrl")
	isTest := stateBool(oauthState, "isTest")
	isPopup := stateBool(oauthState, "isPopup")
	testConfig := stateMapValue(oauthState, "testServerConfig")
	installationID := stateString(oauthState, "installationId")
	delete(states, stateValue)
	setStateMap(sess, states)

	if isTest && testConfig != nil {
		h.finishTestCallback(w, r, user, code, codeVerifier, nextURL, isPopup, testConfig)
		return
	}

	if installationID == "" {
		writeErrorOnly(w, http.StatusBadRequest, "Missing installation identifier")
		return
	}
	installation, err := h.loadInstallation(r, installationID, user.ID)
	if err != nil {
		if database.IsNoRows(err) {
			writeErrorOnly(w, http.StatusNotFound, "Installation not found")
			return
		}
		h.callbackFailure(w, r, "", err)
		return
	}
	currentInstallationID = installationID

	decrypted := h.Engine.DecryptAuthConfig(installation.AuthConfig)
	clientID, _ := decrypted["clientId"].(string)
	clientSecret, _ := decrypted["clientSecret"].(string)
	if installation.DCRClient != nil {
		if v, ok := installation.DCRClient["client_id"].(string); ok && v != "" {
			clientID = v
		}
		if sealed, ok := installation.DCRClient["encrypted_client_secret"].(string); ok && sealed != "" {
			if unsealed, err := h.Engine.UnsealDCRSecret(sealed, "", installationID); err == nil {
				clientSecret = unsealed
			}
		}
	}

	outbound := &oauthserver.OutboundClient{
		AuthorizationEndpoint: stringOr(decrypted["authorizationEndpoint"]),
		TokenEndpoint:         stringOr(decrypted["tokenEndpoint"]),
		ClientID:              clientID,
		ClientSecret:          clientSecret,
		Scope:                 stringOr(decrypted["scope"]),
		RedirectURI:           h.Config.CORSOrigin + "/api/oauth/callback",
		UsePKCE:               jsTruthy(decrypted["usePKCE"]),
		Resource:              oauthserver.CreateCanonicalURI(installation.Endpoint),
	}
	token, err := outbound.ExchangeCodeForToken(r.Context(), code, codeVerifier)
	if err != nil {
		h.callbackFailure(w, r, currentInstallationID, err)
		return
	}

	tokenMap := map[string]any{
		"accessToken": token.AccessToken,
		"tokenType":   token.TokenType,
		"expiresAt":   token.ExpiresAt,
	}
	if token.RefreshToken != "" {
		tokenMap["refreshToken"] = token.RefreshToken
	}
	if token.Scope != "" {
		tokenMap["scope"] = token.Scope
	}
	encryptedToken, err := h.Engine.EncryptToken(tokenMap)
	if err != nil {
		h.callbackFailure(w, r, currentInstallationID, err)
		return
	}

	if _, err := h.DB.Exec(r.Context(), `
		DELETE FROM mcp_oauth_tokens
		WHERE server_id = (SELECT server_id FROM profile_servers WHERE id = $1) AND user_id = $2`,
		installationID, user.ID); err != nil {
		h.callbackFailure(w, r, currentInstallationID, err)
		return
	}
	var oauthTokenID string
	if err := h.DB.QueryRow(r.Context(), `
		INSERT INTO mcp_oauth_tokens (server_id, user_id, encrypted_token)
		VALUES ((SELECT server_id FROM profile_servers WHERE id = $1), $2, $3)
		RETURNING id`, installationID, user.ID, encryptedToken).Scan(&oauthTokenID); err != nil {
		h.callbackFailure(w, r, currentInstallationID, err)
		return
	}

	finalStatus := "installed"
	if u, err := url.Parse(nextURL); err == nil {
		if v := u.Query().Get("final_status"); v == "installed" || v == "active" {
			finalStatus = v
		}
	}
	if _, err := h.DB.Exec(r.Context(), `
		UPDATE profile_servers
		SET oauth_token_id = $1,
			status = CASE WHEN status = 'draft' THEN $3::profile_server_status ELSE status END,
			modified_at = NOW()
		WHERE id = $2`, oauthTokenID, installationID, finalStatus); err != nil {
		h.callbackFailure(w, r, currentInstallationID, err)
		return
	}

	displayName := installation.ServerName
	if displayName == "" {
		displayName = installation.InstallationName
	}
	switch {
	case strings.HasPrefix(nextURL, "http"):
		redirect(w, http.StatusFound, nextURL)
	case nextURL != "":
		redirect(w, http.StatusFound, h.Config.CORSOrigin+nextURL)
	case installation.ProfileID != "":
		redirect(w, http.StatusFound, h.Config.CORSOrigin+"/profiles/"+installation.ProfileID+
			"?oauth_success=true&server="+oauthserver.EncodeURIComponent(displayName))
	default:
		redirect(w, http.StatusFound, h.Config.CORSOrigin+
			"/profiles/manage?oauth_success=true&server="+oauthserver.EncodeURIComponent(displayName))
	}
}

func (h *Handler) finishTestCallback(w http.ResponseWriter, r *http.Request, user *auth.User, code, codeVerifier, nextURL string, isPopup bool, testConfig map[string]any) {
	authorizationEndpoint := stringOr(testConfig["authorizationEndpoint"])
	tokenEndpoint := stringOr(testConfig["tokenEndpoint"])
	clientID := stringOr(testConfig["clientId"])
	clientSecret := stringOr(testConfig["clientSecret"])
	endpoint := stringOr(testConfig["endpoint"])
	resource := ""
	if endpoint != "" {
		resource = oauthserver.CreateCanonicalURI(endpoint)
	}
	outbound := &oauthserver.OutboundClient{
		AuthorizationEndpoint: authorizationEndpoint,
		TokenEndpoint:         tokenEndpoint,
		ClientID:              clientID,
		ClientSecret:          clientSecret,
		Scope:                 stringOr(testConfig["scope"]),
		RedirectURI:           h.Config.CORSOrigin + "/api/oauth/callback",
		UsePKCE:               jsTruthy(testConfig["usePKCE"]),
		Resource:              resource,
	}
	token, err := outbound.ExchangeCodeForToken(r.Context(), code, codeVerifier)
	if err != nil {
		message := err.Error()
		if isPopup {
			writePopupHTML(w, "OAuth Error", message, false)
			return
		}
		errorURL := "/mcp-servers/register?oauth_test=error&error=" + oauthserver.EncodeURIComponent(message)
		if jsTruthy(testConfig["isEditMode"]) && stringOr(testConfig["serverId"]) != "" {
			errorURL = "/mcp-servers/register?edit=" + stringOr(testConfig["serverId"]) +
				"&oauth_test=error&error=" + oauthserver.EncodeURIComponent(message)
		}
		redirect(w, http.StatusFound, h.Config.CORSOrigin+errorURL)
		return
	}
	tokens := map[string]any{
		"accessToken":  token.AccessToken,
		"tokenType":    token.TokenType,
		"expiresAt":    token.ExpiresAt,
		"clientId":     clientID,
		"clientSecret": clientSecret,
	}
	if token.RefreshToken != "" {
		tokens["refreshToken"] = token.RefreshToken
	}
	if token.Scope != "" {
		tokens["scope"] = token.Scope
	}
	if sess := session.From(r.Context()); sess != nil {
		sess.Set("testOAuthTokens", tokens)
	}
	if isPopup {
		writePopupHTML(w, "OAuth Success", "", true)
		return
	}
	redirect(w, http.StatusFound, h.Config.CORSOrigin+nextURL)
}

// callbackFailure deletes the draft installation (best effort) and redirects to
// the profile manager with a normalized error message.
func (h *Handler) callbackFailure(w http.ResponseWriter, r *http.Request, installationID string, err error) {
	if h.Log != nil {
		h.Log.Error("oauth: callback failed", "error", err)
	}
	if installationID != "" && h.DB != nil {
		_, _ = h.DB.Exec(r.Context(), `DELETE FROM profile_servers WHERE id = $1`, installationID)
	}
	message := "OAuth authentication failed"
	if err != nil {
		raw := err.Error()
		switch {
		case strings.Contains(raw, "incorrect_client_credentials"):
			message = "OAuth configuration error: Invalid client credentials. Please check your OAuth app settings."
		case strings.Contains(raw, "OAuth error:"):
			message = raw
		case strings.Contains(raw, "missing access_token"):
			message = "OAuth error: No access token received from provider"
		default:
			message = "OAuth error: " + raw
		}
	}
	redirect(w, http.StatusFound, h.Config.CORSOrigin+
		"/profiles/manage?error="+oauthserver.EncodeURIComponent(message))
}

const popupSuccessHTML = `<!DOCTYPE html>
<html>
  <head><title>OAuth Success</title></head>
  <body>
    <script>
      console.log('OAuth success popup loaded');
      try {
        if (window.opener && !window.opener.closed) {
          console.log('Parent window found, communicating success');
          const url = new URL(window.opener.location);
          url.searchParams.set('oauth_test', 'success');
          window.opener.history.replaceState({}, '', url.toString());
          const event = new CustomEvent('oauth-success', { detail: { status: 'success' } });
          window.opener.dispatchEvent(event);
          console.log('Success communicated to parent window');
        } else {
          console.log('No parent window found or it is closed');
        }
      } catch (e) {
        console.log('Could not communicate with parent window:', e);
      }
      setTimeout(() => { console.log('Closing popup window'); window.close(); }, 500);
    </script>
    <p>Authentication successful. This window will close automatically...</p>
  </body>
</html>`

const popupErrorHTMLTemplate = `<!DOCTYPE html>
<html>
  <head><title>OAuth Error</title></head>
  <body>
    <script>
      console.log('OAuth error popup loaded');
      const errorMessage = '%s';
      try {
        if (window.opener && !window.opener.closed) {
          console.log('Parent window found, communicating error');
          const url = new URL(window.opener.location);
          url.searchParams.set('oauth_test', 'error');
          url.searchParams.set('error', errorMessage);
          window.opener.history.replaceState({}, '', url.toString());
          const event = new CustomEvent('oauth-error', { detail: { status: 'error', error: errorMessage } });
          window.opener.dispatchEvent(event);
          console.log('Error communicated to parent window');
        } else {
          console.log('No parent window found or it is closed');
        }
      } catch (e) {
        console.log('Could not communicate with parent window:', e);
      }
      setTimeout(() => { console.log('Closing popup window'); window.close(); }, 500);
    </script>
    <p>Authentication failed: %s</p>
    <p>This window will close automatically...</p>
  </body>
</html>`

func writePopupHTML(w http.ResponseWriter, title, message string, success bool) {
	if success {
		httpx.Raw(w, http.StatusOK, "text/html; charset=utf-8", []byte(popupSuccessHTML))
		return
	}
	escaped := strings.ReplaceAll(message, "'", "\\'")
	body := fmt.Sprintf(popupErrorHTMLTemplate, escaped, message)
	httpx.Raw(w, http.StatusOK, "text/html; charset=utf-8", []byte(body))
}
