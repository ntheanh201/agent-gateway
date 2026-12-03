package tasks

import (
	"context"
	"encoding/json"

	"mcp-relay/api/internal/database"
)

// TaskChainValidationResult mirrors the Node result shape.
type TaskChainValidationResult struct {
	Valid bool
	Error string
}

// ValidateTaskChain validates that a task can call another task as an output
// action. It reproduces the exact checks and messages of
// task-chain-validation.ts: source lookup → target lookup → active → ownership
// → self-reference → cycle (BFS) → depth (max 5).
func ValidateTaskChain(ctx context.Context, db *database.DB, sourceTaskID, targetTaskSlug, userID string) TaskChainValidationResult {
	var (
		sourceID, sourceSlug, sourceOwner string
		sourceOutput                      []byte
	)
	if err := db.QueryRow(ctx,
		`SELECT id, slug, owner_id, output_config FROM tasks WHERE id = $1`, sourceTaskID,
	).Scan(&sourceID, &sourceSlug, &sourceOwner, &sourceOutput); err != nil {
		return invalidChain(err)
	}

	var (
		targetID, targetSlug, targetOwner string
		targetActive                      bool
		targetOutput                      []byte
	)
	if err := db.QueryRow(ctx,
		`SELECT id, slug, owner_id, is_active, output_config FROM tasks WHERE slug = $1`, targetTaskSlug,
	).Scan(&targetID, &targetSlug, &targetOwner, &targetActive, &targetOutput); err != nil {
		if database.IsNoRows(err) {
			return TaskChainValidationResult{Error: "Target task does not exist"}
		}
		return invalidChain(err)
	}

	if !targetActive {
		return TaskChainValidationResult{Error: "Target task is not active"}
	}
	if sourceOwner != userID || targetOwner != userID {
		return TaskChainValidationResult{Error: "Tasks must belong to the same user"}
	}
	if sourceID == targetID {
		return TaskChainValidationResult{Error: "Task cannot call itself"}
	}
	if result := detectCycle(ctx, db, targetID, sourceID); !result.Valid {
		return result
	}
	return checkChainDepth(ctx, db, sourceID, 0)
}

func invalidChain(err error) TaskChainValidationResult {
	if err != nil && err.Error() != "" {
		return TaskChainValidationResult{Error: "Failed to validate task chain"}
	}
	return TaskChainValidationResult{Error: "Failed to validate task chain"}
}

// detectCycle reports whether following `task` output edges from startTaskID
// reaches endTaskID (which would create a cycle once the new edge is added).
func detectCycle(ctx context.Context, db *database.DB, startTaskID, endTaskID string) TaskChainValidationResult {
	visited := map[string]struct{}{}
	queue := []string{startTaskID}

	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		if current == endTaskID {
			return TaskChainValidationResult{Error: "Cyclic task call detected"}
		}
		if _, seen := visited[current]; seen {
			continue
		}
		visited[current] = struct{}{}

		var output []byte
		if err := db.QueryRow(ctx, `SELECT output_config FROM tasks WHERE id = $1`, current).Scan(&output); err != nil {
			return invalidChain(err)
		}
		if target, ok := outputConfigEdge(output); ok {
			if next, ok := taskIDBySlug(ctx, db, target); ok {
				queue = append(queue, next)
			}
		}
	}
	return TaskChainValidationResult{Valid: true}
}

// checkChainDepth walks the source task's *current* chain, mirroring the Node
// implementation (the new edge is not part of the depth computation yet).
func checkChainDepth(ctx context.Context, db *database.DB, taskID string, currentDepth int) TaskChainValidationResult {
	if currentDepth >= MaxChainDepth {
		return TaskChainValidationResult{Error: chainDepthMessage()}
	}
	var output []byte
	if err := db.QueryRow(ctx, `SELECT output_config FROM tasks WHERE id = $1`, taskID).Scan(&output); err != nil {
		if database.IsNoRows(err) {
			return TaskChainValidationResult{Valid: true}
		}
		return invalidChain(err)
	}
	if target, ok := outputConfigEdge(output); ok {
		if next, ok := taskIDBySlug(ctx, db, target); ok {
			return checkChainDepth(ctx, db, next, currentDepth+1)
		}
	}
	return TaskChainValidationResult{Valid: true}
}

func chainDepthMessage() string {
	return "Task chain exceeds maximum depth of " + itoa(MaxChainDepth)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	digits := []byte{}
	neg := n < 0
	if neg {
		n = -n
	}
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	if neg {
		return "-" + string(digits)
	}
	return string(digits)
}

// outputConfigEdge extracts the target slug from a task output_config when the
// action is `task` and a target is present.
func outputConfigEdge(raw []byte) (string, bool) {
	if len(raw) == 0 {
		return "", false
	}
	var cfg struct {
		Action string         `json:"action"`
		Config map[string]any `json:"config"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return "", false
	}
	if cfg.Action != ActionTask || cfg.Config == nil {
		return "", false
	}
	target, _ := cfg.Config["task"].(string)
	if target == "" {
		return "", false
	}
	return target, true
}

func taskIDBySlug(ctx context.Context, db *database.DB, slug string) (string, bool) {
	var id string
	if err := db.QueryRow(ctx, `SELECT id FROM tasks WHERE slug = $1`, slug).Scan(&id); err != nil {
		return "", false
	}
	return id, true
}
