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
	"net/http"
	"strings"

	"mcp-relay/api/internal/a2a"
	"mcp-relay/api/internal/agents"
	"mcp-relay/api/internal/ai"
	"mcp-relay/api/internal/config"
	"mcp-relay/api/internal/database"
	"mcp-relay/api/internal/gate"
	"mcp-relay/api/internal/mcpclient"
	"mcp-relay/api/internal/openapitools"
	"mcp-relay/api/internal/toolpins"
)

// ErrToolChanged is returned when a tool the agent asks for is hidden because
// its definition changed and an admin has not re-approved it.
var ErrToolChanged = errors.New("tool changed, waiting for re-approval")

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

	gate          *gate.Gate
	installations map[string]installation
	rules         map[string]gate.ServerRules // by server id, cached per Initialize

	// openapiHTTP calls the REST APIs of OpenAPI-backed servers (SSRF-guarded).
	openapiHTTP *http.Client

	// pinStates is the last known pin state per server and upstream tool.
	pinStates map[string]map[string]string
}

type installation struct {
	ServerID   string
	ServerName string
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
	Kind             string
	Spec             []byte
	BaseURL          *string
	AuthConfig       []byte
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
			       ms.auth_type, ms.transport, ms.kind, ms.openapi_spec, ms.base_url, ms.auth_config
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
			       ms.auth_type, ms.transport, ms.kind, ms.openapi_spec, ms.base_url, ms.auth_config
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
	s.installations = make(map[string]installation, len(rows))
	s.pinStates = make(map[string]map[string]string, len(rows))
	serverIDs := make([]string, 0, len(rows))
	servers := make([]mcpclient.ServerConfig, 0, len(rows))
	openapiBackends := make(map[string]*openapitools.Backend)
	s.openapiHTTP = &http.Client{
		Timeout:       openapitools.RequestTimeout,
		Transport:     a2a.NewTransport(func() []string { return s.Config.OpenAPIAllowInternalHosts }),
		CheckRedirect: a2a.CheckRedirect,
	}

	for _, row := range rows {
		if row.Kind == "openapi" {
			// Served in process: no MCP endpoint, no OAuth token.
			enabled := enabledToolSet(row.ServerName, row.InstallationName, row.AllowedTools)
			s.filterOrder = append(s.filterOrder, row.InstallationName)
			s.filters[row.InstallationName] = enabled
			s.installations[row.InstallationName] = installation{ServerID: row.ServerID, ServerName: row.ServerName}
			serverIDs = append(serverIDs, row.ServerID)

			baseURL := ""
			if row.BaseURL != nil {
				baseURL = *row.BaseURL
			}
			auth, err := openapitools.ParseAuth(row.AuthConfig, s.Config.IronSecret)
			if err != nil {
				s.warn("skipping OpenAPI server with unusable auth", "server", row.ServerName, "error", err)
				continue
			}
			backend, err := openapitools.NewBackend(row.ServerName, baseURL, row.Spec, auth, s.openapiHTTP)
			if err != nil {
				s.warn("skipping OpenAPI server with an invalid spec", "server", row.ServerName, "error", err)
				continue
			}
			openapiBackends[row.ServerID] = backend
			servers = append(servers, mcpclient.ServerConfig{Name: row.InstallationName, Backend: backend})
			continue
		}

		accessToken := s.validAccessToken(ctx, row)
		enabled := enabledToolSet(row.ServerName, row.InstallationName, row.AllowedTools)
		s.filterOrder = append(s.filterOrder, row.InstallationName)
		s.filters[row.InstallationName] = enabled
		s.installations[row.InstallationName] = installation{ServerID: row.ServerID, ServerName: row.ServerName}
		serverIDs = append(serverIDs, row.ServerID)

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

	// Fail closed: without the rules no tool may be listed or called.
	rules, err := gate.LoadRules(ctx, s.DB, serverIDs)
	if err != nil {
		return fmt.Errorf("load gateway policies: %w", err)
	}
	// An OpenAPI server's risk comes from its x-risk / method classification,
	// even before its tools_metadata row is refreshed.
	for serverID, backend := range openapiBackends {
		serverRules := rules[serverID]
		if serverRules.Annotations == nil {
			serverRules.Annotations = map[string]map[string]any{}
		}
		for name, annotation := range backend.API.Annotations() {
			serverRules.Annotations[name] = annotation
		}
		rules[serverID] = serverRules
	}
	s.rules = rules
	s.gate = gate.New(s.DB, s.Config, s.Log)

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
			&row.AuthType, &row.Transport, &row.Kind, &row.Spec, &row.BaseURL, &row.AuthConfig,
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
	if err := s.syncPins(ctx, tools); err != nil {
		return nil, err
	}
	tools = s.hideChangedTools(tools)
	return s.restrictToAgent(ctx, s.annotateTools(s.FilterTools(tools)))
}

// syncPins writes the pin of every listed upstream tool, so a changed
// definition is known before the agent can call it. Listing fails when the
// pins cannot be stored: an unverified tool must not be offered.
func (s *Session) syncPins(ctx context.Context, tools []map[string]any) error {
	grouped := map[string][]toolpins.Tool{}
	for _, tool := range tools {
		name, _ := tool["name"].(string)
		installationName, actual, ok := s.matchInstallation(name)
		if !ok {
			continue
		}
		description, _ := tool["description"].(string)
		description = pinDescription(strings.TrimPrefix(description, "["+installationName+"] "))
		grouped[installationName] = append(grouped[installationName], toolpins.Tool{
			Name: actual, Description: description, InputSchema: schemaJSON(tool),
		})
	}
	for installationName, list := range grouped {
		inst := s.installations[installationName]
		pins, err := toolpins.Sync(ctx, s.DB, inst.ServerID, list)
		if err != nil {
			return fmt.Errorf("verify tools of %s: %w", inst.ServerName, err)
		}
		s.recordPinStates(inst.ServerID, pins)
	}
	return nil
}

// pinDescription normalizes what Proxy.PrefixTools renders for a missing
// description, so listing and call-time verification hash the same value.
func pinDescription(description string) string {
	if description == "undefined" || description == "null" {
		return ""
	}
	return description
}

func (s *Session) recordPinStates(serverID string, pins map[string]toolpins.Pin) {
	states := s.pinStates[serverID]
	if states == nil {
		states = map[string]string{}
		s.pinStates[serverID] = states
	}
	for name, pin := range pins {
		states[name] = pin.State
	}
}

// hideChangedTools drops tools whose definition changed and awaits approval.
func (s *Session) hideChangedTools(tools []map[string]any) []map[string]any {
	out := make([]map[string]any, 0, len(tools))
	for _, tool := range tools {
		name, _ := tool["name"].(string)
		installationName, actual, ok := s.matchInstallation(name)
		if !ok {
			continue
		}
		states := s.pinStates[s.installations[installationName].ServerID]
		if states[actual] == toolpins.StateChanged {
			continue
		}
		out = append(out, tool)
	}
	return out
}

func schemaJSON(tool map[string]any) json.RawMessage {
	raw, ok := tool["inputSchema"]
	if !ok || raw == nil {
		return nil
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return nil
	}
	return encoded
}

// restrictToAgent hides from an agent what it may not call: tools outside its
// allowed list or above its maximum risk. Callers the gateway refuses get an
// *agents.Denial.
func (s *Session) restrictToAgent(ctx context.Context, tools []map[string]any) ([]map[string]any, error) {
	caller, fromMCP := agents.CallerFrom(ctx)
	if !fromMCP {
		return tools, nil
	}
	agent, denial, err := agents.Admit(ctx, s.DB, caller, s.UserID, s.ProfileID)
	if err != nil {
		return nil, err
	}
	if denial != nil {
		return nil, denial
	}
	if agent == nil {
		return tools, nil
	}
	out := make([]map[string]any, 0, len(tools))
	for _, tool := range tools {
		name, _ := tool["name"].(string)
		inst, actual, ok := s.matchInstallation(name)
		if ok && agent.PolicyViolation(name, s.rule(inst, actual).Risk) == "" {
			out = append(out, tool)
		}
	}
	if err := agents.Touch(ctx, s.DB, agent.ID); err != nil && s.Log != nil {
		s.Log.Warn("failed to update agent last use", "agent_id", agent.ID, "error", err)
	}
	return out, nil
}

// annotateTools hides blocked tools and tells the agent each tool's risk.
func (s *Session) annotateTools(tools []map[string]any) []map[string]any {
	out := make([]map[string]any, 0, len(tools))
	for _, tool := range tools {
		name, _ := tool["name"].(string)
		inst, actual, ok := s.matchInstallation(name)
		if !ok {
			continue
		}
		risk := s.rule(inst, actual).Risk
		if risk == gate.RiskBlocked {
			continue
		}
		cp := make(map[string]any, len(tool))
		for k, v := range tool {
			cp[k] = v
		}
		desc, _ := tool["description"].(string)
		cp["description"] = desc + " [gateway risk: " + risk + "; write/destructive calls require human approval]"
		if risk != gate.RiskRead {
			// The approval notice does not follow the upstream output schema.
			delete(cp, "outputSchema")
		}
		out = append(out, cp)
	}
	return out
}

func (s *Session) rule(installationName, upstreamTool string) gate.Rule {
	return s.rules[s.installations[installationName].ServerID].Resolve(upstreamTool)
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

// matchInstallation picks the installation with the longest matching prefix.
func (s *Session) matchInstallation(toolName string) (installation, actual string, ok bool) {
	for _, name := range s.filterOrder {
		prefix := name + "_"
		if strings.HasPrefix(toolName, prefix) && len(toolName) > len(prefix) && len(name) > len(installation) {
			installation, actual, ok = name, strings.TrimPrefix(toolName, prefix), true
		}
	}
	return installation, actual, ok
}

// CallTool is the agent-facing call path: it resolves the prefixed tool name,
// checks the enabled set and hands the call to the gateway policy, which runs
// it, blocks it or turns it into a proposal.
func (s *Session) CallTool(ctx context.Context, toolName string, args json.RawMessage) (json.RawMessage, error) {
	raw, _, err := s.CallToolGated(ctx, toolName, args)
	return raw, err
}

// Inspect resolves a prefixed tool name to the call the gate would handle: the
// installation, upstream tool and risk. It fails for tools the profile does not
// expose. Nothing is run or recorded.
func (s *Session) Inspect(toolName string) (gate.Call, error) {
	if s.proxy == nil {
		return gate.Call{}, errors.New("ProfileSession not initialized")
	}
	return s.resolve(toolName)
}

// Gate is the policy gate of an initialized session.
func (s *Session) Gate() *gate.Gate { return s.gate }

// CallToolGated is CallTool that also reports what the gateway decided.
func (s *Session) CallToolGated(ctx context.Context, toolName string, args json.RawMessage) (json.RawMessage, gate.Outcome, error) {
	return s.CallToolReasoned(ctx, toolName, args, "")
}

// CallToolReasoned is CallToolGated with the agent's reason, which is stored on
// a resulting proposal.
func (s *Session) CallToolReasoned(ctx context.Context, toolName string, args json.RawMessage, reason string) (json.RawMessage, gate.Outcome, error) {
	denied := gate.Outcome{Decision: gate.DecisionBlocked, Risk: gate.RiskBlocked}
	if s.proxy == nil {
		return nil, denied, errors.New("ProfileSession not initialized")
	}
	if toolName == "" {
		return nil, denied, errors.New("Tool name is required")
	}
	call, err := s.resolve(toolName)
	call.Arguments, call.Reason = args, reason
	if err != nil {
		if limited := s.gate.Deny(ctx, call, err.Error()); limited != nil {
			denied.Decision = gate.DecisionRateLimited
			return nil, denied, limited
		}
		return nil, denied, err
	}
	installationName, actual, _ := s.matchInstallation(toolName)
	return s.gate.Handle(ctx, call, func(ctx context.Context, canonical json.RawMessage) (json.RawMessage, error) {
		return s.callUpstream(ctx, installationName, actual, canonical)
	})
}

// resolve maps a prefixed tool name to an enabled tool and its policy.
func (s *Session) resolve(toolName string) (gate.Call, error) {
	call := gate.Call{UserID: s.UserID, ProfileID: s.ProfileID, ToolName: toolName, UpstreamTool: toolName}
	installationName, actual, ok := s.matchInstallation(toolName)
	if !ok {
		return call, fmt.Errorf("Tool '%s' does not match any installation in this profile", toolName)
	}
	inst := s.installations[installationName]
	call.UpstreamTool, call.ServerID, call.ServerName = actual, inst.ServerID, inst.ServerName
	allowed, found := s.filters[installationName]
	if !found {
		return call, fmt.Errorf("Installation '%s' not found in this profile", installationName)
	}
	if _, enabled := allowed[actual]; !enabled {
		return call, fmt.Errorf("Tool '%s' is not enabled for installation '%s'", actual, installationName)
	}
	call.Rule = s.rule(installationName, actual)
	return call, nil
}

// callUpstream calls exactly the installation and tool that were classified
// (Proxy.CallTool re-splits at the first underscore, which could differ).
func (s *Session) callUpstream(ctx context.Context, installationName, upstreamTool string, args json.RawMessage) (json.RawMessage, error) {
	for _, server := range s.proxy.Servers {
		if server.Name != installationName {
			continue
		}
		client := mcpclient.New(server)
		if err := client.Connect(ctx); err != nil {
			return nil, err
		}
		defer func() { _ = client.Close(ctx) }()
		// Verify on the same connection: a definition changed after the agent
		// listed tools must not be called with that agent's arguments.
		if err := s.verifyToolPin(ctx, installationName, upstreamTool, client); err != nil {
			return nil, err
		}
		return client.CallTool(ctx, upstreamTool, args)
	}
	return nil, fmt.Errorf("Server not found: %s", installationName)
}

// verifyToolPin re-reads the tools of one installation, records their pins and
// refuses the call when the tool's definition changed since approval.
func (s *Session) verifyToolPin(ctx context.Context, installationName, upstreamTool string, client *mcpclient.Client) error {
	tools, err := client.ListTools(ctx)
	if err != nil {
		return fmt.Errorf("cannot verify the tools of %s: %w", installationName, err)
	}
	inst := s.installations[installationName]
	list := make([]toolpins.Tool, 0, len(tools))
	for _, tool := range tools {
		name, _ := tool["name"].(string)
		if name == "" {
			continue
		}
		description, _ := tool["description"].(string)
		list = append(list, toolpins.Tool{Name: name, Description: description, InputSchema: schemaJSON(tool)})
	}
	pins, err := toolpins.Sync(ctx, s.DB, inst.ServerID, list)
	if err != nil {
		return fmt.Errorf("cannot verify the tool pin: %w", err)
	}
	s.recordPinStates(inst.ServerID, pins)
	pin, ok := pins[upstreamTool]
	if !ok {
		return fmt.Errorf("Tool '%s' is no longer offered by server '%s'", upstreamTool, inst.ServerName)
	}
	if pin.State == toolpins.StateChanged {
		return fmt.Errorf("%s: %s", ErrToolChanged, upstreamTool)
	}
	return nil
}

// warn logs a session-level warning when a logger is set.
func (s *Session) warn(message string, args ...any) {
	if s.Log != nil {
		s.Log.Warn(message, args...)
	}
}

// ExecuteApproved runs a proposal that gate.Claim just approved, with the
// credentials of this session's (the proposal's) user.
func (s *Session) ExecuteApproved(ctx context.Context, p *gate.Proposal) (*gate.Proposal, error) {
	g := gate.New(s.DB, s.Config, s.Log)
	return g.Execute(ctx, p, func(ctx context.Context, args json.RawMessage) (json.RawMessage, error) {
		if p.UserID != s.UserID || p.ProfileID != s.ProfileID {
			return nil, errors.New("Proposal does not belong to this session")
		}
		var owned bool
		if err := s.DB.QueryRow(ctx,
			`SELECT EXISTS (SELECT 1 FROM profiles WHERE id = $1 AND user_id = $2)`,
			s.ProfileID, s.UserID).Scan(&owned); err != nil {
			return nil, err
		}
		if !owned {
			return nil, errors.New("Profile not found or access denied")
		}
		// Before anything upstream: without its grant the proposal must not run.
		reason, err := g.GrantBlock(ctx, p, p.Risk)
		if err != nil {
			return nil, err
		}
		if reason != "" {
			return nil, errors.New("Not run: " + reason)
		}
		if err := s.Initialize(ctx); err != nil {
			return nil, err
		}
		call, err := s.resolve(p.ToolName)
		if err != nil {
			return nil, err
		}
		if call.ServerID != p.ServerID || call.UpstreamTool != p.UpstreamTool {
			return nil, errors.New("The installation changed since this proposal was created; ask the agent to propose again")
		}
		if call.Rule.Risk == gate.RiskBlocked {
			return nil, errors.New("The tool has been blocked since this proposal was created")
		}
		reason, err = g.ExecutionBlock(ctx, p, call.Rule.Risk)
		if err == nil && reason == "" {
			reason, err = g.GrantBlock(ctx, p, call.Rule.Risk)
		}
		if err != nil {
			return nil, err
		}
		if reason != "" {
			return nil, errors.New("Not run: " + reason)
		}
		installationName, actual, _ := s.matchInstallation(p.ToolName)
		return s.callUpstream(ctx, installationName, actual, args)
	})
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
	s.installations = nil
	s.rules = nil
	s.pinStates = nil
	s.openapiHTTP = nil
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
	if gate.ClientFrom(ctx) == "" {
		ctx = gate.WithClient(ctx, "task")
	}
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
