package ard

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"mcp-relay/api/internal/a2a"
	"mcp-relay/api/internal/database"
	"mcp-relay/api/internal/httpx"
)

// AgentCardMediaType is the ARD type for an agent card document.
const AgentCardMediaType = "application/agent-card+json"

var uuidPattern = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// listedAgent is one active Agent whose owner made it discoverable.
type listedAgent struct {
	ID           string
	Name         string
	Description  string
	Purpose      string
	OwnerName    string
	OwnerEmail   string
	Audience     string
	MaxRisk      string
	AllowedTools []string
	UpdatedAt    time.Time
	Kind         string
	Endpoint     string
	Card         []byte // last fetched A2A card, as the agent served it
}

// a2aCallable is the gateway's rule for an agent others can call over A2A (see
// the a2aproxy handler): an active external agent with an endpoint and a
// fetched card. Active and discoverable are already in listedAgentsQuery.
func (a listedAgent) a2aCallable() bool {
	return a.Kind == "external" && a.Endpoint != "" && len(a.Card) > 0
}

// cardSkill is the part of an A2A skill that discovery shows.
type cardSkill struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Tags        []string `json:"tags"`
}

// skills reads the skills of the stored card; none when the agent is not
// A2A-callable or the card has none.
func (a listedAgent) skills() []cardSkill {
	if !a.a2aCallable() {
		return nil
	}
	var doc struct {
		Skills []cardSkill `json:"skills"`
	}
	if json.Unmarshal(a.Card, &doc) != nil {
		return nil
	}
	return doc.Skills
}

const listedAgentsQuery = `
	SELECT a.id::text, a.name, COALESCE(a.description, ''), COALESCE(a.purpose, ''),
	       u.username, u.email, a.audience, a.max_risk, a.allowed_tools, COALESCE(a.updated_at, now()),
	       a.kind, COALESCE(a.endpoint_url, ''), a.agent_card
	  FROM agents a JOIN users u ON u.id = a.owner_id
	 WHERE a.discoverable AND a.status = 'active'`

func scanListedAgent(row interface{ Scan(...any) error }) (listedAgent, error) {
	var (
		a     listedAgent
		tools []byte
	)
	err := row.Scan(&a.ID, &a.Name, &a.Description, &a.Purpose, &a.OwnerName, &a.OwnerEmail,
		&a.Audience, &a.MaxRisk, &tools, &a.UpdatedAt, &a.Kind, &a.Endpoint, &a.Card)
	a.AllowedTools = decodeStringArray(tools)
	return a, err
}

func (h *Handler) loadAgents(ctx context.Context) ([]listedAgent, error) {
	rows, err := h.DB.Query(ctx, listedAgentsQuery+` ORDER BY a.name, a.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []listedAgent{}
	for rows.Next() {
		a, err := scanListedAgent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// agentEntries turns the discoverable agents into catalog entries.
func (h *Handler) agentEntries(ctx context.Context) ([]searchableEntry, error) {
	agents, err := h.loadAgents(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]searchableEntry, 0, len(agents))
	for _, a := range agents {
		capabilities := append([]string{}, a.AllowedTools...)
		descs := []string{}
		tags := []string{"agent", "audience:" + a.Audience}
		if a.a2aCallable() {
			tags = append(tags, "a2a")
		}
		for _, sk := range a.skills() {
			capabilities = append(capabilities, sk.Name)
			capabilities = append(capabilities, sk.Tags...)
			descs = append(descs, sk.Description)
		}
		out = append(out, searchableEntry{
			ID:          a.ID,
			Kind:        kindAgent,
			Name:        a.Name,
			Slug:        slugify(a.Name),
			Description: strings.TrimSpace(firstNonEmpty(a.Description, a.Purpose)),
			Extra:       a.Purpose,
			Capabilties: capabilities,
			Tags:        tags,
			ToolNames:   a.AllowedTools,
			ToolDescs:   descs,
			UpdatedAt:   a.UpdatedAt,
		})
	}
	return out, nil
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// agentCard serves GET /api/ard/agents/{id}/card for discoverable agents.
func (h *Handler) agentCard(w http.ResponseWriter, r *http.Request) {
	id := httpx.PathParam(r, "id")
	notFound := func() {
		httpx.JSON(w, http.StatusNotFound, map[string]any{"error": "Agent card not found"})
	}
	if !uuidPattern.MatchString(id) {
		notFound()
		return
	}
	a, err := scanListedAgent(h.DB.QueryRow(r.Context(), listedAgentsQuery+` AND a.id = $1`, id))
	if database.IsNoRows(err) {
		notFound()
		return
	}
	if err != nil {
		h.logError(r, "ard agent card query failed", err)
		httpx.JSON(w, http.StatusInternalServerError, map[string]any{"error": "Failed to load agent card"})
		return
	}
	base := h.Config.CORSOrigin
	var grantURL any // owner agents take no grants
	if a.Audience == "users" {
		grantURL = base + "/grants?agent=" + a.ID
	}
	connect := map[string]any{
		"agent_app_url": base + "/.well-known/agent-app.json",
		"mcp_url":       base + "/agent/v1/mcp",
		"grant_url":     grantURL,
	}
	card := map[string]any{
		"name":        a.Name,
		"description": a.Description,
		"purpose":     a.Purpose,
		"owner":       map[string]any{"name": a.OwnerName, "contact": a.OwnerEmail},
		"audience":    a.Audience,
		"max_scopes":  map[string]any{"max_risk": a.MaxRisk, "allowed_tools": a.AllowedTools},
		"connect":     connect,
		"url":         base + "/api/ard/agents/" + a.ID + "/card",
		"updated_at":  httpx.ISOString(a.UpdatedAt),
	}
	if a.a2aCallable() {
		// Callers go through the gateway, never to the agent's own endpoint.
		a2aURL := base + "/a2a/" + url.PathEscape(a.Name)
		connect["a2a_url"] = a2aURL
		connect["a2a_card_url"] = a2aURL + a2a.WellKnownPath
		if skills := a.skills(); len(skills) > 0 {
			list := make([]map[string]any, 0, len(skills))
			for _, sk := range skills {
				tags := sk.Tags
				if tags == nil {
					tags = []string{}
				}
				list = append(list, map[string]any{"id": sk.ID, "name": sk.Name, "description": sk.Description, "tags": tags})
			}
			card["skills"] = list
		}
	}
	httpx.JSON(w, http.StatusOK, card)
}
