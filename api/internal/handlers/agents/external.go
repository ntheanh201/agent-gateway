package agents

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"mcp-relay/api/internal/a2a"
	core "mcp-relay/api/internal/agents"
	"mcp-relay/api/internal/audit"
	"mcp-relay/api/internal/auth"
	"mcp-relay/api/internal/httpx"
	"mcp-relay/api/internal/security"
)

// External agents: what their team declares, their Agent Card and who may call
// them through the gateway.

type declaredLLM struct {
	Name     string `json:"name"`
	Model    string `json:"model"`
	Endpoint string `json:"endpoint"`
	Via      string `json:"via"` // aigw | direct
}

type declaredMCP struct {
	Name string `json:"name"`
	URL  string `json:"url"`
	Via  string `json:"via"` // gateway | direct
}

type declared struct {
	LLM   []declaredLLM `json:"llm"`
	MCP   []declaredMCP `json:"mcp"`
	Notes string        `json:"notes"`
}

// upstreamAuth is write-only: it never reaches a response or the audit log.
type upstreamAuth struct {
	Type  string `json:"type"` // bearer | none
	Token string `json:"token"`
}

// MarshalJSON keeps the token out of anything that serializes the input.
func (u upstreamAuth) MarshalJSON() ([]byte, error) {
	return json.Marshal(map[string]string{"type": u.Type})
}

type externalInput struct {
	Kind          *string       `json:"kind"`
	Team          *string       `json:"team"`
	Framework     *string       `json:"framework"`
	EndpointURL   *string       `json:"endpoint_url"` // "" clears
	CardURL       *string       `json:"card_url"`     // "" clears
	PromptSummary *string       `json:"prompt_summary"`
	Declared      *declared     `json:"declared"`
	UpstreamAuth  *upstreamAuth `json:"upstream_auth"`
	A2ACallers    *string       `json:"a2a_callers"`
}

// setsA2A reports whether the input sets something only external agents have.
func (in *externalInput) setsA2A() bool {
	return (in.EndpointURL != nil && *in.EndpointURL != "") || (in.CardURL != nil && *in.CardURL != "") ||
		in.UpstreamAuth != nil || in.A2ACallers != nil
}

func tooLong(s string, n int) bool { return len([]rune(s)) > n }

// optionalURL accepts "" or an http(s) URL without credentials.
func optionalURL(s string) error {
	if s == "" {
		return nil
	}
	if len(s) > 2000 {
		return errors.New("is too long")
	}
	return a2a.ValidateURL(s)
}

func validCallers(v string) bool { return v == core.CallersAllowlist || v == core.CallersRegistered }

func (in *externalInput) validate() string {
	if in.Kind != nil && *in.Kind != core.KindHosted && *in.Kind != core.KindExternal {
		return "body/kind must be one of hosted, external"
	}
	for _, f := range []struct {
		name  string
		value *string
		max   int
	}{{"team", in.Team, 100}, {"framework", in.Framework, 100}, {"prompt_summary", in.PromptSummary, 4000}} {
		if f.value != nil && tooLong(*f.value, f.max) {
			return "body/" + f.name + " is too long"
		}
	}
	for name, value := range map[string]*string{"endpoint_url": in.EndpointURL, "card_url": in.CardURL} {
		if value == nil {
			continue
		}
		*value = strings.TrimSpace(*value)
		if err := optionalURL(*value); err != nil {
			return "body/" + name + " " + err.Error()
		}
	}
	if in.A2ACallers != nil && !validCallers(*in.A2ACallers) {
		return "body/a2a_callers must be one of allowlist, registered"
	}
	if u := in.UpstreamAuth; u != nil {
		switch {
		case u.Type == "none":
		case u.Type == "bearer" && u.Token != "" && len(u.Token) <= 8000 &&
			!strings.ContainsFunc(u.Token, func(r rune) bool { return r <= ' ' || r > '~' }):
		default:
			return "body/upstream_auth must be {type: none} or {type: bearer, token}"
		}
	}
	if d := in.Declared; d != nil {
		if len(d.LLM) > 50 || len(d.MCP) > 100 || tooLong(d.Notes, 4000) {
			return "body/declared is too large"
		}
		for _, l := range d.LLM {
			if (l.Via != "aigw" && l.Via != "direct") || tooLong(l.Name, 200) || tooLong(l.Model, 200) ||
				optionalURL(l.Endpoint) != nil || (l.Name == "" && l.Model == "" && l.Endpoint == "") {
				return "body/declared/llm entries need a name, model or http(s) endpoint without credentials, and via aigw or direct"
			}
		}
		for _, m := range d.MCP {
			if (m.Via != "gateway" && m.Via != "direct") || tooLong(m.Name, 200) || optionalURL(m.URL) != nil ||
				(m.Name == "" && m.URL == "") {
				return "body/declared/mcp entries need a name or http(s) url without credentials, and via gateway or direct"
			}
		}
	}
	return ""
}

// saveExternal writes the declaration fields that were sent.
func (h *Handler) saveExternal(ctx context.Context, tx pgx.Tx, id string, in *externalInput) error {
	var declaredJSON, sealed *string
	if in.Declared != nil {
		d := *in.Declared
		if d.LLM == nil {
			d.LLM = []declaredLLM{}
		}
		if d.MCP == nil {
			d.MCP = []declaredMCP{}
		}
		raw, err := json.Marshal(d)
		if err != nil {
			return err
		}
		declaredJSON = httpx.Ptr(string(raw))
	}
	setAuth := in.UpstreamAuth != nil
	if setAuth && in.UpstreamAuth.Type == "bearer" {
		s, err := security.IronSeal(in.UpstreamAuth.Token, h.Config.IronSecret)
		if err != nil {
			return err
		}
		sealed = &s
	}
	_, err := tx.Exec(ctx, `
		UPDATE agents SET
		       team = CASE WHEN $2::text IS NULL THEN team ELSE NULLIF($2, '') END,
		       framework = CASE WHEN $3::text IS NULL THEN framework ELSE NULLIF($3, '') END,
		       endpoint_url = CASE WHEN $4::text IS NULL THEN endpoint_url ELSE NULLIF($4, '') END,
		       card_url = CASE WHEN $5::text IS NULL THEN card_url ELSE NULLIF($5, '') END,
		       prompt_summary = CASE WHEN $6::text IS NULL THEN prompt_summary ELSE NULLIF($6, '') END,
		       declared = COALESCE($7::jsonb, declared),
		       upstream_auth_enc = CASE WHEN $8 THEN $9 ELSE upstream_auth_enc END,
		       a2a_callers = COALESCE($10, a2a_callers)
		 WHERE id = $1`,
		id, in.Team, in.Framework, in.EndpointURL, in.CardURL, in.PromptSummary, declaredJSON, setAuth, sealed, in.A2ACallers)
	return err
}

func sameHost(a, b string) bool {
	x, errA := url.Parse(a)
	y, errB := url.Parse(b)
	return errA == nil && errB == nil && x.Scheme == y.Scheme && strings.EqualFold(x.Host, y.Host)
}

// ---------------------------------------------------------------------------
// Representation
// ---------------------------------------------------------------------------

type externalView struct {
	Kind          string          `json:"kind"`
	Team          *string         `json:"team"`
	Framework     *string         `json:"framework"`
	EndpointURL   *string         `json:"endpoint_url"`
	CardURL       *string         `json:"card_url"`
	AgentCard     json.RawMessage `json:"agent_card"` // as served by the agent
	CardFetchedAt *string         `json:"card_fetched_at"`
	CardError     *string         `json:"card_error"`
	PromptSummary *string         `json:"prompt_summary"`
	Declared      declared        `json:"declared"`
	UpstreamAuth  upstreamView    `json:"upstream_auth"`
	A2ACallers    string          `json:"a2a_callers"`
	GatewayURL    *string         `json:"gateway_url"` // external agents: where callers send A2A requests
}

type upstreamView struct {
	Type string `json:"type"` // bearer: a token is stored
}

type externalRow struct {
	card, declared []byte
	fetched        *time.Time
	hasToken       bool
}

func (row *externalRow) dest(v *agentView) []any {
	return []any{&v.Kind, &v.Team, &v.Framework, &v.EndpointURL, &v.CardURL, &row.card, &row.fetched, &v.CardError,
		&v.PromptSummary, &row.declared, &row.hasToken, &v.A2ACallers}
}

func gatewayURL(origin, name string) string { return origin + "/a2a/" + url.PathEscape(name) }

func (row *externalRow) apply(v *agentView, origin string) {
	if len(row.card) > 0 {
		v.AgentCard = row.card
	}
	v.CardFetchedAt = optionalTime(row.fetched)
	_ = json.Unmarshal(row.declared, &v.Declared)
	if v.Declared.LLM == nil {
		v.Declared.LLM = []declaredLLM{}
	}
	if v.Declared.MCP == nil {
		v.Declared.MCP = []declaredMCP{}
	}
	v.UpstreamAuth.Type = "none"
	if row.hasToken {
		v.UpstreamAuth.Type = "bearer"
	}
	if v.Kind == core.KindExternal {
		v.GatewayURL = httpx.Ptr(gatewayURL(origin, v.Name))
	}
}

// ---------------------------------------------------------------------------
// Card and callers
// ---------------------------------------------------------------------------

// external is visible restricted to external agents.
func (h *Handler) external(w http.ResponseWriter, r *http.Request) (*core.Agent, bool) {
	a, ok := h.visible(w, r)
	if ok && a.Kind != core.KindExternal {
		reply(w, http.StatusConflict, "not_external")
		return nil, false
	}
	return a, ok
}

// refreshCard fetches the agent's card. A failed fetch is not an error of this
// request: the agent is returned with card_error, and the last good card stays.
func (h *Handler) refreshCard(w http.ResponseWriter, r *http.Request) {
	a, ok := h.external(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	var endpoint, cardURL string
	if err := h.DB.QueryRow(ctx, `SELECT COALESCE(endpoint_url, ''), COALESCE(card_url, '') FROM agents WHERE id = $1`, a.ID).
		Scan(&endpoint, &cardURL); err != nil {
		h.fail(w, "Failed to refresh the card", err)
		return
	}
	if cardURL == "" {
		if endpoint == "" {
			reply(w, http.StatusBadRequest, "no_card_source")
			return
		}
		cardURL = strings.TrimRight(endpoint, "/") + a2a.WellKnownPath
	}
	raw, card, fetchErr := a2a.FetchCard(ctx, h.transport, cardURL)
	var err error
	if fetchErr != nil {
		_, err = h.DB.Exec(ctx, `UPDATE agents SET card_error = $2, updated_at = now() WHERE id = $1`, a.ID, fetchErr.Error())
	} else {
		// Without an endpoint, take the card's. On an approved agent only a
		// manager may thereby decide where calls go.
		derived := ""
		if endpoint == "" && (a.Status == core.StatusPending || h.isManager(ctx, auth.UserFrom(ctx).ID)) {
			if p, ok := card.Preferred(); ok && a2a.ValidateURL(p.URL) == nil {
				derived = p.URL
			}
		}
		// A token stored for one host is not sent to a host the card names.
		_, err = h.DB.Exec(ctx, `
			UPDATE agents SET agent_card = $2::jsonb, card_fetched_at = now(), card_error = NULL,
			       endpoint_url = COALESCE(endpoint_url, NULLIF($3, '')),
			       upstream_auth_enc = CASE WHEN $4 THEN NULL ELSE upstream_auth_enc END, updated_at = now()
			 WHERE id = $1`, a.ID, string(raw), derived, derived != "" && !sameHost(cardURL, derived))
	}
	if err != nil {
		h.fail(w, "Failed to store the card", err)
		return
	}
	details := map[string]any{"agent_id": a.ID, "agent_name": a.Name, "card_url": cardURL, "ok": fetchErr == nil}
	if fetchErr != nil {
		details["error"] = fetchErr.Error()
	}
	h.log(r, audit.EventAgentCardRefreshed, details)
	h.respond(w, r, a.ID)
}

type agentRef struct {
	ID     string  `json:"id"`
	Name   string  `json:"name"`
	Team   *string `json:"team"`
	Status string  `json:"status"`
}

// UnmarshalJSON accepts an id or an object with an id.
func (a *agentRef) UnmarshalJSON(raw []byte) error {
	if len(raw) > 0 && raw[0] == '"' {
		return json.Unmarshal(raw, &a.ID)
	}
	type plain agentRef
	return json.Unmarshal(raw, (*plain)(a))
}

func (h *Handler) agentRefs(ctx context.Context, query string, args ...any) ([]agentRef, error) {
	rows, err := h.DB.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []agentRef{}
	for rows.Next() {
		var a agentRef
		if err := rows.Scan(&a.ID, &a.Name, &a.Team, &a.Status); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (h *Handler) getA2A(w http.ResponseWriter, r *http.Request) {
	if a, ok := h.external(w, r); ok {
		h.respondA2A(w, r, a)
	}
}

func (h *Handler) respondA2A(w http.ResponseWriter, r *http.Request, a *core.Agent) {
	ctx := r.Context()
	var (
		callers string
		card    []byte
	)
	err := h.DB.QueryRow(ctx, `SELECT a2a_callers, agent_card FROM agents WHERE id = $1`, a.ID).Scan(&callers, &card)
	var allow, candidates []agentRef
	if err == nil {
		allow, err = h.agentRefs(ctx, `
			SELECT c.id::text, c.name, c.team, c.status FROM a2a_allow l JOIN agents c ON c.id = l.caller_agent_id
			 WHERE l.target_agent_id = $1 ORDER BY c.name`, a.ID)
	}
	if err == nil {
		candidates, err = h.agentRefs(ctx, `
			SELECT id::text, name, team, status FROM agents WHERE id <> $1 AND status <> 'revoked' ORDER BY name LIMIT 1000`, a.ID)
	}
	if err != nil {
		h.fail(w, "Failed to fetch A2A settings", err)
		return
	}
	url := gatewayURL(h.Config.CORSOrigin, a.Name)
	var rewritten map[string]any
	if len(card) > 0 {
		rewritten, _ = a2a.Rewrite(card, url)
	}
	httpx.JSON(w, http.StatusOK, map[string]any{
		"callers": callers, "allow": allow, "candidates": candidates, "gateway_url": url, "card": rewritten,
	})
}

func (h *Handler) putA2A(w http.ResponseWriter, r *http.Request) {
	a, ok := h.external(w, r)
	if !ok {
		return
	}
	var body struct {
		Callers *string     `json:"callers"`
		Allow   *[]agentRef `json:"allow"`
	}
	if err := httpx.DecodeJSON(r, &body); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if body.Callers != nil && !validCallers(*body.Callers) {
		httpx.WriteError(w, httpx.Validation("body/callers must be one of allowlist, registered"))
		return
	}
	var ids []string
	if body.Allow != nil {
		if len(*body.Allow) > 500 {
			httpx.WriteError(w, httpx.Validation("body/allow must NOT have more than 500 items"))
			return
		}
		for _, c := range *body.Allow {
			id := strings.ToLower(c.ID)
			if !uuidRe.MatchString(id) || id == a.ID {
				httpx.WriteError(w, httpx.Validation("body/allow must contain ids of other agents"))
				return
			}
			ids = append(ids, id)
		}
		slices.Sort(ids)
		ids = slices.Compact(ids)
	}
	ctx := r.Context()
	errUnknown := errors.New("unknown agent")
	err := h.DB.Transaction(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE agents SET a2a_callers = COALESCE($2, a2a_callers), updated_at = now() WHERE id = $1`,
			a.ID, body.Callers); err != nil {
			return err
		}
		if body.Allow == nil {
			return nil
		}
		if _, err := tx.Exec(ctx, `DELETE FROM a2a_allow WHERE target_agent_id = $1 AND NOT (caller_agent_id::text = ANY($2))`,
			a.ID, append([]string{}, ids...)); err != nil {
			return err
		}
		for _, id := range ids {
			var known bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM agents WHERE id = $1)`, id).Scan(&known); err != nil {
				return err
			}
			if !known {
				return errUnknown
			}
			if _, err := tx.Exec(ctx, `
				INSERT INTO a2a_allow (target_agent_id, caller_agent_id, created_by) VALUES ($1, $2, $3)
				ON CONFLICT DO NOTHING`, a.ID, id, auth.UserFrom(ctx).ID); err != nil {
				return err
			}
		}
		return nil
	})
	if errors.Is(err, errUnknown) {
		reply(w, http.StatusNotFound, "caller_not_found")
		return
	}
	if err != nil {
		h.fail(w, "Failed to save A2A settings", err)
		return
	}
	details := map[string]any{"agent_id": a.ID, "agent_name": a.Name}
	if body.Callers != nil {
		details["callers"] = *body.Callers
	}
	if body.Allow != nil {
		details["allow"] = ids
	}
	h.log(r, audit.EventAgentA2AAccessUpdated, details)
	h.respondA2A(w, r, a)
}
