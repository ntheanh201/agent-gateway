package agentapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"mcp-relay/api/internal/gate"
	"mcp-relay/api/internal/httpx"
	"mcp-relay/api/internal/profilemcp"
)

const (
	toolPath        = "/agent/v1/tools/"
	maxReasonLength = 2000
)

var uuidRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

func (h *Handler) proposalsURL() string { return h.Config.CORSOrigin + "/agent/v1/proposals" }

// arguments checks that raw is a JSON object (or empty).
func arguments(w http.ResponseWriter, raw []byte) (json.RawMessage, bool) {
	args, _, err := gate.CanonicalArgs(raw)
	if err != nil {
		badRequest(w, err.Error(), "Send the tool arguments as a JSON object.")
		return nil, false
	}
	return args, true
}

// classify resolves a tool in the acting user's profile and applies the
// effective scopes. Unknown and blocked tools are 404; a tool outside the
// scopes is 403 scope-missing (AAP §14.2). Refused calls are recorded.
func (h *Handler) classify(w http.ResponseWriter, r *http.Request, s *profilemcp.Session, name string, args json.RawMessage) (gate.Call, bool) {
	p := principalFrom(r.Context())
	call, err := s.Inspect(name)
	call.Arguments = args
	if err != nil || call.Rule.Risk == gate.RiskBlocked {
		reason := "the tool is blocked by gateway policy"
		if err != nil {
			reason = err.Error()
		}
		if _, _, err := s.CallToolGated(r.Context(), name, args); h.refused(w, err) {
			return call, false
		}
		notFound(w, reason)
		return call, false
	}
	if violation := p.agent.PolicyViolation(name, call.Rule.Risk); violation != "" {
		// The gate refuses and records the call without running anything.
		if _, _, err := s.CallToolGated(r.Context(), name, args); h.refused(w, err) {
			return call, false
		} else if err != nil {
			h.internal(w, "failed to check the call", err)
			return call, false
		}
		scope := "tool:" + name
		if strings.HasPrefix(violation, "exceeds") {
			scope = "risk:" + call.Rule.Risk
		}
		maxRisk, tools, _ := p.agent.Scopes()
		httpx.Problem(w, http.StatusForbidden, httpx.ProblemScopeMissing, "Scope missing",
			"tool "+name+" "+violation,
			"Ask the user to grant this scope in the portal, or do without this operation.",
			map[string]any{"scope": scope, "max_risk": maxRisk, "allowed_tools": tools, "portal_url": h.portalURL()})
		return call, false
	}
	return call, true
}

// tool is a direct call of one operation. Reads run; writes and destructive
// operations need a Proposal (AAP §9.3, §9.4).
func (h *Handler) tool(w http.ResponseWriter, r *http.Request) {
	name := chiParam(r, "name")
	raw, err := io.ReadAll(io.LimitReader(r.Body, httpx.MaxJSONBodyBytes+1))
	if err != nil || len(raw) > httpx.MaxJSONBodyBytes {
		badRequest(w, "the request body is too large or unreadable", "Send smaller arguments.")
		return
	}
	args, ok := arguments(w, raw)
	if !ok {
		return
	}
	s, _, ok := h.session(w, r)
	if !ok {
		return
	}
	defer func() { _ = s.Close(context.Background()) }()
	call, ok := h.classify(w, r, s, name, args)
	if !ok {
		return
	}
	if call.Rule.Risk != gate.RiskRead {
		if err := s.Gate().Refuse(r.Context(), call, "direct "+call.Rule.Risk+" call: a proposal is required"); h.refused(w, err) {
			return
		} else if err != nil {
			h.internal(w, "failed to record the call", err)
			return
		}
		httpx.Problem(w, http.StatusForbidden, httpx.ProblemConfirmationRequired, "Confirmation required",
			name+" is a "+call.Rule.Risk+" operation and needs the user's approval",
			`Send a Proposal: POST proposals_url with {"method":"POST","path":"`+toolPath+name+`","body":{…}}.`,
			map[string]any{"proposals_url": h.proposalsURL(), "risk": call.Rule.Risk})
		return
	}
	result, outcome, err := s.CallToolGated(r.Context(), name, args)
	if h.refused(w, err) {
		return
	}
	if err != nil {
		httpx.Problem(w, http.StatusBadGateway, httpx.ProblemInternal, "Upstream error", err.Error(),
			"Retry later.", nil)
		return
	}
	h.auditCall(r, name, outcome, result)
	switch outcome.Decision {
	case gate.DecisionAllowed:
		httpx.JSON(w, http.StatusOK, map[string]any{"result": result})
	case gate.DecisionProposal:
		// An access policy asks for approval, or the risk policy changed
		// between classification and the call.
		httpx.Problem(w, http.StatusForbidden, httpx.ProblemConfirmationRequired, "Confirmation required",
			"the operation needs the user's approval", "A Proposal was created; see proposal.",
			map[string]any{"proposals_url": h.proposalsURL(), "proposal": outcome.Proposal})
	default:
		httpx.Problem(w, http.StatusForbidden, httpx.ProblemForbidden, "Blocked", resultMessage(result),
			"Change the request; the gateway will refuse it again as it is.", nil)
	}
}

// resultMessage is the text of a refusal the gate rendered as a tool result.
func resultMessage(raw json.RawMessage) string {
	return profilemcp.FormatToolResult(raw)
}

// createProposal stores the exact request an agent wants to run (AAP §10.1).
// The effect text is rendered by the gateway from the stored request; anything
// else the agent sends, apart from reason, is ignored.
func (h *Handler) createProposal(w http.ResponseWriter, r *http.Request) {
	const hint = `Send {"method":"POST","path":"/agent/v1/tools/{name}","body":{…},"reason":"…"}.`
	var body struct {
		Method string          `json:"method"`
		Path   string          `json:"path"`
		Body   json.RawMessage `json:"body"`
		Reason string          `json:"reason"`
	}
	if err := httpx.DecodeJSON(r, &body); err != nil {
		badRequest(w, "the body must be a JSON object", hint)
		return
	}
	escaped, ok := strings.CutPrefix(body.Path, toolPath)
	name, err := url.PathUnescape(escaped)
	if body.Method != http.MethodPost || !ok || err != nil || name == "" || strings.ContainsAny(escaped, "/?#") {
		badRequest(w, "method and path must name a tool operation", hint)
		return
	}
	if len([]rune(body.Reason)) > maxReasonLength {
		badRequest(w, "reason is longer than 2000 characters", hint)
		return
	}
	args, ok := arguments(w, body.Body)
	if !ok {
		return
	}
	s, _, ok := h.session(w, r)
	if !ok {
		return
	}
	defer func() { _ = s.Close(context.Background()) }()
	call, ok := h.classify(w, r, s, name, args)
	if !ok {
		return
	}
	if call.Rule.Risk == gate.RiskRead {
		// A read only takes a Proposal when an access policy asks for one.
		needed, err := s.Gate().RequiresApproval(r.Context(), call)
		if err != nil {
			h.internal(w, "failed to check the call", err)
			return
		}
		if !needed {
			badRequest(w, name+" is a read operation", "Call it directly: POST "+toolPath+name+".")
			return
		}
	}
	result, outcome, err := s.CallToolReasoned(r.Context(), name, args, body.Reason)
	if h.refused(w, err) {
		return
	}
	if err != nil {
		h.internal(w, "failed to create the proposal", err)
		return
	}
	if outcome.Decision != gate.DecisionProposal || outcome.Proposal == nil {
		badRequest(w, resultMessage(result), "Change the request; the gateway will refuse it again as it is.")
		return
	}
	w.Header().Set("Location", h.proposalsURL()+"/"+outcome.Proposal.ID)
	httpx.JSON(w, http.StatusCreated, outcome.Proposal)
}

// getProposal shows one of the agent's own proposals for the acting user.
func (h *Handler) getProposal(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r.Context())
	if !h.admitRequest(w, p.agent) {
		return
	}
	id := chiParam(r, "id")
	var proposal *gate.Proposal
	if uuidRe.MatchString(id) {
		found, err := gate.New(h.DB, h.Config, h.Log).Get(r.Context(), id)
		if err != nil && !errors.Is(err, gate.ErrNotFound) {
			h.internal(w, "failed to fetch the proposal", err)
			return
		}
		proposal = found
	}
	if proposal == nil || proposal.AgentID == nil || *proposal.AgentID != p.agent.ID || proposal.UserID != p.userID {
		httpx.Problem(w, http.StatusNotFound, httpx.ProblemNotFound, "Not Found", "no such proposal",
			"Use the id returned when the Proposal was created, with the same Act-For.", nil)
		return
	}
	httpx.JSON(w, http.StatusOK, proposal)
}
