package agents

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"mcp-relay/api/internal/database"
)

// Audiences: who an agent may act for.
const (
	AudienceOwner = "owner" // its owner only, on the agent's own profile
	AudienceUsers = "users" // every user who granted it, on that user's profile
)

// ValidAudience reports whether v is a known audience.
func ValidAudience(v string) bool { return v == AudienceOwner || v == AudienceUsers }

// Reasons a grant ended.
const (
	GrantEndRevoked         = "revoked"
	GrantEndExpired         = "expired"
	GrantEndAgentRevoked    = "agent_revoked"
	GrantEndAudienceChanged = "audience_changed"
)

// Grant lets one agent act for one user (AAP §7).
type Grant struct {
	ID           string
	AgentID      string
	UserID       string
	ProfileID    string
	MaxRisk      string
	AllowedTools []string // empty: every tool the agent may use
	ExpiresAt    *time.Time
}

// grantLive is the condition, on grants g joined to its profile p, for a grant
// to be usable: not ended, not expired, and its profile still the user's.
const grantLive = `g.revoked_at IS NULL AND (g.expires_at IS NULL OR g.expires_at > now()) AND p.user_id = g.user_id`

const grantSelect = `SELECT g.id::text, g.agent_id::text, g.user_id::text, g.profile_id::text, g.max_risk,
	g.allowed_tools, g.expires_at FROM grants g JOIN profiles p ON p.id = g.profile_id WHERE ` + grantLive

func scanGrant(row interface{ Scan(...any) error }) (*Grant, error) {
	var (
		g     Grant
		tools []byte
	)
	if err := row.Scan(&g.ID, &g.AgentID, &g.UserID, &g.ProfileID, &g.MaxRisk, &tools, &g.ExpiresAt); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(tools, &g.AllowedTools); err != nil {
		return nil, err // never widen to "every tool" on bad data
	}
	return &g, nil
}

// LiveGrant returns the usable grant of (agent, user), or nil. It is read on
// every request, so a revocation applies to the very next one.
func LiveGrant(ctx context.Context, db *database.DB, agentID, userID string) (*Grant, error) {
	g, err := scanGrant(db.QueryRow(ctx, grantSelect+` AND g.agent_id = $1 AND g.user_id = $2`, agentID, userID))
	if database.IsNoRows(err) {
		return nil, nil
	}
	return g, err
}

// LiveGrants lists the usable grants of an agent, oldest first.
func LiveGrants(ctx context.Context, db *database.DB, agentID string) ([]*Grant, error) {
	rows, err := db.Query(ctx, grantSelect+` AND g.agent_id = $1 ORDER BY g.created_at`, agentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Grant{}
	for rows.Next() {
		g, err := scanGrant(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// TouchGrant records that a grant was used.
func TouchGrant(ctx context.Context, db *database.DB, id string) error {
	_, err := db.Exec(ctx, `UPDATE grants SET last_used_at = now() WHERE id = $1`, id)
	return err
}

// GrantEndedReason says why the grant with this id can no longer be used for
// (agent, user, profile), or "" when it still can.
func GrantEndedReason(ctx context.Context, db *database.DB, grantID, agentID, userID, profileID string) (*Grant, string, error) {
	g, err := LiveGrant(ctx, db, agentID, userID)
	if err != nil {
		return nil, "", err
	}
	if g != nil && g.ID == grantID && g.ProfileID == profileID {
		return g, "", nil
	}
	var expired bool
	err = db.QueryRow(ctx, `
		SELECT COALESCE(ended_reason = 'expired' OR (revoked_at IS NULL AND expires_at <= now()), false)
		  FROM grants WHERE id = $1`, grantID).Scan(&expired)
	if err != nil && !database.IsNoRows(err) {
		return nil, "", err
	}
	if expired {
		return nil, "grant expired", nil
	}
	return nil, "grant revoked", nil
}

// Effective is the agent as it may act under a grant: the lower maximum risk,
// the tools allowed by both, and the user's profile (AAP §7.6). The result is a
// copy.
func Effective(a *Agent, g *Grant) *Agent {
	out := *a
	out.GrantID = g.ID
	out.ProfileID = g.ProfileID
	if RiskAbove(a.MaxRisk, g.MaxRisk) {
		out.MaxRisk, out.grantRisk = g.MaxRisk, true
	}
	out.grantTools = slices.Clone(g.AllowedTools)
	return &out
}

// Scopes renders the effective maximum risk and tool list. An empty list means
// every tool of the profile; none is true when agent and grant share no tool.
func (a *Agent) Scopes() (maxRisk string, tools []string, none bool) {
	list := a.AllowedTools
	if len(a.grantTools) > 0 {
		list = a.grantTools
	}
	tools = []string{}
	for _, name := range list {
		if a.AllowsTool(name) {
			tools = append(tools, name)
		}
	}
	return a.MaxRisk, tools, len(list) > 0 && len(tools) == 0
}

// ResolveActFor maps an Act-For value (user id, email or
// external:<system>:<id>) to a user id, or "" when it names nobody. A chat
// identity link is honoured only for the agent that redeemed its code, so an
// agent cannot plant an identity that other agents would then trust.
func ResolveActFor(ctx context.Context, db *database.DB, agentID, value string) (string, error) {
	value = strings.TrimSpace(value)
	var (
		query string
		args  []any
	)
	switch {
	case strings.HasPrefix(value, externalPrefix):
		system, id, ok := ParseExternal(value)
		if !ok {
			return "", nil
		}
		query, args = `SELECT user_id::text FROM user_links WHERE system = $1 AND external_id = $2 AND linked_by_agent_id = $3`, []any{system, id, agentID}
	case strings.Contains(value, "@"):
		// An address shared by two accounts names nobody.
		query = `SELECT min(id::text) FROM users WHERE lower(email) = lower($1) HAVING count(*) = 1`
		args = []any{value}
	case uuidPattern.MatchString(value):
		query, args = `SELECT id::text FROM users WHERE id = $1`, []any{value}
	default:
		return "", nil
	}
	var id string
	err := db.QueryRow(ctx, query, args...).Scan(&id)
	if database.IsNoRows(err) {
		return "", nil
	}
	return id, err
}
