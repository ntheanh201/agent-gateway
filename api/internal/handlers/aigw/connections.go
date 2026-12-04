package aigw

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	provider "mcp-relay/api/internal/aigw"
	"mcp-relay/api/internal/aigwsync"
	"mcp-relay/api/internal/audit"
	"mcp-relay/api/internal/auth"
	"mcp-relay/api/internal/httpx"
	"mcp-relay/api/internal/security"
)

// introspectPrefix marks introspection service tokens.
const introspectPrefix = "aigwi_"

func (h *Handler) requireManager(w http.ResponseWriter, r *http.Request) bool {
	if h.isManager(r.Context(), auth.UserFrom(r.Context()).ID) {
		return true
	}
	reply(w, http.StatusForbidden, "Forbidden: manage-registry capability required")
	return false
}

func (h *Handler) log(r *http.Request, event string, details map[string]any) {
	if h.Audit != nil {
		h.Audit.MustLog(context.WithoutCancel(r.Context()), event, auth.UserFrom(r.Context()).ID, details)
	}
}

// connection loads the connection in the path.
func (h *Handler) connection(w http.ResponseWriter, r *http.Request) (*aigwsync.Connection, bool) {
	id := chi.URLParam(r, "id")
	if uuidRe.MatchString(id) {
		c, err := h.Sync.Connection(r.Context(), id)
		if err != nil {
			h.fail(w, "Failed to fetch the AIGW connection", err)
			return nil, false
		}
		if c != nil {
			return c, true
		}
	}
	reply(w, http.StatusNotFound, "AIGW connection not found")
	return nil, false
}

func (h *Handler) respondConnection(w http.ResponseWriter, r *http.Request, id string) {
	c, err := h.Sync.Connection(r.Context(), id)
	if err != nil || c == nil {
		h.fail(w, "Failed to fetch the AIGW connection", err)
		return
	}
	httpx.JSON(w, http.StatusOK, c)
}

func (h *Handler) listConnections(w http.ResponseWriter, r *http.Request) {
	list, err := h.Sync.Connections(r.Context(), `ORDER BY c.name`)
	if err != nil {
		h.fail(w, "Failed to fetch AIGW connections", err)
		return
	}
	if list == nil {
		list = []*aigwsync.Connection{}
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"connections": list})
}

// probe asks a connection for its status, waiting a bounded time.
func (h *Handler) probe(ctx context.Context, c *aigwsync.Connection) provider.Status {
	ctx, cancel := context.WithTimeout(ctx, aigwsync.DefaultWait)
	defer cancel()
	status := provider.Status{Provider: c.Provider, BaseURL: c.BaseURL}
	if !c.Enabled {
		status.Error = "connection disabled"
	} else if p, _, err := h.Sync.Provider(ctx, c.ID); err != nil {
		status.Error = err.Error()
	} else {
		status = p.Status(ctx)
	}
	if status.Models == nil {
		status.Models = []string{}
	}
	return status
}

func statusJSON(s provider.Status) map[string]any {
	return map[string]any{
		"provider": s.Provider, "base_url": s.BaseURL, "reachable": s.Reachable,
		"version": s.Version, "models": s.Models, "error": s.Error,
	}
}

func (h *Handler) connectionStatus(w http.ResponseWriter, r *http.Request) {
	if c, ok := h.connection(w, r); ok {
		httpx.JSON(w, http.StatusOK, statusJSON(h.probe(r.Context(), c)))
	}
}

// status summarizes the enabled connections; models is a count here.
func (h *Handler) status(w http.ResponseWriter, r *http.Request) {
	list, err := h.Sync.Connections(r.Context(), `WHERE c.enabled ORDER BY c.name`)
	if err != nil {
		h.fail(w, "Failed to fetch AIGW status", err)
		return
	}
	out := make([]map[string]any, len(list))
	var wg sync.WaitGroup
	for i, c := range list {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s := h.probe(r.Context(), c)
			out[i] = map[string]any{
				"id": c.ID, "name": c.Name, "provider": c.Provider, "public_base_url": c.PublicURL(),
				"reachable": s.Reachable, "version": s.Version, "models": len(s.Models), "error": s.Error,
			}
		}()
	}
	wg.Wait()
	httpx.JSON(w, http.StatusOK, map[string]any{"enabled": len(list) > 0, "connections": out})
}

func (h *Handler) available(ctx context.Context, connectionID string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, aigwsync.DefaultWait)
	defer cancel()
	p, _, err := h.Sync.Provider(ctx, connectionID)
	if err != nil {
		return nil, err
	}
	return p.Models(ctx)
}

type connectionInput struct {
	Name          *string `json:"name"`
	Provider      *string `json:"provider"`
	BaseURL       *string `json:"base_url"`
	PublicBaseURL *string `json:"public_base_url"`
	MasterKey     *string `json:"master_key"`
	DefaultTeam   *string `json:"default_team"`
	Enabled       *bool   `json:"enabled"`
}

func validURL(v string) bool {
	u, err := url.Parse(v)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" &&
		u.User == nil && u.RawQuery == "" && u.Fragment == "" && len(v) <= 500
}

func decodeConnection(w http.ResponseWriter, r *http.Request) (*connectionInput, bool) {
	in := &connectionInput{}
	if err := httpx.DecodeJSON(r, in); err != nil {
		httpx.WriteError(w, err)
		return nil, false
	}
	for _, v := range []*string{in.Name, in.Provider, in.BaseURL, in.PublicBaseURL, in.MasterKey, in.DefaultTeam} {
		if v != nil {
			*v = strings.TrimSpace(*v)
		}
	}
	for _, v := range []*string{in.BaseURL, in.PublicBaseURL} {
		if v != nil {
			*v = strings.TrimRight(*v, "/")
		}
	}
	message := ""
	switch {
	case in.Name != nil && (len([]rune(*in.Name)) < 1 || len([]rune(*in.Name)) > 100):
		message = "body/name must have between 1 and 100 characters"
	case in.Provider != nil && *in.Provider != "" && *in.Provider != "litellm":
		message = "body/provider must be litellm"
	case in.BaseURL != nil && !validURL(*in.BaseURL):
		message = "body/base_url must be an http(s) URL without credentials or query"
	case in.PublicBaseURL != nil && *in.PublicBaseURL != "" && !validURL(*in.PublicBaseURL):
		message = "body/public_base_url must be an http(s) URL without credentials or query"
	case in.MasterKey != nil && len(*in.MasterKey) > 2000, in.DefaultTeam != nil && len(*in.DefaultTeam) > 200:
		message = "body/master_key or body/default_team is too long"
	}
	if message != "" {
		httpx.WriteError(w, httpx.Validation(message))
		return nil, false
	}
	return in, true
}

func value(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}

func taken(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "23505"
}

func (h *Handler) createConnection(w http.ResponseWriter, r *http.Request) {
	if !h.requireManager(w, r) {
		return
	}
	in, ok := decodeConnection(w, r)
	if !ok {
		return
	}
	if value(in.Name) == "" || value(in.BaseURL) == "" || value(in.MasterKey) == "" {
		httpx.WriteError(w, httpx.Validation("body must have required properties 'name', 'base_url' and 'master_key'"))
		return
	}
	kind := value(in.Provider)
	if kind == "" {
		kind = "litellm"
	}
	p, err := h.Sync.Build(kind, *in.BaseURL, *in.MasterKey)
	if err != nil {
		httpx.WriteError(w, httpx.Validation(err.Error()))
		return
	}
	if r.URL.Query().Get("force") != "1" {
		ctx, cancel := context.WithTimeout(r.Context(), aigwsync.DefaultWait)
		defer cancel()
		if s := p.Status(ctx); !s.Reachable || s.Error != "" {
			reply(w, http.StatusConflict, "AIGW check failed: "+strings.ReplaceAll(s.Error, *in.MasterKey, "[redacted]"))
			return
		}
	}
	sealed, err := h.Sync.Seal(*in.MasterKey)
	if err != nil {
		h.fail(w, "Failed to create the AIGW connection", err)
		return
	}
	var id string
	err = h.DB.QueryRow(r.Context(), `
		INSERT INTO aigw_connections (name, provider, base_url, public_base_url, master_key_enc, default_team, enabled, created_by)
		VALUES ($1, $2, $3, NULLIF($4, ''), $5, NULLIF($6, ''), COALESCE($7::bool, true), $8) RETURNING id::text`,
		*in.Name, kind, *in.BaseURL, value(in.PublicBaseURL), sealed, value(in.DefaultTeam), in.Enabled,
		auth.UserFrom(r.Context()).ID).Scan(&id)
	if taken(err) {
		reply(w, http.StatusConflict, "connection_name_taken")
		return
	}
	if err != nil {
		h.fail(w, "Failed to create the AIGW connection", err)
		return
	}
	h.log(r, audit.EventAIGWConnectionCreated, map[string]any{"connection_id": id, "name": *in.Name, "base_url": *in.BaseURL})
	h.respondConnection(w, r, id)
}

func (h *Handler) updateConnection(w http.ResponseWriter, r *http.Request) {
	if !h.requireManager(w, r) {
		return
	}
	c, ok := h.connection(w, r)
	if !ok {
		return
	}
	in, ok := decodeConnection(w, r)
	if !ok {
		return
	}
	differs := func(v *string, current string) bool { return v != nil && *v != current }
	if c.Source == aigwsync.SourceEnv &&
		(differs(in.Name, c.Name) || differs(in.Provider, c.Provider) || differs(in.BaseURL, c.BaseURL) ||
			differs(in.PublicBaseURL, value(c.PublicBaseURL)) || differs(in.DefaultTeam, value(c.DefaultTeam)) || value(in.MasterKey) != "") {
		reply(w, http.StatusConflict, "connection comes from the server environment; only enabled can change")
		return
	}
	// The stored master key is never sent to an address it was not given for.
	if differs(in.BaseURL, c.BaseURL) && value(in.MasterKey) == "" {
		httpx.WriteError(w, httpx.Validation("body/master_key is required when base_url changes"))
		return
	}
	var sealed *string
	if value(in.MasterKey) != "" {
		s, err := h.Sync.Seal(*in.MasterKey)
		if err != nil {
			h.fail(w, "Failed to update the AIGW connection", err)
			return
		}
		sealed = &s
	}
	if c.Source == aigwsync.SourceEnv {
		in = &connectionInput{Enabled: in.Enabled}
	}
	kind := in.Provider
	if value(kind) == "" {
		kind = nil
	}
	_, err := h.DB.Exec(r.Context(), `
		UPDATE aigw_connections SET name = COALESCE($2, name), provider = COALESCE($3, provider), base_url = COALESCE($4, base_url),
		       public_base_url = CASE WHEN $5::text IS NULL THEN public_base_url ELSE NULLIF($5, '') END,
		       master_key_enc = COALESCE($6, master_key_enc),
		       default_team = CASE WHEN $7::text IS NULL THEN default_team ELSE NULLIF($7, '') END,
		       enabled = COALESCE($8::bool, enabled), updated_at = now()
		 WHERE id = $1`, c.ID, in.Name, kind, in.BaseURL, in.PublicBaseURL, sealed, in.DefaultTeam, in.Enabled)
	if taken(err) {
		reply(w, http.StatusConflict, "connection_name_taken")
		return
	}
	if err != nil {
		h.fail(w, "Failed to update the AIGW connection", err)
		return
	}
	h.log(r, audit.EventAIGWConnectionUpdated, map[string]any{
		"connection_id": c.ID, "name": c.Name, "base_url": in.BaseURL, "enabled": in.Enabled, "master_key_changed": sealed != nil,
	})
	h.Sync.SyncAll()
	h.respondConnection(w, r, c.ID)
}

var errInUse = errors.New("connection in use")

func (h *Handler) deleteConnection(w http.ResponseWriter, r *http.Request) {
	if !h.requireManager(w, r) {
		return
	}
	c, ok := h.connection(w, r)
	if !ok {
		return
	}
	if c.Source == aigwsync.SourceEnv {
		reply(w, http.StatusConflict, "connection comes from the server environment; disable it instead")
		return
	}
	err := h.DB.Transaction(r.Context(), func(tx pgx.Tx) error {
		ctx := r.Context()
		if _, err := tx.Exec(ctx, `SELECT 1 FROM aigw_connections WHERE id = $1 FOR UPDATE`, c.ID); err != nil {
			return err
		}
		// In use: a live agent, or a key AIGW still holds.
		var used bool
		if err := tx.QueryRow(ctx, `
			SELECT EXISTS (SELECT 1 FROM agents WHERE llm_connection_id = $1 AND status <> 'revoked')
			    OR EXISTS (SELECT 1 FROM agent_llm_keys WHERE connection_id = $1 AND state <> 'deleted')
			    OR EXISTS (SELECT 1 FROM llm_retired_keys WHERE connection_id = $1 AND deleted_at IS NULL)`, c.ID).Scan(&used); err != nil {
			return err
		}
		if used {
			return errInUse
		}
		for _, query := range []string{
			`UPDATE agents SET llm_connection_id = NULL WHERE llm_connection_id = $1`,
			`DELETE FROM agent_llm_keys WHERE connection_id = $1`,
			`DELETE FROM llm_retired_keys WHERE connection_id = $1`,
			`DELETE FROM aigw_connections WHERE id = $1`,
		} {
			if _, err := tx.Exec(ctx, query, c.ID); err != nil {
				return err
			}
		}
		return nil
	})
	if errors.Is(err, errInUse) {
		reply(w, http.StatusConflict, "connection is in use by agents or still holds their keys")
		return
	}
	if err != nil {
		h.fail(w, "Failed to delete the AIGW connection", err)
		return
	}
	h.log(r, audit.EventAIGWConnectionDeleted, map[string]any{"connection_id": c.ID, "name": c.Name})
	httpx.JSON(w, http.StatusOK, map[string]any{"success": true})
}

func (h *Handler) rotateIntrospectToken(w http.ResponseWriter, r *http.Request) {
	if !h.requireManager(w, r) {
		return
	}
	c, ok := h.connection(w, r)
	if !ok {
		return
	}
	if c.Source == aigwsync.SourceEnv {
		reply(w, http.StatusConflict, "set AIGW_INTROSPECT_TOKEN in the server environment")
		return
	}
	token := introspectPrefix + security.RandomToken(32)
	// updated_at stays: the adapter does not depend on this token.
	if _, err := h.DB.Exec(r.Context(), `UPDATE aigw_connections SET introspect_token_hash = $2 WHERE id = $1`,
		c.ID, security.SHA256Hex(token)); err != nil {
		h.fail(w, "Failed to rotate the introspect token", err)
		return
	}
	h.log(r, audit.EventAIGWIntrospectTokenRotated, map[string]any{"connection_id": c.ID, "name": c.Name})
	w.Header().Set("Cache-Control", "no-store")
	httpx.JSON(w, http.StatusOK, map[string]any{"token": token})
}
