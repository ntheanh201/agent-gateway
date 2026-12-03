// Package profilemcp implements profile-level MCP aggregation for the JSON-RPC
// profile endpoint, the streamable/SSE profile endpoints and the task runner,
// including allowed-tool filtering and upstream OAuth token refresh.
package profilemcp

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"mcp-relay/api/internal/ai"
	"mcp-relay/api/internal/config"
	"mcp-relay/api/internal/database"
	"mcp-relay/api/internal/mcpclient"
)

// Mode selects the variant of the aggregation query.
type Mode int

const (
	// ModeSession is ProfileSession (route 25 / task runner): joins the newest
	// token for (server_id,user_id), no ORDER BY.
	ModeSession Mode = iota
	// ModeClient is ProfileClient (routes 26/27): joins
	// profile_servers.oauth_token_id, ORDER BY installation name, and verifies
	// profile ownership during Initialize.
	ModeClient
)

// Session aggregates the active servers of one profile.
type Session struct {
	DB     *database.DB
	Config *config.Config
	Log    *slog.Logger

	ProfileID string
	UserID    string
	Mode      Mode

	proxy       *mcpclient.Proxy
	filterOrder []string
	filters     map[string]map[string]struct{}
	initialized bool
}

// NewSession builds a ProfileSession-equivalent (variant A).
func NewSession(db *database.DB, cfg *config.Config, log *slog.Logger, profileID, userID string) *Session {
	return &Session{DB: db, Config: cfg, Log: log, ProfileID: profileID, UserID: userID, Mode: ModeSession}
}

// NewClient builds a ProfileClient-equivalent (variant B).
func NewClient(db *database.DB, cfg *config.Config, log *slog.Logger, profileID, userID string) *Session {
	return &Session{DB: db, Config: cfg, Log: log, ProfileID: profileID, UserID: userID, Mode: ModeClient}
}

type serverRow struct {
	InstallationID   string
	InstallationName string
	Config           map[string]any
	AllowedTools     []any
	DCRClient        map[string]any
	EncryptedToken   *string
	ServerID         string
	ServerName       string
	Endpoint         string
	AuthType         string
	Transport        string
}

// Initialize loads the profile's active installations, refreshes/reuses OAuth
// tokens and constructs the proxy.
func (s *Session) Initialize(ctx context.Context) error {
	if s.initialized {
		return nil
	}

	var name string
	if s.Mode == ModeClient {
		err := s.DB.QueryRow(ctx,
			`SELECT name FROM profiles WHERE id = $1 AND user_id = $2`,
			s.ProfileID, s.UserID).Scan(&name)
		if err != nil {
			if database.IsNoRows(err) {
				return errors.New("Profile not found or access denied")
			}
			return err
		}
	}

	var rows []serverRow
	var err error
	if s.Mode == ModeClient {
		rows, err = s.loadRows(ctx, `
			SELECT ps.id AS installation_id, ps.name AS installation_name, ps.config,
			       ps.allowed_tools, ps.dcr_client,
			       ot.encrypted_token,
			       ms.id AS server_id, ms.name AS server_name, ms.endpoint,
			       ms.auth_type, ms.transport
			  FROM profile_servers ps
			  JOIN mcp_servers ms ON ps.server_id = ms.id
			  LEFT JOIN mcp_oauth_tokens ot ON ps.oauth_token_id = ot.id
			 WHERE ps.profile_id = $1 AND ps.status = 'active'
			 ORDER BY ps.name ASC`, s.ProfileID)
	} else {
		rows, err = s.loadRows(ctx, `
			SELECT ps.id AS installation_id, ps.name AS installation_name, ps.config,
			       ps.allowed_tools, ps.dcr_client, mot.encrypted_token,
			       ms.id AS server_id, ms.name AS server_name, ms.endpoint,
			       ms.auth_type, ms.transport
			  FROM profile_servers ps
			  JOIN mcp_servers ms ON ps.server_id = ms.id
			  LEFT JOIN mcp_oauth_tokens mot
			         ON ms.id = mot.server_id AND mot.user_id = $2
			 WHERE ps.profile_id = $1 AND ps.status = 'active'`, s.ProfileID, s.UserID)
	}
	if err != nil {
		return err
	}

	s.filterOrder = make([]string, 0, len(rows))
	s.filters = make(map[string]map[string]struct{}, len(rows))
	servers := make([]mcpclient.ServerConfig, 0, len(rows))

	for _, row := range rows {
		accessToken := s.validAccessToken(ctx, row)
		enabled := enabledToolSet(row.ServerName, row.InstallationName, row.AllowedTools)
		s.filterOrder = append(s.filterOrder, row.InstallationName)
		s.filters[row.InstallationName] = enabled

		if row.AuthType == "oauth" && accessToken == "" {
			if s.Log != nil {
				s.Log.Warn("skipping OAuth server without valid access token",
					"installation", row.InstallationName, "server", row.ServerName)
			}
			continue
		}
		cfg := mcpclient.ServerConfig{
			Name:        row.InstallationName,
			Endpoint:    row.Endpoint,
			AccessToken: accessToken,
		}
		if s.Mode == ModeClient {
			cfg.Headers = map[string]string{}
		}
		servers = append(servers, cfg)
	}

	s.proxy = mcpclient.NewProxy(servers)
	s.initialized = true
	return nil
}

// enabledToolSet builds the allowed tool-name set for one installation.
//
// Profile sessions prefix upstream tools with the installation name, and then
// strip that prefix before checking this set. The registry/discovery UI,
// however, prefixes discovered tools with the *server* name (and older data may
// store either form). Accept all of those spellings so installations created by
// any client expose their tools:
//
//	search                     (upstream name)
//	notion-search              (Notion upstream name)
//	notion_notion-search       (server-name prefix added by discovery)
//	my-install_notion-search   (installation-name prefix)
func enabledToolSet(serverName, installationName string, allowed []any) map[string]struct{} {
	enabled := make(map[string]struct{})
	serverPrefix := strings.ToLower(strings.Join(strings.Fields(serverName), "_")) + "_"
	installPrefix := installationName + "_"
	for _, raw := range allowed {
		entry, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if on, _ := entry["enabled"].(bool); !on {
			continue
		}
		toolName, _ := entry["name"].(string)
		if toolName == "" {
			continue
		}
		enabled[toolName] = struct{}{}
		for _, prefix := range []string{serverPrefix, installPrefix} {
			if strings.HasPrefix(toolName, prefix) && len(toolName) > len(prefix) {
				enabled[strings.TrimPrefix(toolName, prefix)] = struct{}{}
			}
		}
	}
	return enabled
}

func (s *Session) loadRows(ctx context.Context, query string, args ...any) ([]serverRow, error) {
	dbRows, err := s.DB.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer dbRows.Close()

	out := []serverRow{}
	for dbRows.Next() {
		var (
			row       serverRow
			configRaw []byte
			toolsRaw  []byte
			dcrRaw    []byte
			token     *string
		)
		if err := dbRows.Scan(
			&row.InstallationID, &row.InstallationName, &configRaw,
			&toolsRaw, &dcrRaw, &token,
			&row.ServerID, &row.ServerName, &row.Endpoint,
			&row.AuthType, &row.Transport,
		); err != nil {
			return nil, err
		}
		row.EncryptedToken = token
		row.Config = decodeObject(configRaw)
		if len(dcrRaw) > 0 && string(dcrRaw) != "null" {
			row.DCRClient = decodeObject(dcrRaw)
		}
		if len(toolsRaw) > 0 {
			_ = json.Unmarshal(toolsRaw, &row.AllowedTools)
		}
		out = append(out, row)
	}
	return out, dbRows.Err()
}

func decodeObject(raw []byte) map[string]any {
	if len(raw) == 0 {
		return map[string]any{}
	}
	out := map[string]any{}
	if err := json.Unmarshal(raw, &out); err != nil {
		return map[string]any{}
	}
	return out
}

// ListTools returns the proxy's tool list filtered by each installation's
// enabled allowed_tools entries. An empty allowed_tools list exposes no tools.
func (s *Session) ListTools(ctx context.Context) ([]map[string]any, error) {
	if s.proxy == nil {
		return nil, errors.New("ProfileSession not initialized")
	}
	tools, err := s.proxy.ListTools(ctx)
	if err != nil {
		return nil, err
	}
	return s.FilterTools(tools), nil
}

// FilterTools applies the installation-prefix / allowed_tools rules.
func (s *Session) FilterTools(tools []map[string]any) []map[string]any {
	out := make([]map[string]any, 0, len(tools))
	for _, tool := range tools {
		name, _ := tool["name"].(string)
		installation, actual, ok := s.matchInstallation(name)
		if !ok {
			continue
		}
		if _, allowed := s.filters[installation][actual]; !allowed {
			continue
		}
		out = append(out, tool)
	}
	return out
}

func (s *Session) matchInstallation(toolName string) (installation, actual string, ok bool) {
	for _, name := range s.filterOrder {
		prefix := name + "_"
		if strings.HasPrefix(toolName, prefix) {
			actual = strings.TrimPrefix(toolName, prefix)
			if actual == "" {
				return "", "", false
			}
			return name, actual, true
		}
	}
	return "", "", false
}

// CallTool resolves the prefixed tool name, checks the enabled set and calls
// the upstream server.
func (s *Session) CallTool(ctx context.Context, toolName string, args json.RawMessage) (json.RawMessage, error) {
	if s.proxy == nil {
		return nil, errors.New("ProfileSession not initialized")
	}
	if toolName == "" {
		return nil, errors.New("Tool name is required")
	}
	installation, actual, ok := s.matchInstallation(toolName)
	if !ok {
		return nil, fmt.Errorf("Tool '%s' does not match any installation in this profile", toolName)
	}
	allowed, found := s.filters[installation]
	if !found {
		return nil, fmt.Errorf("Installation '%s' not found in this profile", installation)
	}
	if _, enabled := allowed[actual]; !enabled {
		return nil, fmt.Errorf("Tool '%s' is not enabled for installation '%s'", actual, installation)
	}
	var arguments any = map[string]any{}
	if len(args) > 0 {
		if err := json.Unmarshal(args, &arguments); err != nil {
			return nil, err
		}
	}
	return s.proxy.CallTool(ctx, toolName, arguments)
}

// Close releases the (pool-less) proxy.
func (s *Session) Close(ctx context.Context) error {
	if s.proxy != nil {
		_ = s.proxy.Close(ctx)
		s.proxy = nil
	}
	s.initialized = false
	s.filters = nil
	s.filterOrder = nil
	return nil
}

// Executor exposes the profile tool surface to the task runner.
type Executor struct {
	DB     *database.DB
	Config *config.Config
	Log    *slog.Logger
}

// NewExecutor builds a task-runner-facing executor.
func NewExecutor(db *database.DB, cfg *config.Config, log *slog.Logger) *Executor {
	return &Executor{DB: db, Config: cfg, Log: log}
}

// ListTools returns the profile's tools as AI tool definitions.
func (e *Executor) ListTools(ctx context.Context, profileID, userID string) ([]ai.ToolDef, error) {
	session := NewSession(e.DB, e.Config, e.Log, profileID, userID)
	defer func() { _ = session.Close(ctx) }()
	if err := session.Initialize(ctx); err != nil {
		return nil, err
	}
	tools, err := session.ListTools(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]ai.ToolDef, 0, len(tools))
	for _, tool := range tools {
		name, _ := tool["name"].(string)
		desc, _ := tool["description"].(string)
		def := ai.ToolDef{Name: name, Description: desc}
		if schema, ok := tool["inputSchema"]; ok && schema != nil {
			if raw, err := json.Marshal(schema); err == nil {
				def.Parameters = raw
			}
		}
		out = append(out, def)
	}
	return out, nil
}

// CallTool executes one tool call and returns the textual tool output (the
// concatenated text content parts, or the raw CallToolResult JSON when the
// result has no text parts).
func (e *Executor) CallTool(ctx context.Context, profileID, userID, toolName string, args json.RawMessage) (string, error) {
	raw, err := e.CallToolRaw(ctx, profileID, userID, toolName, args)
	if err != nil {
		return "", err
	}
	return FormatToolResult(raw), nil
}

// CallToolRaw executes one tool call and returns the raw upstream
// CallToolResult object.
func (e *Executor) CallToolRaw(ctx context.Context, profileID, userID, toolName string, args json.RawMessage) (json.RawMessage, error) {
	session := NewSession(e.DB, e.Config, e.Log, profileID, userID)
	defer func() { _ = session.Close(ctx) }()
	if err := session.Initialize(ctx); err != nil {
		return nil, err
	}
	return session.CallTool(ctx, toolName, args)
}

// FormatToolResult renders a CallToolResult as text.
func FormatToolResult(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var result struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(raw, &result); err == nil && len(result.Content) > 0 {
		parts := make([]string, 0, len(result.Content))
		for _, part := range result.Content {
			if part.Type == "text" {
				parts = append(parts, part.Text)
			}
		}
		if len(parts) > 0 {
			return strings.Join(parts, "\n")
		}
	}
	return string(raw)
}

// InstallationKey derives the per-installation sealing key:
// sha256(IRON_SECRET || installationID), used directly as raw key bytes.
func InstallationKey(ironSecret, installationID string) []byte {
	sum := sha256.Sum256([]byte(ironSecret + installationID))
	return append([]byte(nil), sum[:]...)
}
