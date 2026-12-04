package httpx

import (
	"encoding/json"
	"net/http"
)

// ProblemContentType is the media type of problem details (RFC 9457).
const ProblemContentType = "application/problem+json"

// Problem types defined by AAP §14.2.
const (
	ProblemNoGrant              = "urn:agentapp:problem:no-grant"
	ProblemConfirmationRequired = "urn:agentapp:problem:confirmation-required"
	ProblemScopeMissing         = "urn:agentapp:problem:scope-missing"
	ProblemCursorExpired        = "urn:agentapp:problem:cursor-expired"
	ProblemIdempotencyKeyReuse  = "urn:agentapp:problem:idempotency-key-reuse"
)

// Problem types defined by this gateway.
const (
	ProblemRateLimited            = "urn:agentapp:problem:rate-limited"
	ProblemActForRequired         = "urn:agentapp:problem:act-for-required"
	ProblemActForForbidden        = "urn:agentapp:problem:act-for-forbidden"
	ProblemAgentDisabled          = "urn:agentapp:problem:agent-disabled"
	ProblemUnauthorized           = "urn:agentapp:problem:unauthorized"
	ProblemForbidden              = "urn:agentapp:problem:forbidden"
	ProblemBadRequest             = "urn:agentapp:problem:bad-request"
	ProblemNotFound               = "urn:agentapp:problem:not-found"
	ProblemConflict               = "urn:agentapp:problem:conflict"
	ProblemIdempotencyKeyInFlight = "urn:agentapp:problem:idempotency-key-in-flight"
	ProblemNotImplemented         = "urn:agentapp:problem:not-implemented"
	ProblemInternal               = "urn:agentapp:problem:internal"
)

// Problem writes a problem detail (RFC 9457) with the AAP §14.3 hint member.
// Empty detail and hint are omitted. ext adds extension members (portal_url,
// proposals_url, …); it cannot override the standard members.
func Problem(w http.ResponseWriter, status int, problemType, title, detail, hint string, ext map[string]any) {
	body := make(map[string]any, len(ext)+5)
	for k, v := range ext {
		body[k] = v
	}
	body["type"] = problemType
	body["title"] = title
	body["status"] = status
	delete(body, "detail")
	delete(body, "hint")
	if detail != "" {
		body["detail"] = detail
	}
	if hint != "" {
		body["hint"] = hint
	}
	buf, err := json.Marshal(body)
	if err != nil {
		status = http.StatusInternalServerError
		buf = []byte(`{"type":"` + ProblemInternal + `","title":"Internal Server Error","status":500}`)
	}
	w.Header().Set("Content-Type", ProblemContentType)
	w.WriteHeader(status)
	_, _ = w.Write(buf)
}
