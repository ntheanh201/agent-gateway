package gatewaygraph

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"mcp-relay/api/internal/httpx"
)

// Node kinds.
const (
	nodeAgent         = "agent"
	nodeExternalAgent = "external_agent"
	nodeServer        = "mcp_server"
	nodeTool          = "tool"
	nodeModel         = "model"
	nodeAIGW          = "aigw"
	nodeEndpoint      = "llm_endpoint"
)

// Edge kinds.
const (
	edgeA2A      = "a2a"
	edgeMCP      = "mcp"
	edgeLLM      = "llm"
	edgeDeclared = "declared"
)

// unresolved stands for calls of tools no installation matched.
const unresolved = "(unresolved)"

// isProtocolMethod reports MCP protocol requests recorded as gateway events
// (e.g. a session refused by the kill switch), which are not tool calls.
func isProtocolMethod(name string) bool {
	switch name {
	case "", "initialize", "ping":
		return true
	}
	return strings.Contains(name, "/") // tools/list, notifications/initialized, …
}

type node struct {
	ID       string         `json:"id"`
	Kind     string         `json:"kind"`
	Label    string         `json:"label"`
	Status   *string        `json:"status"`
	Team     *string        `json:"team"`
	Governed bool           `json:"governed"`
	Meta     map[string]any `json:"meta"`
}

type counts struct {
	Calls       int64    `json:"calls"`
	Allowed     int64    `json:"allowed"`
	Proposals   int64    `json:"proposals"`
	Blocked     int64    `json:"blocked"`
	RateLimited int64    `json:"rate_limited"`
	Errors      int64    `json:"errors"`
	Tokens      int64    `json:"tokens"`
	SpendUSD    float64  `json:"spend_usd"`
	P50MS       *float64 `json:"p50_ms"`
}

type edge struct {
	ID     string `json:"id"`
	Source string `json:"source"`
	Target string `json:"target"`
	Kind   string `json:"kind"`
	counts
	Governed bool           `json:"governed"`
	Meta     map[string]any `json:"meta,omitempty"` // declared edges: what the owner wrote
}

type builder struct {
	nodes map[string]*node
	edges map[string]*edge
}

func (b *builder) node(n node) *node {
	if have := b.nodes[n.ID]; have != nil {
		have.Governed = have.Governed || n.Governed
		return have
	}
	if n.Meta == nil {
		n.Meta = map[string]any{}
	}
	b.nodes[n.ID] = &n
	return &n
}

func (b *builder) edge(kind, source, target string, c counts, governed bool) *edge {
	id := kind + ":" + source + ">" + target
	if e := b.edges[id]; e != nil {
		return e
	}
	e := &edge{ID: id, Source: source, Target: target, Kind: kind, counts: c, Governed: governed}
	b.edges[id] = e
	return e
}

type agentRow struct {
	ID, Name, Kind, Status, OwnerID, OwnerEmail, Audience, MaxRisk string
	Team, Framework, Description, Endpoint                         *string
	Declared                                                       []byte
}

// declared is agents.declared, written by the agent's owner.
type declared struct {
	LLM []struct {
		Name     string `json:"name"`
		Model    string `json:"model"`
		Endpoint string `json:"endpoint"`
		Via      string `json:"via"`
	} `json:"llm"`
	MCP []struct {
		Name string `json:"name"`
		URL  string `json:"url"`
		Via  string `json:"via"`
	} `json:"mcp"`
}

type connectionRow struct {
	ID, Name, BaseURL string
	PublicBaseURL     *string
	Enabled           bool
}

type serverRow struct {
	ID, Name, Status string
}

// graphData is everything the graph is built from.
type graphData struct {
	agents      []agentRow
	servers     []serverRow
	connections []connectionRow
	keys        []struct{ AgentID, ConnectionID, State string }
}

func query[T any](ctx context.Context, h *Handler, sql string, args ...any) ([]T, error) {
	rows, err := h.DB.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[T])
}

// mine is the SQL condition "this agent id belongs to the viewer" ($2, $3).
func mine(column string) string {
	return column + ` IN (SELECT id FROM agents WHERE owner_id = $3)`
}

func (h *Handler) graph(w http.ResponseWriter, r *http.Request) {
	v, ok := h.viewer(w, r)
	if !ok {
		return
	}
	name, since, ok := window(w, r)
	if !ok {
		return
	}
	b, err := h.build(r.Context(), v, since)
	if err != nil {
		h.fail(r.Context(), w, "Failed to build the gateway graph", err)
		return
	}
	nodes := make([]*node, 0, len(b.nodes))
	for _, n := range b.nodes {
		nodes = append(nodes, n)
	}
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].ID < nodes[j].ID })
	edges := make([]*edge, 0, len(b.edges))
	for _, e := range b.edges {
		edges = append(edges, e)
	}
	sort.Slice(edges, func(i, j int) bool { return edges[i].ID < edges[j].ID })
	httpx.JSON(w, http.StatusOK, map[string]any{"window": name, "nodes": nodes, "edges": edges})
}

const countColumns = `count(*),
	count(*) FILTER (WHERE decision IN ('allowed', 'executed')),
	count(*) FILTER (WHERE decision = 'proposal'),
	count(*) FILTER (WHERE decision = 'blocked'),
	count(*) FILTER (WHERE decision = 'rate_limited'),
	count(*) FILTER (WHERE decision = 'error'),
	percentile_cont(0.5) WITHIN GROUP (ORDER BY latency_ms)`

func (h *Handler) build(ctx context.Context, v viewer, since time.Time) (*builder, error) {
	var data graphData
	var err error
	if data.agents, err = query[agentRow](ctx, h, `
		SELECT a.id::text, a.name, a.kind, a.status, a.owner_id::text, COALESCE(u.email, ''), a.audience, a.max_risk,
		       a.team, a.framework, a.description, a.endpoint_url, a.declared
		  FROM agents a LEFT JOIN users u ON u.id = a.owner_id`); err != nil {
		return nil, err
	}
	if data.servers, err = query[serverRow](ctx, h,
		`SELECT id::text, name, status FROM mcp_servers ORDER BY created_at`); err != nil {
		return nil, err
	}
	if data.connections, err = query[connectionRow](ctx, h,
		`SELECT id::text, name, base_url, public_base_url, enabled FROM aigw_connections ORDER BY created_at`); err != nil {
		return nil, err
	}
	if data.keys, err = query[struct{ AgentID, ConnectionID, State string }](ctx, h,
		`SELECT agent_id::text, connection_id::text, state FROM agent_llm_keys WHERE state IN ('active', 'blocked')`); err != nil {
		return nil, err
	}

	b := &builder{nodes: map[string]*node{}, edges: map[string]*edge{}}
	agentsByID := map[string]*agentRow{}
	for i := range data.agents {
		agentsByID[data.agents[i].ID] = &data.agents[i]
	}
	own := func(id string) bool { a := agentsByID[id]; return a != nil && a.OwnerID == v.userID }

	agentNode := func(id string, measured bool) string {
		nodeID := "agent:" + id
		a := agentsByID[id]
		if a == nil {
			b.node(node{ID: nodeID, Kind: nodeAgent, Label: "Deleted agent", Status: new("deleted"), Governed: true})
			return nodeID
		}
		kind, governed := nodeAgent, true
		if a.Kind == "external" {
			kind = nodeExternalAgent
			// Governed when the gateway stands in front of it, or measured it.
			governed = measured || (a.Status == "active" && deref(a.Endpoint) != "")
		}
		meta := map[string]any{"agent_id": a.ID, "mine": a.OwnerID == v.userID, "framework": a.Framework}
		// A neighbour shows only what is needed to name it.
		if v.all || a.OwnerID == v.userID {
			meta["description"] = a.Description
			meta["owner_email"] = a.OwnerEmail
			meta["audience"] = a.Audience
			meta["max_risk"] = a.MaxRisk
			if e := deref(a.Endpoint); e != "" {
				meta["endpoint_url"] = safeURL(e)
			}
		}
		b.node(node{ID: nodeID, Kind: kind, Label: a.Name, Status: &a.Status, Team: a.Team, Governed: governed, Meta: meta})
		return nodeID
	}
	serverNode := func(name string, governed bool) string {
		id := "server:" + name
		n := node{ID: id, Kind: nodeServer, Label: name, Governed: governed}
		for _, s := range data.servers {
			if s.Name == name {
				status := s.Status
				n.Status, n.Governed = &status, true
				n.Meta = map[string]any{"server_id": s.ID}
				break
			}
		}
		b.node(n)
		return id
	}
	aigwNode := func(connectionID string) string {
		id := "aigw:" + connectionID
		n := node{ID: id, Kind: nodeAIGW, Label: "Unknown AIGW", Governed: true}
		for _, c := range data.connections {
			if c.ID == connectionID {
				status := "enabled"
				if !c.Enabled {
					status = "disabled"
				}
				n.Label, n.Status = c.Name, &status
				n.Meta = map[string]any{"connection_id": c.ID}
				if v.all {
					base := c.BaseURL
					if p := deref(c.PublicBaseURL); p != "" {
						base = p
					}
					n.Meta["base_url"] = safeURL(base)
				}
				break
			}
		}
		b.node(n)
		return id
	}

	// Every agent of the viewer is on the map, with or without traffic.
	for _, a := range data.agents {
		if (v.all || a.OwnerID == v.userID) && a.Status != "revoked" {
			agentNode(a.ID, false)
		}
	}

	args := []any{since, v.all, v.userID}

	// Agent to agent.
	type a2aRow struct {
		Caller, Target                                        string
		Calls, Allowed, Proposals, Blocked, RateLimited, Errs int64
		P50                                                   *float64
	}
	a2a, err := query[a2aRow](ctx, h, `
		SELECT caller_agent_id::text, target_agent_id::text, `+countColumns+`
		  FROM a2a_calls
		 WHERE started_at >= $1 AND caller_agent_id IS NOT NULL AND target_agent_id IS NOT NULL
		   AND ($2 OR `+mine("caller_agent_id")+` OR `+mine("target_agent_id")+`)
		 GROUP BY 1, 2`, args...)
	if err != nil {
		return nil, err
	}
	for _, c := range a2a {
		source, target := agentNode(c.Caller, true), agentNode(c.Target, true)
		b.edge(edgeA2A, source, target, counts{Calls: c.Calls, Allowed: c.Allowed, Proposals: c.Proposals,
			Blocked: c.Blocked, RateLimited: c.RateLimited, Errors: c.Errs, P50MS: c.P50}, true)
	}

	// Agent to MCP server, and server to tool.
	type mcpRow struct {
		ToTool                                                bool
		AgentID, Server, Tool                                 *string
		Calls, Allowed, Proposals, Blocked, RateLimited, Errs int64
		P50                                                   *float64
	}
	mcp, err := query[mcpRow](ctx, h, `
		WITH ev AS (
			SELECT e.agent_id::text AS agent_id, COALESCE(s.name, '`+unresolved+`') AS server,
			       -- the upstream name: the installation prefix differs between profiles
			       COALESCE(substr(e.tool_name, length(ps.name) + 2), e.tool_name) AS tool,
			       e.decision, e.latency_ms
			  FROM gateway_events e
			  LEFT JOIN mcp_servers s ON s.id = e.server_id
			  LEFT JOIN LATERAL (
			       SELECT p.name FROM profile_servers p
			        WHERE p.profile_id = e.profile_id AND p.server_id = e.server_id
			          AND starts_with(e.tool_name, p.name || '_')
			        ORDER BY length(p.name) DESC LIMIT 1) ps ON true
			 WHERE e.ts >= $1 AND e.agent_id IS NOT NULL AND ($2 OR `+mine("e.agent_id")+`)
		)
		SELECT GROUPING(agent_id) = 1, agent_id, server, tool, `+countColumns+`
		  FROM ev GROUP BY GROUPING SETS ((agent_id, server), (server, tool))`, args...)
	if err != nil {
		return nil, err
	}
	for _, c := range mcp {
		server := serverNode(deref(c.Server), true)
		total := counts{Calls: c.Calls, Allowed: c.Allowed, Proposals: c.Proposals,
			Blocked: c.Blocked, RateLimited: c.RateLimited, Errors: c.Errs, P50MS: c.P50}
		if !c.ToTool {
			b.edge(edgeMCP, agentNode(deref(c.AgentID), true), server, total, true)
			continue
		}
		if isProtocolMethod(deref(c.Tool)) {
			// initialize, tools/list, ping…: an MCP request refused before any tool
			// was chosen. It counts on the agent→server edge, but it is not a tool.
			continue
		}
		tool := "tool:" + deref(c.Server) + "/" + deref(c.Tool)
		b.node(node{ID: tool, Kind: nodeTool, Label: deref(c.Tool), Governed: true,
			Meta: map[string]any{"server": deref(c.Server)}})
		b.edge(edgeMCP, server, tool, total, true)
	}

	// Agent to AIGW, and AIGW to model.
	type llmRow struct {
		ToModel                      bool
		AgentID, Connection, Model   *string
		Calls, Allowed, Errs, Tokens int64
		Spend                        float64
		P50                          *float64
	}
	llm, err := query[llmRow](ctx, h, `
		WITH c AS (
			SELECT l.agent_id::text AS agent_id,
			       COALESCE(k.connection_id, a.llm_connection_id, old.connection_id)::text AS connection,
			       COALESCE(NULLIF(l.model, ''), 'unknown') AS model,
			       l.status, l.prompt_tokens + l.completion_tokens AS tokens, l.spend_usd, l.duration_ms
			  FROM llm_calls l
			  LEFT JOIN agents a ON a.id = l.agent_id
			  LEFT JOIN agent_llm_keys k ON k.agent_id = l.agent_id
			  LEFT JOIN LATERAL (
			       SELECT r.connection_id FROM llm_retired_keys r WHERE r.agent_id = l.agent_id
			        ORDER BY r.retired_at DESC LIMIT 1) old ON true
			 WHERE l.started_at >= $1 AND ($2 OR `+mine("l.agent_id")+`)
		)
		SELECT GROUPING(agent_id) = 1, agent_id, connection, model, count(*),
		       count(*) FILTER (WHERE status = 'success'), count(*) FILTER (WHERE status <> 'success'),
		       COALESCE(sum(tokens), 0)::bigint, COALESCE(sum(spend_usd), 0)::float8,
		       percentile_cont(0.5) WITHIN GROUP (ORDER BY duration_ms)
		  FROM c GROUP BY GROUPING SETS ((agent_id, connection), (connection, model))`, args...)
	if err != nil {
		return nil, err
	}
	for _, c := range llm {
		connection := deref(c.Connection)
		if connection == "" {
			connection = "unknown"
		}
		gw := aigwNode(connection)
		total := counts{Calls: c.Calls, Allowed: c.Allowed, Errors: c.Errs, Tokens: c.Tokens, SpendUSD: c.Spend, P50MS: c.P50}
		if !c.ToModel {
			b.edge(edgeLLM, agentNode(deref(c.AgentID), true), gw, total, true)
			continue
		}
		model := "model:" + connection + "/" + deref(c.Model)
		b.node(node{ID: model, Kind: nodeModel, Label: deref(c.Model), Governed: true,
			Meta: map[string]any{"connection_id": connection}})
		b.edge(edgeLLM, gw, model, total, true)
	}
	// An issued LLM key is a governed route, used or not.
	for _, k := range data.keys {
		if a := agentsByID[k.AgentID]; a != nil && a.Status != "revoked" && (v.all || own(k.AgentID)) {
			b.edge(edgeLLM, agentNode(k.AgentID, false), aigwNode(k.ConnectionID), counts{}, true)
		}
	}

	// What owners declared. A route through the gateway that is already on the
	// map is not repeated; a direct one is always shown, as it is not governed.
	for _, a := range data.agents {
		if a.Status == "revoked" || !(v.all || a.OwnerID == v.userID) {
			continue
		}
		var d declared
		if len(a.Declared) == 0 || json.Unmarshal(a.Declared, &d) != nil {
			continue
		}
		source := "agent:" + a.ID
		declare := func(target string, measuredKind string, direct bool, meta map[string]any) {
			if !direct {
				if m := b.edges[measuredKind+":"+source+">"+target]; m != nil {
					return
				}
			}
			e := b.edge(edgeDeclared, source, target, counts{}, false)
			if e.Meta == nil {
				e.Meta = meta
			} else if model, _ := meta["model"].(string); model != "" {
				models, _ := e.Meta["models"].([]string)
				if !slices.Contains(models, model) {
					e.Meta["models"] = append(models, model)
				}
			}
		}
		for _, m := range d.MCP {
			name := strings.TrimSpace(m.Name)
			if name == "" {
				name = safeURL(m.URL)
			}
			if name == "" {
				continue
			}
			for _, s := range data.servers {
				if strings.EqualFold(s.Name, name) {
					name = s.Name
					break
				}
			}
			direct := m.Via != "gateway"
			meta := map[string]any{"type": "mcp", "via": via(direct, "gateway")}
			if m.URL != "" {
				meta["url"] = safeURL(m.URL)
			}
			declare(serverNode(name, false), edgeMCP, direct, meta)
		}
		for _, l := range d.LLM {
			endpoint := safeURL(l.Endpoint)
			direct := l.Via != "aigw"
			target := ""
			if !direct {
				// The connection the declaration names, else the agent's own.
				for _, c := range data.connections {
					if strings.EqualFold(c.Name, l.Name) || (endpoint != "" &&
						(sameURL(endpoint, c.BaseURL) || sameURL(endpoint, deref(c.PublicBaseURL)))) {
						target = aigwNode(c.ID)
						break
					}
				}
				if target == "" {
					for _, k := range data.keys {
						if k.AgentID == a.ID {
							target = aigwNode(k.ConnectionID)
						}
					}
				}
			}
			if target == "" {
				key := first(endpoint, strings.TrimSpace(l.Name), strings.TrimSpace(l.Model))
				if key == "" {
					continue
				}
				target = "llm:" + key
				b.node(node{ID: target, Kind: nodeEndpoint, Label: first(strings.TrimSpace(l.Name), key),
					Meta: map[string]any{"endpoint": endpoint}})
			}
			meta := map[string]any{"type": "llm", "via": via(direct, "aigw"), "name": l.Name}
			if l.Model != "" {
				meta["model"], meta["models"] = l.Model, []string{l.Model}
			}
			declare(target, edgeLLM, direct, meta)
		}
	}
	return b, nil
}

func via(direct bool, governed string) string {
	if direct {
		return "direct"
	}
	return governed
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func first(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// safeURL drops what may carry a credential: user info, query and fragment.
func safeURL(s string) string {
	s = strings.TrimSpace(s)
	u, err := url.Parse(s)
	if err != nil {
		return ""
	}
	u.User, u.RawQuery, u.Fragment, u.ForceQuery = nil, "", "", false
	if u.Host == "" && strings.Contains(s, "@") {
		return "" // user:password@host without a scheme
	}
	return strings.TrimRight(u.String(), "/")
}

func sameURL(a, b string) bool {
	trim := func(s string) string { return strings.TrimSuffix(strings.TrimRight(safeURL(s), "/"), "/v1") }
	return b != "" && strings.EqualFold(trim(a), trim(b))
}
