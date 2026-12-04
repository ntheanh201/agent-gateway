// Package a2aproxy is the A2A face of the gateway: agents call other agents at
// /a2a/{agentName} with their agt_ key. The gateway decides who may call whom,
// applies the caller's limits, inspects what passes, forwards the request with
// the target's own credential and trace context, and records every call.
//
// JSON-RPC is passed through without renaming methods (A2A 1.0 and 0.3), and
// so are the HTTP+JSON message and task paths.
package a2aproxy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"mcp-relay/api/internal/a2a"
	"mcp-relay/api/internal/agents"
	"mcp-relay/api/internal/audit"
	"mcp-relay/api/internal/config"
	"mcp-relay/api/internal/database"
	"mcp-relay/api/internal/guard"
	"mcp-relay/api/internal/guardrails"
	"mcp-relay/api/internal/httpx"
	"mcp-relay/api/internal/policy"
	"mcp-relay/api/internal/security"
	"mcp-relay/api/internal/tracectx"
)

const (
	maxRequestBytes  = 1 << 20
	maxResponseBytes = 8 << 20
	maxIDLength      = 512
)

// Timeouts of a forwarded call.
const (
	callTimeout   = 2 * time.Minute // a call answered in one response, or the wait for a stream to start
	streamTimeout = 30 * time.Minute
)

// recheckInterval is how often an open stream re-reads the kill switch, both
// agents and the permission.
const recheckInterval = time.Second

// Handler serves the /a2a routes.
type Handler struct {
	DB     *database.DB
	Config *config.Config
	Audit  *audit.Service
	Log    *slog.Logger

	Guardrails *guardrails.Chain

	client *http.Client
}

// New builds the handler.
func New(db *database.DB, cfg *config.Config, auditor *audit.Service, log *slog.Logger) *Handler {
	h := &Handler{DB: db, Config: cfg, Audit: auditor, Log: log, Guardrails: guardrails.New(db, cfg.IronSecret, log)}
	h.client = &http.Client{
		Transport: a2a.NewTransport(func() []string { return h.Config.A2AAllowInternalHosts }),
		// A redirect would send the request, and the target's token, elsewhere.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return h
}

// Register mounts the routes.
func (h *Handler) Register(r chi.Router) {
	r.Get("/a2a/{agentName}"+a2a.WellKnownPath, h.card)
	traced := r.With(tracectx.Middleware)
	traced.Post("/a2a/{agentName}", h.serve)
	traced.Post("/a2a/{agentName}/*", h.serve)
	traced.Get("/a2a/{agentName}/*", h.serve)
}

func param(r *http.Request, name string) string {
	v := chi.URLParam(r, name)
	if r.URL.RawPath != "" { // chi then matched, and returns, the escaped form
		if decoded, err := url.PathUnescape(v); err == nil {
			return decoded
		}
	}
	return v
}

// target is the called agent.
type target struct {
	ID, Name, Kind, Status, Endpoint, Callers, tokenEnc string
	card                                                []byte
}

func (h *Handler) loadTarget(ctx context.Context, name string) (*target, error) {
	t := &target{}
	err := h.DB.QueryRow(ctx, `
		SELECT id::text, name, kind, status, COALESCE(endpoint_url, ''), a2a_callers, COALESCE(upstream_auth_enc, ''), agent_card
		  FROM agents WHERE name = $1`, name).
		Scan(&t.ID, &t.Name, &t.Kind, &t.Status, &t.Endpoint, &t.Callers, &t.tokenEnc, &t.card)
	if database.IsNoRows(err) {
		return nil, nil
	}
	return t, err
}

// card serves the agent's card rewritten to point at the gateway. Like any
// well-known card it needs no credential; calling does.
func (h *Handler) card(w http.ResponseWriter, r *http.Request) {
	t, err := h.loadTarget(r.Context(), param(r, "agentName"))
	if err != nil {
		h.logError("failed to load the agent", err)
		httpx.Problem(w, http.StatusInternalServerError, httpx.ProblemInternal, "Internal Server Error", "", "", nil)
		return
	}
	if t == nil || t.Kind != agents.KindExternal || t.Status != agents.StatusActive || len(t.card) == 0 {
		httpx.Problem(w, http.StatusNotFound, httpx.ProblemNotFound, "Not Found",
			"no active external agent with a fetched card has this name", "", nil)
		return
	}
	doc, err := a2a.Rewrite(t.card, h.Config.CORSOrigin+"/a2a/"+url.PathEscape(t.Name))
	if err != nil {
		h.logError("failed to rewrite the agent card", err)
		httpx.Problem(w, http.StatusInternalServerError, httpx.ProblemInternal, "Internal Server Error", "", "", nil)
		return
	}
	w.Header().Set("Cache-Control", "no-cache")
	httpx.JSON(w, http.StatusOK, doc)
}

func (h *Handler) logError(message string, err error) {
	if h.Log != nil {
		h.Log.Error(message, "error", err)
	}
}

// ---------------------------------------------------------------------------
// One call
// ---------------------------------------------------------------------------

type call struct {
	w       http.ResponseWriter
	r       *http.Request
	rpc     bool
	id      json.RawMessage // JSON-RPC request id
	method  string          // recorded: JSON-RPC method or HTTP+JSON path
	op      operation
	span    tracectx.Span
	started time.Time

	key    *agents.KeyAuth
	target *target

	body     []byte         // forwarded
	params   map[string]any // JSON-RPC params, or the HTTP+JSON body
	path     string         // HTTP+JSON path under the endpoint
	pathTask string

	rowID                    string
	taskID, contextID, state string
	findings                 []guard.Finding
	policy                   *policy.Decision // nil: refused before the policies
}

func (h *Handler) serve(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	span, ok := tracectx.From(r.Context())
	if !ok {
		span = tracectx.FromRequest(r)
	}
	path := chi.URLParam(r, "*")
	c := &call{w: w, r: r, span: span, started: time.Now(), rpc: path == "" && r.Method == http.MethodPost}

	var raw []byte
	var readErr error
	if r.Method == http.MethodPost {
		raw, readErr = io.ReadAll(io.LimitReader(r.Body, maxRequestBytes+1))
		if len(raw) > maxRequestBytes {
			readErr = errors.New("too large")
		}
	}
	var parsed any
	if readErr == nil && len(bytes.TrimSpace(raw)) > 0 {
		parsed, readErr = decode(raw)
	}
	object, isObject := parsed.(map[string]any)

	var invalid *refusal
	if c.rpc {
		method, _ := object["method"].(string)
		if id, ok := object["id"]; ok {
			c.id, _ = encode(id)
		}
		c.method = clip(method, 100)
		c.op = rpcMethods[method]
		switch {
		case readErr != nil:
			invalid = parseError
		case !isObject || method == "" || object["jsonrpc"] != "2.0":
			invalid = invalidRequest
		case c.op == opUnknown:
			invalid = methodNotFound
		}
		if params, ok := object["params"]; ok && params != nil {
			if c.params, ok = params.(map[string]any); !ok && invalid == nil {
				invalid = invalidRequest
			}
		}
	} else {
		c.op, c.path, c.method, c.pathTask = restOperation(r.Method, path, r.URL.RawPath != "")
		switch {
		case c.op == opUnknown:
			invalid = methodNotFound
		case readErr != nil || (parsed != nil && !isObject):
			invalid = parseError
		}
		c.params = object
	}
	// What is inspected is what is forwarded: the parsed value, re-encoded.
	if invalid == nil && parsed != nil {
		var err error
		if c.body, err = encode(parsed); err != nil {
			invalid = parseError
		}
	}

	h.handle(c, param(r, "agentName"), invalid)
}

// handle runs the checks in order and forwards the call.
func (h *Handler) handle(c *call, targetName string, invalid *refusal) {
	ctx := c.r.Context()
	scheme, token, _ := strings.Cut(strings.TrimSpace(c.r.Header.Get("Authorization")), " ")
	token = strings.TrimSpace(token)
	if !strings.EqualFold(scheme, "Bearer") || !agents.IsKey(token) {
		c.w.Header().Set("WWW-Authenticate", "Bearer")
		c.refuse(unauthorized, "an agent key is required: Authorization: Bearer agt_…")
		return
	}
	key, err := agents.AuthenticateKey(ctx, h.DB, token)
	var denial *agents.Denial
	switch {
	case errors.As(err, &denial) && denial.Status == http.StatusForbidden:
		c.refuse(callerDisabled, denial.Message)
		return
	case errors.As(err, &denial):
		c.w.Header().Set("WWW-Authenticate", "Bearer")
		c.refuse(unauthorized, denial.Message)
		return
	case err != nil:
		h.internal(c, "failed to authenticate the agent", err)
		return
	}
	c.key = key

	if c.target, err = h.loadTarget(ctx, targetName); err != nil {
		h.internal(c, "failed to load the target agent", err)
		return
	}
	settings, err := agents.LoadSettings(ctx, h.DB)
	if err != nil {
		h.internal(c, "failed to check the gateway settings", err)
		return
	}
	t := c.target
	switch {
	case settings.KillSwitch:
		h.block(c, callerDisabled, "gateway kill switch is on")
		return
	case key.Agent.Status == agents.StatusPending:
		h.block(c, callerDisabled, "calling agent is pending approval")
		return
	case key.Agent.Status != agents.StatusActive:
		h.block(c, callerDisabled, "calling agent is "+key.Agent.Status)
		return
	case t == nil:
		h.block(c, targetNotFound, "no agent has this name")
		return
	case t.Kind != agents.KindExternal:
		h.block(c, targetUnavailable, "target agent is not an external agent")
		return
	case t.Status != agents.StatusActive:
		h.block(c, targetUnavailable, "target agent is "+t.Status)
		return
	case t.Endpoint == "":
		h.block(c, targetUnavailable, "target agent has no endpoint")
		return
	}
	allowed, err := h.allowed(ctx, key.Agent.ID, t.ID)
	if err != nil {
		h.internal(c, "failed to check who may call the agent", err)
		return
	}
	if !allowed {
		h.block(c, notAllowed, "calling agent is not allowed to call this agent")
		return
	}
	exceeded, err := agents.SharedLimiter.AdmitCall(ctx, h.DB, key.Agent)
	if err != nil {
		h.internal(c, "failed to check the rate limit", err)
		return
	}
	if exceeded != nil {
		c.w.Header().Set("Retry-After", strconv.Itoa(max(1, int((exceeded.RetryAfter+time.Second-1)/time.Second))))
		h.finishRefused(c, rateLimited, "rate_limited", exceeded.Message)
		return
	}
	if err := agents.Touch(ctx, h.DB, key.Agent.ID); err != nil && h.Log != nil {
		h.Log.Warn("failed to update agent last use", "agent_id", key.Agent.ID, "error", err)
	}
	switch {
	case invalid != nil:
		h.block(c, invalid, invalid.title)
		return
	case c.op == opPush || asksForPush(c.params):
		h.block(c, pushNotSupported, "push notifications are not forwarded: the agent would call back around the gateway")
		return
	case c.op == opExtendedCard:
		h.block(c, extendedCard, "the extended card is not served through the gateway")
		return
	}
	// A task belongs to the agent that started it through the gateway.
	ids, ok := requestTaskIDs(c)
	if !ok {
		h.block(c, invalidRequest, "the task id is missing or invalid")
		return
	}
	for _, id := range ids {
		owned, err := h.ownsTask(ctx, c.key.Agent.ID, t.ID, id)
		if err != nil {
			h.internal(c, "failed to check the task", err)
			return
		}
		if !owned {
			c.taskID = id
			h.block(c, taskNotFound, "this agent started no such task through the gateway")
			return
		}
	}
	if len(ids) > 0 {
		c.taskID = ids[0]
	}
	if c.contextID == "" {
		c.contextID = requestContextID(c.params)
	}
	// Egress DLP and guardrail providers on the outgoing message: secrets
	// never leave; providers decide per their action. The chain keeps today's
	// built-in behaviour when no provider is configured.
	if c.params != nil {
		check := h.Guardrails.Check(ctx, guardrails.Subject{
			Phase: guardrails.PhaseA2ARequest, AgentID: c.key.Agent.ID, AgentName: c.key.Agent.Name,
			JSON: c.params,
		})
		c.findings = append(c.findings, check.Findings...)
		if check.Action == guardrails.ActionBlock {
			h.block(c, contentBlocked, check.BlockReason)
			return
		}
	}
	// Access policies decide last, on what would be forwarded. They fail closed.
	refused, err := h.evaluate(ctx, c)
	if err != nil {
		h.internal(c, "failed to evaluate the access policies", err)
		return
	}
	if refused != "" {
		h.block(c, notAllowed, refused)
		return
	}
	h.forward(c)
}

func (h *Handler) allowed(ctx context.Context, callerID, targetID string) (bool, error) {
	var ok bool
	err := h.DB.QueryRow(ctx, `
		SELECT a2a_callers = 'registered'
		       OR EXISTS (SELECT 1 FROM a2a_allow WHERE target_agent_id = agents.id AND caller_agent_id = $2)
		  FROM agents WHERE id = $1`, targetID, callerID).Scan(&ok)
	return ok, err
}

func (h *Handler) ownsTask(ctx context.Context, callerID, targetID, taskID string) (bool, error) {
	var ok bool
	err := h.DB.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM a2a_calls WHERE target_agent_id = $1 AND a2a_task_id = $2
		                  AND caller_agent_id = $3 AND decision IN ('allowed', 'error'))`,
		targetID, taskID, callerID).Scan(&ok)
	return ok, err
}

// ---------------------------------------------------------------------------
// Records
// ---------------------------------------------------------------------------

func nullable(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// record inserts the row of this call.
func (h *Handler) record(c *call, decision, reason string, status int) error {
	findings := c.findings
	if findings == nil {
		findings = []guard.Finding{}
	}
	raw, err := json.Marshal(findings)
	if err != nil {
		return err
	}
	var targetID *string
	if c.target != nil {
		targetID = &c.target.ID
	}
	var code *int
	if status != 0 {
		code = &status
	}
	policyID, policyName, policyEffect, policyAudit, policyMatched := policyColumns(c.policy)
	return h.DB.QueryRow(context.WithoutCancel(c.r.Context()), `
		INSERT INTO a2a_calls (trace_id, span_id, parent_span_id, caller_agent_id, target_agent_id, method,
		                       a2a_task_id, context_id, decision, reason, status_code, latency_ms, findings, started_at,
		                       policy_id, policy_name, policy_effect, policy_audit, policy_matched)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13::jsonb, $14, $15, $16, $17, $18, $19) RETURNING id::text`,
		c.span.TraceID, c.span.SpanID, nullable(c.span.ParentSpanID), c.key.Agent.ID, targetID, c.method,
		nullable(c.taskID), nullable(c.contextID), decision, nullable(clip(reason, 500)), code,
		time.Since(c.started).Milliseconds(), string(raw), c.started,
		policyID, policyName, policyEffect, policyAudit, policyMatched).Scan(&c.rowID)
}

// update completes the row of a forwarded call.
func (h *Handler) update(c *call, decision, reason string, status int) {
	findings := c.findings
	if findings == nil {
		findings = []guard.Finding{}
	}
	raw, _ := json.Marshal(findings)
	var code *int
	if status != 0 {
		code = &status
	}
	if _, err := h.DB.Exec(context.WithoutCancel(c.r.Context()), `
		UPDATE a2a_calls SET decision = $2, reason = $3, status_code = $4, a2a_task_id = $5, context_id = $6,
		       task_state = $7, latency_ms = $8, findings = $9::jsonb
		 WHERE id = $1`, c.rowID, decision, nullable(clip(reason, 500)), code, nullable(c.taskID), nullable(c.contextID),
		nullable(c.state), time.Since(c.started).Milliseconds(), string(raw)); err != nil {
		h.logError("failed to record an A2A call", err)
	}
}

func (h *Handler) audit(c *call, decision, reason string) {
	export(c.r.Context(), c, decision) // every call ends here, once
	if h.Audit == nil {
		return
	}
	event := audit.EventAgentA2ACall
	if decision == "blocked" || decision == "rate_limited" {
		event = audit.EventAgentA2ABlocked
	}
	details := map[string]any{
		"agent_id": c.key.Agent.ID, "agent_name": c.key.Agent.Name, "method": c.method,
		"decision": decision, "trace_id": c.span.TraceID,
	}
	if c.target != nil {
		details["target_agent_id"], details["target_agent_name"] = c.target.ID, c.target.Name
	}
	if reason != "" {
		details["reason"] = clip(reason, 500)
	}
	if c.policy != nil && c.policy.PolicyID != "" {
		details["policy_id"], details["policy_name"] = c.policy.PolicyID, c.policy.PolicyName
	}
	if c.taskID != "" {
		details["a2a_task_id"] = c.taskID
	}
	if err := h.Audit.Log(context.WithoutCancel(c.r.Context()), event, c.key.Agent.OwnerID, details); err != nil {
		h.logError("failed to write audit event", err)
	}
}

func (h *Handler) block(c *call, kind *refusal, reason string) {
	h.finishRefused(c, kind, "blocked", reason)
}

func (h *Handler) finishRefused(c *call, kind *refusal, decision, reason string) {
	if err := h.record(c, decision, reason, 0); err != nil {
		h.logError("failed to record an A2A call", err)
	}
	h.audit(c, decision, reason)
	c.refuse(kind, reason)
}

func (h *Handler) internal(c *call, message string, err error) {
	h.logError(message, err)
	c.refuse(internalError, message)
}

// ---------------------------------------------------------------------------
// Forwarding
// ---------------------------------------------------------------------------

func (h *Handler) forward(c *call) {
	ctx, cancel := context.WithCancelCause(c.r.Context())
	defer cancel(nil)

	address := c.target.Endpoint
	if !c.rpc {
		u, err := url.Parse(address)
		if err != nil {
			h.block(c, targetUnavailable, "target agent has an invalid endpoint")
			return
		}
		u = u.JoinPath(c.path)
		if c.r.Method == http.MethodGet {
			u.RawQuery = c.r.URL.RawQuery
		}
		address = u.String()
	}
	var body io.Reader
	if c.body != nil {
		body = bytes.NewReader(c.body)
	}
	req, err := http.NewRequestWithContext(ctx, c.r.Method, address, body)
	if err != nil {
		h.block(c, targetUnavailable, "target agent has an invalid endpoint")
		return
	}
	// Only protocol headers travel: never the caller's key or cookies.
	for _, name := range []string{"Content-Type", "Accept", "A2A-Version", "A2A-Extensions", "X-A2A-Extensions"} {
		if v := c.r.Header.Get(name); v != "" {
			req.Header.Set(name, v)
		}
	}
	if c.body != nil && req.Header.Get("Content-Type") == "" {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set(tracectx.Header, c.span.Traceparent())
	req.Header.Set("X-Agent-Gateway-Caller", headerValue(c.key.Agent.Name))
	if c.target.tokenEnc != "" {
		var token string
		if err := security.IronUnseal(c.target.tokenEnc, h.Config.IronSecret, &token); err != nil {
			h.internal(c, "failed to read the target's credential", err)
			return
		}
		req.Header.Set("Authorization", "Bearer "+token)
	}
	// The row exists before the target is called: no call goes unrecorded, and
	// a task can be followed up while its stream is still open.
	if err := h.record(c, "allowed", "", 0); err != nil {
		h.internal(c, "failed to record the call", err)
		return
	}

	deadline := time.AfterFunc(callTimeout, func() { cancel(context.DeadlineExceeded) })
	defer deadline.Stop()
	resp, err := h.client.Do(req)
	if err != nil {
		reason := "the target agent could not be reached"
		switch {
		case errors.Is(err, a2a.ErrBlockedAddress):
			reason = "the target's " + a2a.ErrBlockedAddress.Error()
		case errors.Is(context.Cause(ctx), context.DeadlineExceeded):
			reason = "the target agent did not answer in time"
		case c.r.Context().Err() != nil:
			reason = "the caller disconnected"
		}
		h.failed(c, reason, 0)
		return
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		h.failed(c, "the target agent answered with a redirect, which is not followed", resp.StatusCode)
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		h.failed(c, "the target agent refused the gateway's credential", resp.StatusCode)
	case resp.StatusCode < 300 && isEventStream(resp.Header.Get("Content-Type")):
		if c.op != opStream && c.op != opSubscribe {
			h.failed(c, "the target agent streamed an answer to a call that does not stream", resp.StatusCode)
			return
		}
		deadline.Reset(streamTimeout)
		h.stream(ctx, cancel, c, resp)
	default:
		h.respond(ctx, c, resp)
	}
}

// failed ends a forwarded call that produced no usable answer.
func (h *Handler) failed(c *call, reason string, status int) {
	h.update(c, "error", reason, status)
	h.audit(c, "error", reason)
	c.refuse(upstreamFailed, reason)
}

// respond passes on a single response, redacted.
func (h *Handler) respond(ctx context.Context, c *call, resp *http.Response) {
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	switch {
	case err != nil:
		h.failed(c, "the target agent's answer could not be read", resp.StatusCode)
		return
	case len(raw) > maxResponseBytes:
		h.failed(c, "the target agent's answer is too large", resp.StatusCode)
		return
	}
	value, err := decode(raw)
	object, ok := value.(map[string]any)
	if err != nil || !ok {
		h.failed(c, "the target agent answered HTTP "+strconv.Itoa(resp.StatusCode)+" without a JSON object", resp.StatusCode)
		return
	}
	failure := errorMessage(object)
	if failure == "" && resp.StatusCode >= 400 {
		failure = "the target agent answered HTTP " + strconv.Itoa(resp.StatusCode)
	}
	payload := object
	if c.rpc {
		payload, _ = object["result"].(map[string]any)
	}
	if payload != nil && failure == "" {
		if c.op == opList {
			if err := h.ownTasksOnly(ctx, c, payload); err != nil {
				h.logError("failed to filter the task list", err)
				h.failed(c, "the task list could not be filtered", resp.StatusCode)
				return
			}
		} else {
			c.observe(payload)
		}
	}
	respCheck := h.Guardrails.Check(ctx, guardrails.Subject{
		Phase: guardrails.PhaseA2AResponse, AgentID: c.key.Agent.ID, AgentName: c.key.Agent.Name,
		JSON: object,
	})
	c.findings = append(c.findings, respCheck.Findings...)
	if respCheck.Action == guardrails.ActionBlock {
		h.update(c, "blocked", respCheck.BlockReason, resp.StatusCode)
		h.audit(c, "blocked", respCheck.BlockReason)
		c.refuse(contentBlocked, respCheck.BlockReason)
		return
	}
	if respCheck.JSON != nil {
		if replacement, ok := respCheck.JSON.(map[string]any); ok {
			object = replacement
		}
	}
	failure = errorMessage(object) // as redacted
	if failure == "" && resp.StatusCode >= 400 {
		failure = "the target agent answered HTTP " + strconv.Itoa(resp.StatusCode)
	}
	out, err := encode(object)
	if err != nil {
		h.failed(c, "the target agent's answer could not be encoded", resp.StatusCode)
		return
	}
	decision := "allowed"
	if failure != "" {
		decision = "error"
	}
	h.update(c, decision, failure, resp.StatusCode)
	h.audit(c, decision, failure)
	contentType := resp.Header.Get("Content-Type")
	if !strings.Contains(strings.ToLower(contentType), "json") {
		contentType = "application/json"
	}
	c.w.Header().Set("Content-Type", contentType)
	c.w.Header().Set("X-Content-Type-Options", "nosniff")
	c.w.WriteHeader(resp.StatusCode)
	_, _ = c.w.Write(out)
}

// ownTasksOnly removes other agents' tasks from a task list.
func (h *Handler) ownTasksOnly(ctx context.Context, c *call, payload map[string]any) error {
	list, ok := payload["tasks"].([]any)
	if !ok {
		delete(payload, "tasks")
		return nil
	}
	kept := []any{}
	for _, item := range list {
		task, _ := item.(map[string]any)
		id, _ := task["id"].(string)
		if id == "" {
			continue
		}
		owned, err := h.ownsTask(ctx, c.key.Agent.ID, c.target.ID, id)
		if err != nil {
			return err
		}
		if owned {
			kept = append(kept, task)
		}
	}
	payload["tasks"] = kept
	if _, ok := payload["totalSize"]; ok {
		payload["totalSize"] = len(kept)
	}
	return nil
}
