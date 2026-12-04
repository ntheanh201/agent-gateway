// Package toolpins records the hash of every upstream tool's name, description
// and input schema the first time it is seen, and marks the tool "changed" when
// the upstream serves something else. A changed tool is hidden from agents and
// refused at call time until an admin re-approves it: the tool-poisoning
// defence (re-approve a tool when its description changes).
package toolpins

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"mcp-relay/api/internal/audit"
	"mcp-relay/api/internal/database"
)

// State values.
const (
	StateOK      = "ok"
	StateChanged = "changed"
)

// ErrNotChanged is returned when a tool change is approved but is no longer
// pending (for example the upstream reverted in the meantime).
var ErrNotChanged = errors.New("tool change is not pending")

// Tool is one tool as the upstream serves it.
type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"input_schema"`
}

// Pin is one row of tool_pins.
type Pin struct {
	ID           string          `json:"id"`
	ServerID     string          `json:"server_id"`
	ToolName     string          `json:"tool_name"`
	Hash         string          `json:"hash"`
	ApprovedHash string          `json:"approved_hash"`
	State        string          `json:"state"`
	Snapshot     json.RawMessage `json:"snapshot"`
	Previous     json.RawMessage `json:"previous"`
	ApprovedBy   *string         `json:"approved_by"`
	ApprovedAt   *time.Time      `json:"approved_at"`
	FirstSeenAt  time.Time       `json:"first_seen_at"`
	ChangedAt    *time.Time      `json:"changed_at"`
	RejectedBy   *string         `json:"rejected_by"`
	RejectedAt   *time.Time      `json:"rejected_at"`
}

// Hash is the pin of one tool definition. Description and schema are hashed as
// served, so a re-worded description or a widened schema both count as changes.
func Hash(t Tool) string {
	schema := t.InputSchema
	if len(schema) == 0 {
		schema = json.RawMessage(`null`)
	}
	// Compact the schema so formatting changes are not treated as a change.
	var compacted any
	if json.Unmarshal(schema, &compacted) == nil {
		if raw, err := json.Marshal(compacted); err == nil {
			schema = raw
		}
	}
	payload, _ := json.Marshal([]any{t.Name, t.Description, json.RawMessage(schema)})
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:])
}

type snapshot struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"input_schema"`
}

// Sync compares what the upstream serves with the pins of one server and
// writes the differences. First sight pins a tool as approved. A tool whose
// hash differs from its approved hash becomes changed (once, with a gateway
// event and an audit row); a tool whose upstream reverted becomes ok again.
// The returned map is the state of every tool in tools.
func Sync(ctx context.Context, db *database.DB, serverID string, tools []Tool) (map[string]Pin, error) {
	var (
		serverName string
		owner      string
	)
	if err := db.QueryRow(ctx,
		`SELECT name, submitter_id::text FROM mcp_servers WHERE id = $1`, serverID).
		Scan(&serverName, &owner); err != nil {
		return nil, fmt.Errorf("load server for tool pins: %w", err)
	}

	pins, err := load(ctx, db, serverID)
	if err != nil {
		return nil, err
	}

	out := make(map[string]Pin, len(tools))
	for _, tool := range tools {
		hash := Hash(tool)
		snap, _ := json.Marshal(snapshot{Name: tool.Name, Description: tool.Description, InputSchema: tool.InputSchema})
		pin, ok := pins[tool.Name]
		if !ok {
			created, err := insert(ctx, db, serverID, tool.Name, hash, snap)
			if err != nil {
				return nil, err
			}
			out[tool.Name] = created
			continue
		}
		switch {
		case pin.State == StateOK && pin.Hash != hash:
			changed, err := markChanged(ctx, db, serverID, serverName, owner, pin, hash, snap)
			if err != nil {
				return nil, err
			}
			out[tool.Name] = changed
		case pin.State == StateChanged && pin.ApprovedHash == hash:
			// The upstream went back to the approved definition.
			reverted, err := scan(ctx, db.QueryRow(ctx, `
				UPDATE tool_pins SET state = 'ok', hash = $2, snapshot = $3, previous = NULL, changed_at = NULL
				 WHERE id = $1 AND state = 'changed' AND approved_hash = $2
				 RETURNING `+columns, pin.ID, hash, snap))
			if err != nil {
				return nil, err
			}
			out[tool.Name] = reverted
		case pin.Hash != hash:
			// Already changed; keep the pin current so a later approval pins
			// exactly what the upstream serves now.
			updated, err := scan(ctx, db.QueryRow(ctx, `
				UPDATE tool_pins SET hash = $2, snapshot = $3 WHERE id = $1
				 RETURNING `+columns, pin.ID, hash, snap))
			if err != nil {
				return nil, err
			}
			out[tool.Name] = updated
		default:
			out[tool.Name] = pin
		}
	}
	return out, nil
}

func insert(ctx context.Context, db *database.DB, serverID, name, hash string, snap json.RawMessage) (Pin, error) {
	return scan(ctx, db.QueryRow(ctx, `
		INSERT INTO tool_pins (server_id, tool_name, hash, approved_hash, snapshot, approved_at)
		VALUES ($1, $2, $3, $3, $4, now())
		ON CONFLICT (server_id, tool_name) DO UPDATE SET hash = EXCLUDED.hash, snapshot = EXCLUDED.snapshot
		RETURNING `+columns, serverID, name, hash, snap))
}

func markChanged(ctx context.Context, db *database.DB, serverID, serverName, owner string, pin Pin, hash string, snap json.RawMessage) (Pin, error) {
	changed, err := scan(ctx, db.QueryRow(ctx, `
		UPDATE tool_pins
		   SET state = 'changed', hash = $2, snapshot = $3, previous = COALESCE(snapshot, previous),
		       changed_at = now(), rejected_by = NULL, rejected_at = NULL
		 WHERE id = $1
		 RETURNING `+columns, pin.ID, hash, snap))
	if err != nil {
		return Pin{}, err
	}
	// One gateway event and one audit row per change, not per listing.
	findings, _ := json.Marshal([]map[string]any{{
		"type":   "tool_changed",
		"detail": "the tool description or input schema changed; hidden until an admin re-approves it",
		"tool":   pin.ToolName,
		"server": serverName,
	}})
	if _, err := db.Exec(ctx, `
		INSERT INTO gateway_events (client, tool_name, server_id, risk, decision, findings)
		VALUES ('registry', $1, $2, 'write', 'blocked', $3)`,
		pin.ToolName, serverID, string(findings)); err != nil {
		// Event recording must not lose the pin change.
		_ = err
	}
	audit.New(db).MustLog(ctx, audit.EventToolChanged, owner, map[string]any{
		"server_id":       serverID,
		"server_name":     serverName,
		"tool":            pin.ToolName,
		"previous_hash":   pin.Hash,
		"hash":            hash,
		"previous":        json.RawMessage(pin.Snapshot),
		"snapshot":        json.RawMessage(snap),
		"requires_review": true,
	})
	return changed, nil
}

// Approve re-approves a changed tool: its current definition becomes the
// approved one and it is visible to agents again.
func Approve(ctx context.Context, db *database.DB, pinID, userID string) (Pin, error) {
	return scan(ctx, db.QueryRow(ctx, `
		UPDATE tool_pins
		   SET approved_hash = hash, approved_by = $2, approved_at = now(),
		       state = 'ok', changed_at = NULL, rejected_by = NULL, rejected_at = NULL
		 WHERE id = $1 AND state = 'changed'
		 RETURNING `+columns, pinID, userID))
}

// Reject records that an admin refused the change. The tool stays hidden; a
// later upstream definition equal to the approved one makes it visible again.
func Reject(ctx context.Context, db *database.DB, pinID, userID string) (Pin, error) {
	return scan(ctx, db.QueryRow(ctx, `
		UPDATE tool_pins SET rejected_by = $2, rejected_at = now()
		 WHERE id = $1 AND state = 'changed'
		 RETURNING `+columns, pinID, userID))
}

// List returns pins, newest change first.
func List(ctx context.Context, db *database.DB, state string, limit int) ([]PinRow, error) {
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	query := `
		SELECT tp.id, tp.server_id, ms.name, tp.tool_name, tp.hash, tp.approved_hash, tp.state,
		       tp.snapshot, tp.previous, tp.approved_by::text, tp.approved_at, tp.first_seen_at,
		       tp.changed_at, tp.rejected_by::text, tp.rejected_at
		  FROM tool_pins tp
		  JOIN mcp_servers ms ON ms.id = tp.server_id`
	args := []any{}
	if state != "" && state != "all" {
		args = append(args, state)
		query += ` WHERE tp.state = $1`
	}
	query += fmt.Sprintf(` ORDER BY COALESCE(tp.changed_at, tp.first_seen_at) DESC LIMIT %d`, limit)

	rows, err := db.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PinRow{}
	for rows.Next() {
		var row PinRow
		if err := rows.Scan(&row.ID, &row.ServerID, &row.ServerName, &row.ToolName, &row.Hash,
			&row.ApprovedHash, &row.State, &row.Snapshot, &row.Previous, &row.ApprovedBy,
			&row.ApprovedAt, &row.FirstSeenAt, &row.ChangedAt, &row.RejectedBy, &row.RejectedAt); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// PinRow is a pin joined with its server's name.
type PinRow struct {
	Pin
	ServerName string
}

func load(ctx context.Context, db *database.DB, serverID string) (map[string]Pin, error) {
	rows, err := db.Query(ctx, `SELECT `+columns+` FROM tool_pins WHERE server_id = $1`, serverID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]Pin{}
	for rows.Next() {
		pin, err := scanRow(rows)
		if err != nil {
			return nil, err
		}
		out[pin.ToolName] = pin
	}
	return out, rows.Err()
}

const columns = `id, server_id, tool_name, hash, approved_hash, state, snapshot, previous,
	approved_by::text, approved_at, first_seen_at, changed_at, rejected_by::text, rejected_at`

type rowScanner interface {
	Scan(dest ...any) error
}

func scan(ctx context.Context, row rowScanner) (Pin, error) {
	return scanRow(row)
}

func scanRow(row rowScanner) (Pin, error) {
	var pin Pin
	err := row.Scan(&pin.ID, &pin.ServerID, &pin.ToolName, &pin.Hash, &pin.ApprovedHash, &pin.State,
		&pin.Snapshot, &pin.Previous, &pin.ApprovedBy, &pin.ApprovedAt, &pin.FirstSeenAt,
		&pin.ChangedAt, &pin.RejectedBy, &pin.RejectedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Pin{}, ErrNotChanged
	}
	return pin, err
}
