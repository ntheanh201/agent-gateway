package policy

import (
	"context"

	"mcp-relay/api/internal/database"
)

// Call identifies the parties of a call by id; Build loads what conditions see.
type Call struct {
	Kind      string
	AgentID   string // calling agent, or ""
	UserID    string // acting user, or ""
	ProfileID string // profile of the call, or ""
	TargetID  string // A2A target agent, or ""
	ToolName  string // name as the agent calls it
	ServerID  string
	Risk      string
	Method    string // A2A method
	Args      map[string]any
	TraceID   string
	IP        string
}

// Build loads the agent, user, tool and target of a call.
func (e *Engine) Build(ctx context.Context, c Call) (Input, error) {
	in := Input{
		Kind: c.Kind, Agent: map[string]any{}, User: map[string]any{}, Tool: map[string]any{},
		Args: c.Args, Target: map[string]any{},
		Request: map[string]any{"trace_id": c.TraceID, "ip": c.IP, "profile_id": c.ProfileID, "method": c.Method},
	}
	var err error
	if c.AgentID != "" {
		if in.Agent, err = e.agent(ctx, c.AgentID); err != nil {
			return in, err
		}
		if id, _ := in.Agent["profile_id"].(string); c.ProfileID == "" {
			in.Request["profile_id"] = id
		}
		delete(in.Agent, "profile_id")
	}
	if c.TargetID != "" {
		if in.Target, err = e.agent(ctx, c.TargetID); err != nil {
			return in, err
		}
		delete(in.Target, "profile_id")
	}
	if c.UserID != "" {
		var email string
		var roles []string
		err := e.DB.QueryRow(ctx, `
			SELECT COALESCE(u.email, ''),
			       ARRAY(SELECT r.name FROM user_roles ur JOIN roles r ON r.id = ur.role_id WHERE ur.user_id = u.id AND ur.is_active ORDER BY r.name)
			  FROM users u WHERE u.id = $1`, c.UserID).Scan(&email, &roles)
		if err != nil && !database.IsNoRows(err) {
			return in, err
		}
		list := make([]any, len(roles))
		for i, r := range roles {
			list[i] = r
		}
		in.User = map[string]any{"id": c.UserID, "email": email, "roles": list}
	}
	if c.Kind == KindTool {
		in.Tool = map[string]any{"name": c.ToolName, "server_id": c.ServerID, "risk": c.Risk}
		if c.ServerID != "" {
			var server, description string
			// Discovery stores tool names with or without the server prefix.
			err := e.DB.QueryRow(ctx, `
				SELECT s.name, COALESCE((
				         SELECT t->>'description'
				           FROM jsonb_array_elements(CASE WHEN jsonb_typeof(s.tools_metadata->'tools') = 'array'
				                                          THEN s.tools_metadata->'tools' ELSE '[]'::jsonb END) t
				          WHERE t->>'name' = $2 OR right($2, length(t->>'name') + 1) = '_' || (t->>'name')
				          ORDER BY (t->>'name' = $2) DESC, length(t->>'name') DESC LIMIT 1), '')
				  FROM mcp_servers s WHERE s.id = $1`, c.ServerID, c.ToolName).Scan(&server, &description)
			if err != nil && !database.IsNoRows(err) {
				return in, err
			}
			in.Tool["server"], in.Tool["description"] = server, description
		}
	}
	return in, nil
}

// agent describes an agent; an unknown id yields just the id.
func (e *Engine) agent(ctx context.Context, id string) (map[string]any, error) {
	var name, kind, team, owner, audience, maxRisk, framework, profile string
	err := e.DB.QueryRow(ctx, `
		SELECT a.name, a.kind, COALESCE(to_jsonb(a)->>'team', ''), COALESCE(u.email, ''), a.audience, a.max_risk,
		       COALESCE(to_jsonb(a)->>'framework', ''), COALESCE(a.profile_id::text, '')
		  FROM agents a LEFT JOIN users u ON u.id = a.owner_id
		 WHERE a.id = $1`, id).Scan(&name, &kind, &team, &owner, &audience, &maxRisk, &framework, &profile)
	if database.IsNoRows(err) {
		return map[string]any{"id": id}, nil
	}
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"id": id, "name": name, "kind": kind, "team": team, "owner_email": owner, "audience": audience,
		"max_risk": maxRisk, "framework": framework, "profile_id": profile,
	}, nil
}
