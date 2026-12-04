package ard

import (
	"context"
	"net/http"
	"regexp"
	"strings"
	"time"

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
}

const listedAgentsQuery = `
	SELECT a.id::text, a.name, COALESCE(a.description, ''), COALESCE(a.purpose, ''),
	       u.username, u.email, a.audience, a.max_risk, a.allowed_tools, COALESCE(a.updated_at, now())
	  FROM agents a JOIN users u ON u.id = a.owner_id
	 WHERE a.discoverable AND a.status = 'active'`

func scanListedAgent(row interface{ Scan(...any) error }) (listedAgent, error) {
	var (
		a     listedAgent
		tools []byte
	)
	err := row.Scan(&a.ID, &a.Name, &a.Description, &a.Purpose, &a.OwnerName, &a.OwnerEmail,
		&a.Audience, &a.MaxRisk, &tools, &a.UpdatedAt)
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
		out = append(out, searchableEntry{
			ID:          a.ID,
			Kind:        kindAgent,
			Name:        a.Name,
			Slug:        slugify(a.Name),
			Description: strings.TrimSpace(firstNonEmpty(a.Description, a.Purpose)),
			Extra:       a.Purpose,
			Capabilties: a.AllowedTools,
			Tags:        []string{"agent", "audience:" + a.Audience},
			ToolNames:   a.AllowedTools,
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
	httpx.JSON(w, http.StatusOK, map[string]any{
		"name":        a.Name,
		"description": a.Description,
		"purpose":     a.Purpose,
		"owner":       map[string]any{"name": a.OwnerName, "contact": a.OwnerEmail},
		"audience":    a.Audience,
		"max_scopes":  map[string]any{"max_risk": a.MaxRisk, "allowed_tools": a.AllowedTools},
		"connect": map[string]any{
			"agent_app_url": base + "/.well-known/agent-app.json",
			"mcp_url":       base + "/agent/v1/mcp",
			"grant_url":     grantURL,
		},
		"url":        base + "/api/ard/agents/" + a.ID + "/card",
		"updated_at": httpx.ISOString(a.UpdatedAt),
	})
}
