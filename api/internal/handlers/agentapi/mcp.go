package agentapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"mcp-relay/api/internal/agents"
	"mcp-relay/api/internal/audit"
	"mcp-relay/api/internal/gate"
	"mcp-relay/api/internal/httpx"
)

const protocolVersion = "2025-06-18"

// mcpNoStream answers the optional parts of Streamable HTTP this server does
// not offer: a server-initiated stream and session termination.
func mcpNoStream(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Allow", "POST")
	httpx.Problem(w, http.StatusMethodNotAllowed, httpx.ProblemBadRequest, "Method Not Allowed",
		"the MCP endpoint only accepts POST", "POST a JSON-RPC message.", nil)
}

type rpcRequest struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

func rpcID(id json.RawMessage) any {
	if len(id) == 0 {
		return nil
	}
	return id
}

func rpcResult(w http.ResponseWriter, id json.RawMessage, result any) {
	httpx.JSON(w, http.StatusOK, map[string]any{"jsonrpc": "2.0", "id": rpcID(id), "result": result})
}

func rpcError(w http.ResponseWriter, id json.RawMessage, code int, message string) {
	httpx.JSON(w, http.StatusOK, map[string]any{
		"jsonrpc": "2.0", "id": rpcID(id), "error": map[string]any{"code": code, "message": message},
	})
}

// mcp is the MCP server of the agent API (AAP §17.2): the profile comes from
// the acting user's grant, and the same keys, scopes and risk classes apply. A
// write or destructive tool returns a Proposal.
func (h *Handler) mcp(w http.ResponseWriter, r *http.Request) {
	var message rpcRequest
	if err := httpx.DecodeJSON(r, &message); err != nil {
		badRequest(w, "the body must be a JSON-RPC message", "POST one JSON-RPC 2.0 request.")
		return
	}
	if len(message.ID) == 0 {
		w.WriteHeader(http.StatusAccepted) // notifications
		return
	}
	p := principalFrom(r.Context())
	if message.Method != "tools/call" && !h.admitRequest(w, p.agent) {
		return
	}
	switch message.Method {
	case "initialize", "tools/list", "tools/call":
	case "ping":
		rpcResult(w, message.ID, map[string]any{})
		return
	default:
		rpcError(w, message.ID, -32601, "Method not found: "+message.Method)
		return
	}
	session, profileName, ok := h.session(w, r)
	if !ok {
		return
	}
	defer func() { _ = session.Close(context.Background()) }()

	switch message.Method {
	case "initialize":
		rpcResult(w, message.ID, map[string]any{
			"protocolVersion": protocolVersion,
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
			"serverInfo":      map[string]any{"name": "mcp-relay-profile-" + profileName, "version": "1.0.0"},
		})
	case "tools/list":
		tools, err := session.ListTools(r.Context())
		if h.refused(w, err) {
			return
		}
		if err != nil {
			h.internal(w, "failed to list tools", err)
			return
		}
		rpcResult(w, message.ID, map[string]any{"tools": tools})
	case "tools/call":
		var params struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		_ = json.Unmarshal(message.Params, &params)
		result, outcome, err := session.CallToolGated(r.Context(), params.Name, params.Arguments)
		if h.refused(w, err) {
			return
		}
		if err != nil {
			rpcError(w, message.ID, -32602, err.Error())
			return
		}
		h.auditCall(r, params.Name, outcome, result)
		rpcResult(w, message.ID, result)
	}
}

// refused writes the problem for a rate limit or a refused caller.
func (h *Handler) refused(w http.ResponseWriter, err error) bool {
	var (
		limited *gate.RateLimitError
		denial  *agents.Denial
	)
	switch {
	case errors.As(err, &limited):
		rateLimited(w, limited.Message, limited.RetryAfterSeconds())
	case errors.As(err, &denial):
		disabled(w, denial.Message)
	default:
		return false
	}
	return true
}

// auditCall records a tool call (AAP §16.1). Proposals are audited by the gate.
func (h *Handler) auditCall(r *http.Request, tool string, outcome gate.Outcome, result json.RawMessage) {
	if h.Audit == nil || outcome.Decision == gate.DecisionProposal {
		return
	}
	p := principalFrom(r.Context())
	var failed struct {
		IsError bool `json:"isError"`
	}
	_ = json.Unmarshal(result, &failed)
	maxRisk, _, _ := p.agent.Scopes()
	details := map[string]any{
		"profile_id": p.profileID, "tool_name": tool, "agent_id": p.agent.ID, "via": "agent_api",
		"gateway_decision": outcome.Decision, "risk": outcome.Risk, "max_risk": maxRisk,
		"execution_successful": outcome.Decision == gate.DecisionAllowed && !failed.IsError,
		"trace_id":             traceID(r),
	}
	if p.agent.GrantID != "" {
		details["grant_id"] = p.agent.GrantID
	}
	if err := h.Audit.Log(context.WithoutCancel(r.Context()), audit.EventToolCallExecuted, p.userID, details); err != nil && h.Log != nil {
		h.Log.Error("failed to write audit event", "event", audit.EventToolCallExecuted, "error", err)
	}
}
