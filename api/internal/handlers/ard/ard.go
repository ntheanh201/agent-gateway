// Package ard serves the Agent Resource Discovery (ARD) documents and search
// API: /.well-known/ard.json, the server and agent cards under /api/ard,
// POST /api/ard/search (with federation) and /.well-known/agent-app.json.
package ard

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"net"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/go-chi/chi/v5"

	"mcp-relay/api/internal/agentapp"
	"mcp-relay/api/internal/config"
	"mcp-relay/api/internal/database"
	"mcp-relay/api/internal/httpx"
)

// CardMediaType is the ARD type for a server card document.
const CardMediaType = "application/mcp-server-card+json"

// RegistryMediaType is the ARD type for a registry manifest document.
const RegistryMediaType = "application/ai-registry+json"

const ardContext = "https://agenticresourcediscovery.org/context/v1"

// ARD §representativeQueries: an entry SHOULD carry 2 to 5.
const (
	minQueries = 2
	maxQueries = 5
)

const (
	kindServer = "server"
	kindAgent  = "agent"
)

const (
	registryName        = "MCP Relay Registry"
	registryDescription = "Registry of MCP servers managed by MCP Relay, with policy-aware tool discovery."
)

// searchableEntry is one published server or discoverable agent plus its derived
// search terms.
type searchableEntry struct {
	ID          string
	Kind        string
	Extra       string // searched with the description (an agent's purpose)
	Tags        []string
	Name        string
	Slug        string
	Description string
	Transport   string
	Capabilties []string
	Queries     []string
	ToolNames   []string
	ToolDescs   []string
	UpdatedAt   time.Time
}

// Handler serves the ARD routes.
type Handler struct {
	DB     *database.DB
	Config *config.Config
	Log    *slog.Logger
}

// Register mounts the ARD routes. All of them are public reads over published
// servers and discoverable agents only; the console's search calls reuse the same POST /api/ard/search
// through the session cookie.
func (h *Handler) Register(r chi.Router) {
	r.Get("/.well-known/ard.json", h.manifest)
	r.Get("/.well-known/agent-app.json", h.agentApp)
	r.Get("/api/ard", h.registrySelf)
	r.Get("/api/ard/servers/{id}/card", h.card)
	r.Get("/api/ard/agents/{id}/card", h.agentCard)
	r.Post("/api/ard/search", h.search)
	r.Post("/api/ard/explore", h.explore)
}

// explore is optional in ARD; this registry does not implement it.
func (h *Handler) explore(w http.ResponseWriter, _ *http.Request) {
	httpx.Problem(w, http.StatusNotImplemented, httpx.ProblemNotImplemented, "Not Implemented",
		"this registry does not implement explore", "Use POST "+h.Config.CORSOrigin+"/api/ard/search.", nil)
}

// slugify lowercases and collapses non-alphanumerics into single hyphens,
// trimming leading and trailing hyphens.
func slugify(s string) string {
	var b strings.Builder
	lastHyphen := true // skip leading hyphens
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(unicode.ToLower(r))
			lastHyphen = false
		} else if !lastHyphen {
			b.WriteByte('-')
			lastHyphen = true
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "server"
	}
	return out
}

// hostOf returns the host of an origin URL.
func hostOf(origin string) string {
	s := origin
	s = strings.TrimPrefix(s, "https://")
	s = strings.TrimPrefix(s, "http://")
	if i := strings.IndexByte(s, '/'); i >= 0 {
		s = s[:i]
	}
	return s
}

// publisherOf returns the publisher of urn:air identifiers: the origin's host
// without a port.
func publisherOf(origin string) string {
	host := hostOf(origin)
	if name, _, err := net.SplitHostPort(host); err == nil {
		return name
	}
	return host
}

// identifier names an entry. Entries whose names collide get an id suffix.
func (h *Handler) identifier(e *searchableEntry) string {
	return "urn:air:" + publisherOf(h.Config.CORSOrigin) + ":" + e.Kind + ":" + e.Slug
}

func (h *Handler) registryIdentifier() string {
	return "urn:air:" + publisherOf(h.Config.CORSOrigin) + ":registry:self"
}

// cardURL is where an entry's document lives.
func (h *Handler) cardURL(e *searchableEntry) string {
	return h.Config.CORSOrigin + "/api/ard/" + e.Kind + "s/" + e.ID + "/card"
}

func (e *searchableEntry) mediaType() string {
	if e.Kind == kindAgent {
		return AgentCardMediaType
	}
	return CardMediaType
}

// capabilities is what the catalog advertises: the reviewed capabilities, or
// else the tool names.
func (e *searchableEntry) capabilities() []string {
	if len(e.Capabilties) > 0 {
		return e.Capabilties
	}
	return e.ToolNames
}

// representativeQueries trims to maxQueries and explains a shortfall.
func representativeQueries(all []string) (queries, warnings []string) {
	queries, warnings = []string{}, []string{}
	for _, q := range all {
		if strings.TrimSpace(q) != "" && len(queries) < maxQueries {
			queries = append(queries, q)
		}
	}
	if len(queries) < minQueries {
		warnings = append(warnings, fmt.Sprintf(
			"ARD recommends %d to %d representativeQueries; this server has %d", minQueries, maxQueries, len(queries)))
	}
	return queries, warnings
}

// decodeStringArray decodes a JSON array of strings; non-strings are skipped.
func decodeStringArray(raw []byte) []string {
	if len(raw) == 0 {
		return []string{}
	}
	var out []string
	if err := json.Unmarshal(raw, &out); err == nil {
		return out
	}
	var mixed []any
	if err := json.Unmarshal(raw, &mixed); err != nil {
		return []string{}
	}
	for _, v := range mixed {
		if s, ok := v.(string); ok && s != "" {
			out = append(out, s)
		}
	}
	if out == nil {
		return []string{}
	}
	return out
}

// toolIndex extracts tool names and descriptions, merging allowed_tools with
// any extra tools cached in tools_metadata (allowed_tools wins on duplicates).
func toolIndex(allowedToolsRaw, toolsMetadataRaw []byte) ([]string, []string) {
	type tool struct{ name, desc string }
	index := map[string]int{}
	var tools []tool

	add := func(name, desc string) {
		if name == "" {
			return
		}
		if i, ok := index[name]; ok {
			if desc != "" && tools[i].desc == "" {
				tools[i].desc = desc
			}
			return
		}
		index[name] = len(tools)
		tools = append(tools, tool{name, desc})
	}

	var allowed []struct {
		Name        string `json:"name"`
		Description string `json:"description"`
	}
	if len(allowedToolsRaw) > 0 && json.Unmarshal(allowedToolsRaw, &allowed) == nil {
		for _, t := range allowed {
			add(t.Name, t.Description)
		}
	}
	var meta struct {
		Tools []struct {
			Name        string `json:"name"`
			Description string `json:"description"`
		} `json:"tools"`
	}
	if len(toolsMetadataRaw) > 0 && json.Unmarshal(toolsMetadataRaw, &meta) == nil {
		for _, t := range meta.Tools {
			add(t.Name, t.Description)
		}
	}
	names := make([]string, len(tools))
	descs := make([]string, len(tools))
	for i, t := range tools {
		names[i] = t.name
		descs[i] = t.desc
	}
	return names, descs
}

// loadEntries loads the whole catalog: published servers, then discoverable
// agents.
func (h *Handler) loadEntries(ctx context.Context) ([]searchableEntry, error) {
	entries, err := h.serverEntries(ctx)
	if err != nil {
		return nil, err
	}
	agents, err := h.agentEntries(ctx)
	if err != nil {
		return nil, err
	}
	entries = append(entries, agents...)
	seen := map[string]bool{}
	for i := range entries {
		e := &entries[i]
		if key := e.Kind + ":" + e.Slug; seen[key] {
			e.Slug += "-" + e.ID[:8]
		} else {
			seen[key] = true
		}
	}
	return entries, nil
}

func (h *Handler) serverEntries(ctx context.Context) ([]searchableEntry, error) {
	rows, err := h.DB.Query(ctx, `
		SELECT id, name, COALESCE(description, ''), transport,
		       COALESCE(capabilities, '[]'::jsonb), COALESCE(representative_queries, '[]'::jsonb),
		       COALESCE(allowed_tools, '[]'::jsonb), COALESCE(tools_metadata, '{}'::jsonb), modified_at
		  FROM mcp_servers
		 WHERE status = 'published'
		 ORDER BY name, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	entries := []searchableEntry{}
	for rows.Next() {
		var (
			e                searchableEntry
			capabilitiesRaw  []byte
			queriesRaw       []byte
			allowedToolsRaw  []byte
			toolsMetadataRaw []byte
		)
		if err := rows.Scan(&e.ID, &e.Name, &e.Description, &e.Transport, &capabilitiesRaw,
			&queriesRaw, &allowedToolsRaw, &toolsMetadataRaw, &e.UpdatedAt); err != nil {
			return nil, err
		}
		e.Kind = kindServer
		e.Slug = slugify(e.Name)
		e.Tags = []string{"mcp-server", "transport:" + e.Transport}
		e.Capabilties = decodeStringArray(capabilitiesRaw)
		e.Queries = decodeStringArray(queriesRaw)
		e.ToolNames, e.ToolDescs = toolIndex(allowedToolsRaw, toolsMetadataRaw)
		entries = append(entries, e)
	}
	return entries, rows.Err()
}

// policyRisks returns the risk class per tool configured for a server.
func (h *Handler) policyRisks(ctx context.Context, serverID string) map[string]string {
	risks := map[string]string{}
	rows, err := h.DB.Query(ctx, `SELECT tool_name, risk FROM tool_policies WHERE server_id = $1`, serverID)
	if err != nil {
		return risks
	}
	defer rows.Close()
	for rows.Next() {
		var tn, risk string
		if rows.Scan(&tn, &risk) == nil {
			risks[tn] = risk
		}
	}
	return risks
}

type cardTool struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Risk        string `json:"risk,omitempty"`
}

type card struct {
	Name                  string     `json:"name"`
	Description           string     `json:"description"`
	Tools                 []cardTool `json:"tools"`
	Transport             string     `json:"transport"`
	AuthNote              string     `json:"auth_note"`
	Capabilities          []string   `json:"capabilities"`
	RepresentativeQueries []string   `json:"representative_queries"`
	Warnings              []string   `json:"warnings"`
	Tags                  []string   `json:"tags"`
	UpdatedAt             string     `json:"updated_at"`
}

type trustManifest struct {
	Identity string `json:"identity"`
}

type manifestEntry struct {
	Context               []string       `json:"@context"`
	Identifier            string         `json:"identifier"`
	DisplayName           string         `json:"displayName"`
	Description           string         `json:"description"`
	Type                  string         `json:"type"`
	URL                   string         `json:"url"`
	RepresentativeQueries []string       `json:"representativeQueries,omitempty"`
	Capabilities          []string       `json:"capabilities,omitempty"`
	Tags                  []string       `json:"tags,omitempty"`
	UpdatedAt             string         `json:"updatedAt,omitempty"`
	TrustManifest         *trustManifest `json:"trustManifest,omitempty"`
}

func (h *Handler) registryEntry() manifestEntry {
	return manifestEntry{
		Context:     []string{ardContext},
		Identifier:  h.registryIdentifier(),
		DisplayName: registryName,
		Description: registryDescription,
		Type:        RegistryMediaType,
		URL:         h.Config.CORSOrigin + "/api/ard",
		RepresentativeQueries: []string{
			"find an MCP server for a task",
			"which agents can I connect to",
		},
		Capabilities: []string{"search"},
		Tags:         []string{"registry"},
		UpdatedAt:    httpx.NowISO(),
		// The identity's domain is the publisher of the identifier.
		TrustManifest: &trustManifest{Identity: publisherOf(h.Config.CORSOrigin)},
	}
}

// manifest serves GET /.well-known/ard.json.
func (h *Handler) manifest(w http.ResponseWriter, r *http.Request) {
	entries, err := h.loadEntries(r.Context())
	if err != nil {
		h.logError(r, "ard manifest query failed", err)
		httpx.JSON(w, http.StatusInternalServerError, map[string]any{"error": "Failed to load ARD manifest"})
		return
	}
	out := struct {
		Entries []manifestEntry `json:"entries"`
	}{Entries: []manifestEntry{}}
	for i := range entries {
		e := &entries[i]
		queries, warnings := representativeQueries(e.Queries)
		if len(warnings) > 0 {
			queries = nil // the card carries the warning
		}
		out.Entries = append(out.Entries, manifestEntry{
			Context:               []string{ardContext},
			Identifier:            h.identifier(e),
			DisplayName:           e.Name,
			Description:           e.Description,
			Type:                  e.mediaType(),
			URL:                   h.cardURL(e),
			RepresentativeQueries: queries,
			Capabilities:          e.capabilities(),
			Tags:                  e.Tags,
			UpdatedAt:             httpx.ISOString(e.UpdatedAt),
		})
	}
	// The registry itself is discoverable.
	out.Entries = append(out.Entries, h.registryEntry())
	httpx.JSON(w, http.StatusOK, out)
}

// registrySelf serves GET /api/ard, the registry entry the manifest points to.
func (h *Handler) registrySelf(w http.ResponseWriter, r *http.Request) {
	base := h.Config.CORSOrigin
	entry := h.registryEntry()
	httpx.JSON(w, http.StatusOK, map[string]any{
		"@context":      entry.Context,
		"identifier":    entry.Identifier,
		"displayName":   entry.DisplayName,
		"description":   entry.Description,
		"type":          entry.Type,
		"url":           entry.URL,
		"trustManifest": entry.TrustManifest,
		"search_url":    base + "/api/ard/search",
		"manifest_url":  base + "/.well-known/ard.json",
		"updated_at":    entry.UpdatedAt,
	})
}

// card serves GET /api/ard/servers/{id}/card for published servers.
func (h *Handler) card(w http.ResponseWriter, r *http.Request) {
	id := httpx.PathParam(r, "id")
	var (
		name, description, transport string
		capabilitiesRaw              []byte
		queriesRaw                   []byte
		allowedToolsRaw              []byte
		toolsMetadataRaw             []byte
		modifiedAt                   time.Time
	)
	err := h.DB.QueryRow(r.Context(), `
		SELECT name, COALESCE(description, ''), transport,
		       COALESCE(capabilities, '[]'::jsonb), COALESCE(representative_queries, '[]'::jsonb),
		       COALESCE(allowed_tools, '[]'::jsonb), COALESCE(tools_metadata, '{}'::jsonb), modified_at
		  FROM mcp_servers
		 WHERE id = $1 AND status = 'published'`, id).
		Scan(&name, &description, &transport, &capabilitiesRaw, &queriesRaw,
			&allowedToolsRaw, &toolsMetadataRaw, &modifiedAt)
	if database.IsNoRows(err) {
		httpx.JSON(w, http.StatusNotFound, map[string]any{"error": "Server card not found"})
		return
	}
	if err != nil {
		h.logError(r, "ard card query failed", err)
		httpx.JSON(w, http.StatusInternalServerError, map[string]any{"error": "Failed to load server card"})
		return
	}
	names, descs := toolIndex(allowedToolsRaw, toolsMetadataRaw)
	risks := h.policyRisks(r.Context(), id)
	tools := make([]cardTool, 0, len(names))
	for i, n := range names {
		desc := ""
		if i < len(descs) {
			desc = descs[i]
		}
		tool := cardTool{Name: n, Description: desc}
		if risk, ok := risks[n]; ok {
			tool.Risk = risk
		}
		tools = append(tools, tool)
	}
	capabilities := decodeStringArray(capabilitiesRaw)
	queries, warnings := representativeQueries(decodeStringArray(queriesRaw))
	httpx.JSON(w, http.StatusOK, card{
		Name:                  name,
		Description:           description,
		Tools:                 tools,
		Transport:             transport,
		AuthNote:              "via MCP Relay profile endpoint",
		Capabilities:          capabilities,
		RepresentativeQueries: queries,
		Warnings:              warnings,
		Tags:                  capabilities,
		UpdatedAt:             httpx.ISOString(modifiedAt),
	})
}

type searchRequest struct {
	Query      json.RawMessage `json:"query"`
	Federation string          `json:"federation"`
	PageSize   int             `json:"pageSize"`
	PageToken  string          `json:"pageToken"`
}

type searchQuery struct {
	Text   string `json:"text"`
	Filter struct {
		Type         []string `json:"type"`
		Capabilities []string `json:"capabilities"`
	} `json:"filter"`
}

type searchResult struct {
	Identifier   string   `json:"identifier"`
	DisplayName  string   `json:"displayName"`
	Type         string   `json:"type"`
	URL          string   `json:"url,omitempty"`
	Description  string   `json:"description,omitempty"`
	Capabilities []string `json:"capabilities,omitempty"`
	Score        float64  `json:"score"`
	Source       string   `json:"source"`
}

// matchesType reports whether an entry passes the type filter.
func (e *searchableEntry) matchesType(types []string) bool {
	if len(types) == 0 {
		return true
	}
	for _, t := range types {
		switch {
		case t == e.mediaType(), t == e.Kind:
			return true
		case e.Kind == kindServer && (t == "mcp-server-card" || t == "server-card"):
			return true
		case e.Kind == kindAgent && t == "agent-card":
			return true
		}
	}
	return false
}

// tokenize lowercases and splits on non-alphanumerics.
func tokenize(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
}

// scoreEntry deterministically scores one entry against the query terms.
// Weights per matched field: name 40, capabilities 25, representative queries
// 20, tool names 15, tool descriptions 10, description 5. A field earns its
// weight once even when several terms match it, keeping the score stable under
// repeated terms. The earned sum is scaled to 0-100 against the maximum 115.
func scoreEntry(e *searchableEntry, terms []string) float64 {
	if len(terms) == 0 {
		return 0
	}
	const maxScore = 115.0
	weights := map[string]float64{
		"name":         40,
		"capabilities": 25,
		"queries":      20,
		"tool_names":   15,
		"tool_descs":   10,
		"description":  5,
	}
	earned := map[string]bool{}

	nameLower := strings.ToLower(e.Name)
	descLower := strings.ToLower(e.Description + " " + e.Extra)
	capsLower := make([]string, 0, len(e.Capabilties))
	for _, c := range e.Capabilties {
		capsLower = append(capsLower, strings.ToLower(c))
	}
	queriesLower := make([]string, 0, len(e.Queries))
	for _, q := range e.Queries {
		queriesLower = append(queriesLower, strings.ToLower(q))
	}
	toolNamesLower := make([]string, 0, len(e.ToolNames))
	for _, n := range e.ToolNames {
		toolNamesLower = append(toolNamesLower, strings.ToLower(n))
	}
	toolDescsLower := make([]string, 0, len(e.ToolDescs))
	for _, d := range e.ToolDescs {
		toolDescsLower = append(toolDescsLower, strings.ToLower(d))
	}

	for _, term := range terms {
		if !earned["name"] && strings.Contains(nameLower, term) {
			earned["name"] = true
		}
		if !earned["description"] && strings.Contains(descLower, term) {
			earned["description"] = true
		}
		for _, c := range capsLower {
			if strings.Contains(c, term) {
				earned["capabilities"] = true
				break
			}
		}
		for _, q := range queriesLower {
			if strings.Contains(q, term) {
				earned["queries"] = true
				break
			}
		}
		for _, n := range toolNamesLower {
			if strings.Contains(n, term) {
				earned["tool_names"] = true
				break
			}
		}
		for _, d := range toolDescsLower {
			if strings.Contains(d, term) {
				earned["tool_descs"] = true
				break
			}
		}
	}

	var total float64
	for field := range earned {
		total += weights[field]
	}
	return math.Round(total/maxScore*10000) / 100
}

// search serves POST /api/ard/search.
func (h *Handler) search(w http.ResponseWriter, r *http.Request) {
	var req searchRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	var query searchQuery
	if len(req.Query) > 0 {
		if err := json.Unmarshal(req.Query, &query); err != nil {
			httpx.JSON(w, http.StatusBadRequest, map[string]any{"error": "Invalid query"})
			return
		}
	}
	federation := req.Federation
	switch federation {
	case "":
		federation = federationAuto // the ARD default
	case federationAuto, federationReferrals, federationNone:
	default:
		httpx.JSON(w, http.StatusBadRequest, map[string]any{"error": "federation must be auto, referrals or none"})
		return
	}
	pageSize := req.PageSize
	if pageSize <= 0 {
		pageSize = 10
	}
	if pageSize > 100 {
		pageSize = 100
	}
	offset := 0
	if req.PageToken != "" {
		parsed := 0
		if _, err := fmt.Sscanf(req.PageToken, "%d", &parsed); err != nil || parsed < 0 {
			httpx.JSON(w, http.StatusBadRequest, map[string]any{"error": "Invalid pageToken"})
			return
		}
		offset = parsed
	}

	entries, err := h.loadEntries(r.Context())
	if err != nil {
		h.logError(r, "ard search query failed", err)
		httpx.JSON(w, http.StatusInternalServerError, map[string]any{"error": "Search failed"})
		return
	}

	// Deterministic term set: unique, sorted, lowercased tokens.
	seen := map[string]bool{}
	var terms []string
	for _, t := range tokenize(query.Text) {
		if !seen[t] {
			seen[t] = true
			terms = append(terms, t)
		}
	}
	sort.Strings(terms)

	results := []searchResult{}
	for i := range entries {
		e := &entries[i]
		if !e.matchesType(query.Filter.Type) {
			continue
		}
		// Capabilities filter: every requested capability must be present.
		if len(query.Filter.Capabilities) > 0 {
			has := map[string]bool{}
			for _, c := range e.capabilities() {
				has[strings.ToLower(c)] = true
			}
			ok := true
			for _, c := range query.Filter.Capabilities {
				if !has[strings.ToLower(c)] {
					ok = false
					break
				}
			}
			if !ok {
				continue
			}
		}
		if s := scoreEntry(e, terms); s > 0 {
			results = append(results, searchResult{
				Identifier:   h.identifier(e),
				DisplayName:  e.Name,
				Type:         e.mediaType(),
				URL:          h.cardURL(e),
				Description:  e.Description,
				Capabilities: e.capabilities(),
				Score:        s,
				Source:       "mcp-relay",
			})
		}
	}

	referrals := []referral{}
	switch federation {
	case federationReferrals:
		referrals = h.referrals()
	case federationAuto:
		if len(h.Config.ARDUpstreamRegistries) > 0 {
			results = append(results, h.queryUpstreams(r.Context(), req.Query)...)
		}
	}
	// Local results come first, so they win over an upstream copy.
	unique := map[string]bool{}
	kept := results[:0]
	for _, result := range results {
		if !unique[result.Identifier] {
			unique[result.Identifier] = true
			kept = append(kept, result)
		}
	}
	results = kept
	sort.SliceStable(results, func(i, j int) bool {
		if results[i].Score != results[j].Score {
			return results[i].Score > results[j].Score
		}
		return results[i].Identifier < results[j].Identifier
	})

	start := min(offset, len(results))
	end := min(start+pageSize, len(results))
	next := ""
	if end < len(results) {
		next = fmt.Sprintf("%d", end)
	}
	httpx.JSON(w, http.StatusOK, map[string]any{
		"results":   results[start:end],
		"referrals": referrals,
		"pageToken": next,
	})
}

// agentApp serves GET /.well-known/agent-app.json (AAP §5).
func (h *Handler) agentApp(w http.ResponseWriter, r *http.Request) {
	base := h.Config.CORSOrigin
	httpx.JSON(w, http.StatusOK, map[string]any{
		"aap_version":      agentapp.AAPVersion,
		"openapi_url":      base + "/agent/v1/openapi.json",
		"events_url":       base + "/agent/v1/events/stream",
		"portal_url":       base,
		"mcp_url":          base + "/agent/v1/mcp",
		"proposals_url":    base + "/agent/v1/proposals",
		"docs_url":         base + "/docs",
		"mcp_url_template": base + "/api/profiles/{profile_id}/mcp",
		"parameters":       agentapp.Parameters(),
	})
}

func (h *Handler) logError(r *http.Request, msg string, err error) {
	if h.Log != nil {
		h.Log.Error(msg, "error", err, "method", r.Method, "url", r.URL.String())
	}
}
