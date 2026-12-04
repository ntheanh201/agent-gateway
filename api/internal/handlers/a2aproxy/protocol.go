package a2aproxy

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"unicode"

	"mcp-relay/api/internal/guard"
	"mcp-relay/api/internal/guardrails"
	"mcp-relay/api/internal/httpx"
)

type operation int

const (
	opUnknown operation = iota
	opSend
	opStream
	opGet
	opList
	opCancel
	opSubscribe
	opPush
	opExtendedCard
)

// rpcMethods are the JSON-RPC methods of A2A 1.0 and 0.3. Anything else is not
// forwarded: the gateway only passes what it can check.
var rpcMethods = map[string]operation{
	"SendMessage": opSend, "message/send": opSend,
	"SendStreamingMessage": opStream, "message/stream": opStream,
	"GetTask": opGet, "tasks/get": opGet,
	"ListTasks": opList, "tasks/list": opList,
	"CancelTask": opCancel, "tasks/cancel": opCancel,
	"SubscribeToTask": opSubscribe, "tasks/resubscribe": opSubscribe,
	"CreateTaskPushNotificationConfig": opPush, "GetTaskPushNotificationConfig": opPush,
	"ListTaskPushNotificationConfigs": opPush, "DeleteTaskPushNotificationConfig": opPush,
	"tasks/pushNotificationConfig/set": opPush, "tasks/pushNotificationConfig/get": opPush,
	"tasks/pushNotificationConfig/list": opPush, "tasks/pushNotificationConfig/delete": opPush,
	"GetExtendedAgentCard": opExtendedCard, "agent/getAuthenticatedExtendedCard": opExtendedCard,
}

// restOperation maps an HTTP+JSON path (an optional v1/ prefix, as 0.3 uses) to
// an operation, the path to forward, the recorded method and the task id.
func restOperation(method, path string, escaped bool) (op operation, forward, name, taskID string) {
	prefix, rest := "", path
	if strings.HasPrefix(rest, "v1/") {
		prefix, rest = "v1/", rest[3:]
	}
	post, get := method == http.MethodPost, method == http.MethodGet
	name = clip(path, 100)
	switch {
	case strings.Contains(rest, "pushNotificationConfigs"):
		return opPush, "", name, ""
	case rest == "extendedAgentCard" || rest == "card":
		return opExtendedCard, "", name, ""
	case post && rest == "message:send":
		return opSend, path, "message:send", ""
	case post && rest == "message:stream":
		return opStream, path, "message:stream", ""
	case get && rest == "tasks":
		return opList, path, "tasks/list", ""
	}
	id, found := strings.CutPrefix(rest, "tasks/")
	if !found || strings.Contains(id, "/") {
		return opUnknown, "", name, ""
	}
	suffix := ""
	switch {
	case strings.HasSuffix(id, ":cancel") && post:
		op, suffix, name = opCancel, ":cancel", "tasks/cancel"
	case strings.HasSuffix(id, ":subscribe") && (post || get):
		op, suffix, name = opSubscribe, ":subscribe", "tasks/subscribe"
	case get && !strings.Contains(id, ":"):
		op, name = opGet, "tasks/get"
	default:
		return opUnknown, "", name, ""
	}
	id = strings.TrimSuffix(id, suffix)
	if escaped {
		decoded, err := url.PathUnescape(id)
		if err != nil {
			return opUnknown, "", name, ""
		}
		id = decoded
	}
	if id == "" || id == "." || id == ".." || strings.ContainsAny(id, "/\\?#%") {
		return opUnknown, "", name, ""
	}
	return op, prefix + "tasks/" + id + suffix, name, id
}

// requestTaskIDs are the existing tasks a request refers to. ProtoJSON agents
// accept snake_case names too, so both spellings are checked.
func requestTaskIDs(c *call) ([]string, bool) {
	var found []any
	switch c.op {
	case opGet, opCancel, opSubscribe:
		if !c.rpc {
			found = []any{c.pathTask}
			// A body that names another task must not get through.
			if v, ok := c.params["id"]; ok {
				found = append(found, v)
			}
		} else {
			found = []any{c.params["id"]}
		}
	case opSend, opStream:
		message, _ := c.params["message"].(map[string]any)
		for _, k := range []string{"taskId", "task_id"} {
			if v, ok := message[k]; ok && v != nil && v != "" {
				found = append(found, v)
			}
		}
		for _, k := range []string{"referenceTaskIds", "reference_task_ids"} {
			if v, ok := message[k]; ok && v != nil {
				list, isList := v.([]any)
				if !isList || len(list) > 20 {
					return nil, false
				}
				found = append(found, list...)
			}
		}
	}
	out := []string{}
	for _, v := range found {
		id, ok := v.(string)
		if !ok || id == "" || len(id) > maxIDLength || strings.ContainsRune(id, 0) {
			return nil, false
		}
		out = append(out, id)
	}
	return out, true
}

func requestContextID(params map[string]any) string {
	message, _ := params["message"].(map[string]any)
	id, _ := message["contextId"].(string)
	return cleanID(id)
}

// asksForPush finds a push notification configuration inside a send request.
func asksForPush(params map[string]any) bool {
	configuration, _ := params["configuration"].(map[string]any)
	for k, v := range configuration {
		if v != nil && strings.Contains(strings.ToLower(strings.ReplaceAll(k, "_", "")), "pushnotification") {
			return true
		}
	}
	return false
}

// observe notes the task, context and state a result or stream event carries.
func (c *call) observe(payload map[string]any) {
	object, isTask := payload, false
	for _, wrapper := range []string{"task", "message", "statusUpdate", "artifactUpdate"} {
		if inner, ok := payload[wrapper].(map[string]any); ok {
			object, isTask = inner, wrapper == "task"
			break
		}
	}
	if !isTask {
		kind, _ := object["kind"].(string)
		_, hasStatus := object["status"].(map[string]any)
		_, hasTaskID := object["taskId"]
		isTask = kind == "task" || (kind == "" && hasStatus && !hasTaskID)
	}
	key := "taskId"
	if isTask {
		key = "id"
	}
	if id, _ := object[key].(string); cleanID(id) != "" {
		c.taskID = cleanID(id)
	}
	if id, _ := object["contextId"].(string); cleanID(id) != "" {
		c.contextID = cleanID(id)
	}
	if status, ok := object["status"].(map[string]any); ok {
		if state, _ := status["state"].(string); state != "" {
			c.state = cleanID(clip(state, 64))
		}
	}
}

func cleanID(id string) string {
	if len(id) > maxIDLength || strings.ContainsRune(id, 0) {
		return ""
	}
	return id
}

func errorMessage(object map[string]any) string {
	e, ok := object["error"].(map[string]any)
	if !ok {
		return ""
	}
	if message, _ := e["message"].(string); message != "" {
		return "the target agent returned an error: " + strings.ReplaceAll(message, "\x00", "")
	}
	return "the target agent returned an error"
}

// ---------------------------------------------------------------------------
// Guard
// ---------------------------------------------------------------------------

// redact applies the built-in result guard in place and records the findings
// on the call. Kept as a thin walker so streams and responses share it.
func redact(value any, c *call) {
	findings := []guard.Finding{}
	redactValue(value, &findings)
	c.findings = append(c.findings, findings...)
}

// redactValue rewrites, in place, the text and data of every message or
// artifact part, and an error message, reporting the findings.
func redactValue(value any, findings *[]guard.Finding) {
	switch v := value.(type) {
	case []any:
		for _, item := range v {
			redactValue(item, findings)
		}
	case map[string]any:
		for key, child := range v {
			if parts, ok := child.([]any); ok && key == "parts" {
				for _, p := range parts {
					part, ok := p.(map[string]any)
					if !ok {
						continue
					}
					if text, ok := part["text"].(string); ok {
						part["text"] = guardrails.RedactText(text, findings)
					}
					if data, ok := part["data"]; ok {
						part["data"] = guardrails.RedactData(data, findings)
					}
				}
				continue
			}
			if e, ok := child.(map[string]any); ok && key == "error" {
				if message, ok := e["message"].(string); ok {
					e["message"] = guardrails.RedactText(message, findings)
				}
				if data, ok := e["data"]; ok {
					e["data"] = guardrails.RedactData(data, findings)
				}
			}
			redactValue(child, findings)
		}
	}
}

// ---------------------------------------------------------------------------
// JSON
// ---------------------------------------------------------------------------

// decode reads exactly one JSON value, keeping numbers as written.
func decode(raw []byte) (any, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return nil, err
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, errors.New("trailing data")
	}
	return v, nil
}

func encode(v any) ([]byte, error) {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if err := e.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(b.Bytes(), "\n"), nil
}

func clip(s string, n int) string {
	s = strings.ReplaceAll(s, "\x00", "")
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "")
}

func headerValue(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
}

func isEventStream(contentType string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(contentType)), "text/event-stream")
}

// ---------------------------------------------------------------------------
// Refusals
// ---------------------------------------------------------------------------

// refusal is how one kind of failure reads in each binding. The -3200x codes
// are A2A's; -3201x are the gateway's.
type refusal struct {
	rpcStatus, status int
	code              int
	reason            string // ErrorInfo reason
	problem           string
	title             string
}

const problemUpstream = "urn:agentapp:problem:upstream-error"

var (
	parseError        = &refusal{200, 400, -32700, "PARSE_ERROR", httpx.ProblemBadRequest, "Parse error"}
	invalidRequest    = &refusal{200, 400, -32600, "INVALID_REQUEST", httpx.ProblemBadRequest, "Invalid request"}
	methodNotFound    = &refusal{200, 404, -32601, "METHOD_NOT_FOUND", httpx.ProblemNotFound, "Method not found"}
	taskNotFound      = &refusal{200, 404, -32001, "TASK_NOT_FOUND", httpx.ProblemNotFound, "Task not found"}
	pushNotSupported  = &refusal{200, 400, -32003, "PUSH_NOTIFICATION_NOT_SUPPORTED", httpx.ProblemBadRequest, "Push notifications not supported"}
	extendedCard      = &refusal{200, 400, -32007, "EXTENDED_AGENT_CARD_NOT_CONFIGURED", httpx.ProblemBadRequest, "No extended card"}
	unauthorized      = &refusal{401, 401, -32010, "UNAUTHENTICATED", httpx.ProblemUnauthorized, "Unauthorized"}
	callerDisabled    = &refusal{403, 403, -32011, "CALLER_DISABLED", httpx.ProblemAgentDisabled, "Agent disabled"}
	targetUnavailable = &refusal{403, 403, -32012, "TARGET_UNAVAILABLE", httpx.ProblemForbidden, "Target unavailable"}
	targetNotFound    = &refusal{404, 404, -32012, "TARGET_NOT_FOUND", httpx.ProblemNotFound, "Target not found"}
	notAllowed        = &refusal{403, 403, -32013, "CALLER_NOT_ALLOWED", httpx.ProblemForbidden, "Call not allowed"}
	rateLimited       = &refusal{429, 429, -32014, "RATE_LIMITED", httpx.ProblemRateLimited, "Too Many Requests"}
	contentBlocked    = &refusal{200, 403, -32015, "CONTENT_BLOCKED", httpx.ProblemForbidden, "Content blocked"}
	upstreamFailed    = &refusal{200, 502, -32016, "UPSTREAM_ERROR", problemUpstream, "Target agent error"}
	internalError     = &refusal{500, 500, -32603, "INTERNAL", httpx.ProblemInternal, "Internal error"}
)

// rpcError renders a JSON-RPC error response.
func (c *call) rpcError(kind *refusal, message string) []byte {
	id := c.id
	if id == nil {
		id = json.RawMessage("null")
	}
	raw, _ := encode(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{
		"code": kind.code, "message": message,
		"data": []any{map[string]any{
			"@type": "type.googleapis.com/google.rpc.ErrorInfo", "reason": kind.reason, "domain": "mcp-relay",
			"metadata": map[string]string{"traceId": c.span.TraceID},
		}},
	}})
	return raw
}

// streamError is the last event of a stream the gateway ends.
func (c *call) streamError(kind *refusal, message string) []byte {
	if c.rpc {
		return c.rpcError(kind, message)
	}
	raw, _ := encode(map[string]any{"error": map[string]any{"code": kind.status, "message": message}})
	return raw
}

func (c *call) refuse(kind *refusal, message string) {
	if !c.rpc {
		httpx.Problem(c.w, kind.status, kind.problem, kind.title, message, "", map[string]any{"trace_id": c.span.TraceID})
		return
	}
	c.w.Header().Set("Content-Type", "application/json")
	c.w.WriteHeader(kind.rpcStatus)
	_, _ = c.w.Write(c.rpcError(kind, message))
}
