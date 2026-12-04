package aigwsync

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"mcp-relay/api/internal/agents"
	"mcp-relay/api/internal/aigw"
	"mcp-relay/api/internal/audit"
)

// Refused says why a key may not be issued (HTTP 409).
type Refused struct{ Reason string }

func (r *Refused) Error() string { return r.Reason }

// ErrNotConfigured is returned when the agent has no usable AIGW connection.
var ErrNotConfigured = &Refused{"AIGW is not configured"}

// Issued is a fresh key and where to use it.
type Issued struct {
	aigw.IssuedKey
	PublicBaseURL string
}

// Issue creates the agent's LLM key, replacing any previous one. The old key
// is deleted first: if AIGW cannot delete it, no second key is handed out. The
// secret is only returned, never stored or logged.
func (s *Syncer) Issue(ctx context.Context, agentID, actorID string) (Issued, error) {
	var none Issued
	// A client that goes away must not leave the rotation half done.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.wait())
	defer cancel()
	unlock, err := s.lock(ctx, agentID)
	if err != nil {
		return none, fmt.Errorf("another AIGW operation on this agent is still running: %w", err)
	}
	defer unlock()
	d, err := s.load(ctx, agentID)
	if err != nil {
		return none, err
	}
	switch {
	case d == nil:
		return none, &Refused{"agent no longer exists"}
	case d.status != agents.StatusActive:
		return none, &Refused{"agent is " + d.status + "; only an active agent can get an LLM key"}
	case !d.enabled:
		return none, &Refused{"LLM access is not enabled for this agent"}
	case len(d.spec.Models) == 0:
		return none, &Refused{"allow at least one model before issuing a key"}
	case d.killSwitch:
		return none, &Refused{"gateway kill switch is on"}
	case d.connectionID == "":
		return none, ErrNotConfigured
	}
	provider, conn, err := s.Provider(ctx, d.connectionID)
	if conn != nil && !conn.Enabled {
		return none, &Refused{"the agent's AIGW connection is disabled"}
	}
	if err != nil {
		return none, err
	}
	d.spec.TeamID = conn.team()
	available, err := provider.Models(ctx)
	if err != nil {
		return none, fmt.Errorf("list AIGW models: %w", err)
	}
	for _, model := range d.spec.Models {
		if !slices.Contains(available, model) {
			return none, &Refused{"model " + model + " is not available in AIGW"}
		}
	}

	old, err := s.key(ctx, d.id)
	if err != nil {
		return none, err
	}
	if old != nil && old.state != StateDeleted {
		oldProvider, oldConn, err := s.Provider(ctx, old.connectionID)
		if oldConn != nil && !oldConn.Enabled {
			return none, &Refused{"the connection holding the current key is disabled"}
		}
		if err != nil {
			return none, err
		}
		pullCtx, stop := context.WithTimeout(ctx, s.wait()/4)
		if err := s.pullCalls(pullCtx, oldProvider, d.id, old.externalID, old.createdAt); err != nil {
			s.warn("failed to pull LLM calls", "agent_id", d.id, "error", err)
		}
		stop()
		if err := oldProvider.DeleteKey(ctx, old.externalID); err != nil && !errors.Is(err, aigw.ErrNotFound) {
			return none, errors.Join(fmt.Errorf("delete the old key: %w", err),
				s.record(ctx, d.id, StateError, new(errorText(err)), old))
		}
		if err := s.record(ctx, d.id, StateDeleted, nil, old); err != nil {
			return none, err
		}
		s.audit(ctx, audit.EventAgentLLMKeyDeleted, actorID, details(d, old, "rotated"))
	}

	issued, err := provider.CreateKey(ctx, d.spec)
	if err != nil {
		if old != nil {
			err = errors.Join(err, s.record(ctx, d.id, StateDeleted, new(errorText(err)), old))
		}
		return none, fmt.Errorf("create the key: %w", err)
	}
	dbCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer stop()
	err = s.DB.Transaction(dbCtx, func(tx pgx.Tx) error {
		var connectionID string
		if err := tx.QueryRow(dbCtx, `SELECT COALESCE(llm_connection_id::text, '') FROM agents WHERE id = $1 FOR UPDATE`, d.id).
			Scan(&connectionID); err != nil {
			return err
		}
		if connectionID != d.connectionID {
			return &Refused{"the agent's AIGW connection changed; issue the key again"}
		}
		if old != nil {
			if _, err := tx.Exec(dbCtx, `
				INSERT INTO llm_retired_keys (external_id, connection_id, agent_id, owner_id, deleted_at)
				VALUES ($1, $2, $3, $4, now()) ON CONFLICT (external_id) DO NOTHING`,
				old.externalID, old.connectionID, d.id, d.ownerID); err != nil {
				return err
			}
		}
		_, err := tx.Exec(dbCtx, `
			INSERT INTO agent_llm_keys (agent_id, provider, external_id, key_prefix, state, synced_at, applied_blocked, applied_spec, connection_id)
			VALUES ($1, $2, $3, $4, 'active', now(), false, $5, $6)
			ON CONFLICT (agent_id) DO UPDATE SET connection_id = EXCLUDED.connection_id, provider = EXCLUDED.provider, external_id = EXCLUDED.external_id,
			       key_prefix = EXCLUDED.key_prefix, state = 'active', last_error = NULL, spend_usd = 0,
			       budget_reset_at = NULL, synced_at = now(), created_at = now(), updated_at = now(),
			       applied_blocked = false, applied_spec = EXCLUDED.applied_spec`,
			d.id, provider.Name(), issued.ExternalID, issued.Prefix, specHash(d.spec), d.connectionID)
		return err
	})
	if err != nil {
		// Never leave a key in AIGW that nothing tracks.
		delCtx, done := context.WithTimeout(context.WithoutCancel(ctx), s.wait())
		defer done()
		if cleanup := provider.DeleteKey(delCtx, issued.ExternalID); cleanup != nil {
			s.warn("failed to delete an untracked AIGW key", "agent_id", d.id, "error", cleanup)
		}
		return none, err
	}
	s.audit(ctx, audit.EventAgentLLMKeyIssued, actorID, map[string]any{
		"agent_id": d.id, "agent_name": d.name, "key_prefix": issued.Prefix, "models": d.spec.Models, "rotated": old != nil,
		"connection": conn.Name,
	})
	return Issued{IssuedKey: issued, PublicBaseURL: conn.PublicURL()}, nil
}
