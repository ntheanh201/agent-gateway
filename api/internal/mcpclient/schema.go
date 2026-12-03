package mcpclient

import (
	"context"

	"mcp-relay/api/internal/database"
)

// EnsureTables applies the idempotent definitions for the MCP session and queue
// tables used by the proxy.
func EnsureTables(ctx context.Context, db *database.DB) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS sse_session_queue (
			id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
			sse_session_id text NOT NULL,
			data jsonb NOT NULL,
			created_at timestamptz DEFAULT now()
		)`,
		`CREATE INDEX IF NOT EXISTS sse_session_queue_session_idx
			ON sse_session_queue (sse_session_id, created_at)`,
		`CREATE TABLE IF NOT EXISTS mcp_sessions (
			id bytea PRIMARY KEY,
			session_id text NOT NULL UNIQUE,
			profile_id uuid NOT NULL,
			user_id uuid NOT NULL,
			server_process_id text,
			data jsonb,
			created_at timestamptz DEFAULT now(),
			last_activity timestamptz DEFAULT now()
		)`,
		`CREATE TABLE IF NOT EXISTS mcp_session_queue (
			id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
			mcp_session_id text NOT NULL,
			stream_id text,
			message_type text NOT NULL,
			data jsonb NOT NULL,
			processed boolean NOT NULL DEFAULT false,
			created_at timestamptz DEFAULT now()
		)`,
		`CREATE INDEX IF NOT EXISTS mcp_session_queue_session_idx
			ON mcp_session_queue (mcp_session_id, processed, created_at)`,
		`CREATE TABLE IF NOT EXISTS mcp_active_streams (
			session_id text PRIMARY KEY,
			stream_id text NOT NULL,
			server_process_id text,
			stream_type text,
			started_at timestamptz DEFAULT now(),
			last_heartbeat timestamptz DEFAULT now()
		)`,
		`CREATE TABLE IF NOT EXISTS mcp_session_events (
			id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
			stream_id text NOT NULL,
			event_id text NOT NULL,
			session_id text,
			message jsonb NOT NULL,
			sequence_num bigserial,
			created_at timestamptz DEFAULT now()
		)`,
	}
	for _, stmt := range stmts {
		if _, err := db.Exec(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}
