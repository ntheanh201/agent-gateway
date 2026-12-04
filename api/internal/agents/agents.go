// Package agents holds the Agent identity: a registered, governed caller of the
// profile MCP endpoints with an owner, a status, maximum permissions and limits.
package agents

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	"mcp-relay/api/internal/database"
	"mcp-relay/api/internal/policy"
	"mcp-relay/api/internal/security"
)

// Agent states.
const (
	StatusPending   = "pending"
	StatusActive    = "active"
	StatusSuspended = "suspended"
	StatusRevoked   = "revoked"
)

// Agent kinds: hosted agents work through a profile of this gateway; external
// ones run elsewhere and are declared by their team.
const (
	KindHosted   = "hosted"
	KindExternal = "external"
)

// Who may call an external agent over A2A.
const (
	CallersAllowlist  = "allowlist"
	CallersRegistered = "registered" // any active agent
)

// Gateway setting keys.
const (
	SettingKillSwitch        = "kill_switch"
	SettingRequireRegistered = "require_registered_agents"
)

// KeyPrefix marks agent keys. They only authenticate profile MCP endpoints.
const KeyPrefix = "agt_"

// MaxActiveKeys allows one key in use plus one being rotated in.
const MaxActiveKeys = 2

const shownPrefixLength = len(KeyPrefix) + 6

// NewKey returns a fresh key, its display prefix and the hash to store (the
// same hashing as personal API keys).
func NewKey() (key, prefix, hash string) {
	key = KeyPrefix + security.RandomToken(32)
	return key, key[:shownPrefixLength], security.SHA256Hex(key)
}

// IsKey reports whether a bearer token is an agent key.
func IsKey(token string) bool { return strings.HasPrefix(token, KeyPrefix) }

// riskRank orders risk classes; anything unknown outranks every maximum.
func riskRank(risk string) int {
	switch risk {
	case "read":
		return 1
	case "write":
		return 2
	case "destructive":
		return 3
	}
	return 4
}

// ValidMaxRisk reports whether risk may be used as an agent maximum.
func ValidMaxRisk(risk string) bool { return riskRank(risk) <= 3 }

// RiskAbove reports whether risk exceeds max.
func RiskAbove(risk, max string) bool { return riskRank(risk) > riskRank(max) }

// Agent is the enforcement view of a registered agent.
type Agent struct {
	ID              string
	Name            string
	OwnerID         string
	ProfileID       string // "": an external agent without a profile (no MCP access)
	Kind            string // KindHosted or KindExternal
	Status          string
	MaxRisk         string
	AllowedTools    []string
	RatePerMinute   int
	CallsPerDay     int
	ProposalsPerDay int
	Audience        string // AudienceOwner or AudienceUsers

	// Set on the effective view of an agent acting under a Grant (see
	// Effective): the grant narrows MaxRisk and the tools.
	GrantID    string
	grantRisk  bool     // MaxRisk comes from the grant
	grantTools []string // empty: the grant does not restrict tools
}

// AllowsTool applies allowed_tools (prefixed names; empty allows every tool)
// and, under a Grant, the granted tools.
func (a *Agent) AllowsTool(name string) bool {
	return a.agentAllows(name) && (len(a.grantTools) == 0 || slices.Contains(a.grantTools, name))
}

func (a *Agent) agentAllows(name string) bool {
	return len(a.AllowedTools) == 0 || slices.Contains(a.AllowedTools, name)
}

// PolicyViolation returns why the agent may not use a tool of this risk, or "".
func (a *Agent) PolicyViolation(toolName, risk string) string {
	if !a.agentAllows(toolName) {
		return "tool is not in the agent's allowed tools"
	}
	if !a.AllowsTool(toolName) {
		return "tool is not in the granted tools"
	}
	if RiskAbove(risk, a.MaxRisk) {
		if a.grantRisk {
			return "exceeds granted max risk " + a.MaxRisk
		}
		return "exceeds agent max risk " + a.MaxRisk
	}
	return ""
}

// Caller is how a request to an MCP endpoint authenticated. At most one of
// KeyID and OAuthClientID is set; neither means a personal key or a session.
// AgentAPI marks the /agent/v1 surface, where the acting user comes from
// Act-For; only there may an agent with audience 'users' be used.
type Caller struct {
	KeyID         string
	OAuthClientID string
	AgentAPI      bool
}

type callerCtxKey struct{}

// WithCaller marks ctx as coming from an MCP endpoint.
func WithCaller(ctx context.Context, c Caller) context.Context {
	return context.WithValue(ctx, callerCtxKey{}, c)
}

// CallerFrom returns the MCP caller. ok is false for internal callers (task
// runner), which are not subject to require_registered_agents.
func CallerFrom(ctx context.Context) (Caller, bool) {
	c, ok := ctx.Value(callerCtxKey{}).(Caller)
	return c, ok
}

// Denial is a refusal of a caller, with the HTTP status the endpoint returns.
type Denial struct {
	Status  int
	Message string
}

func (d *Denial) Error() string { return d.Message }

func deny(status int, message string) *Denial { return &Denial{Status: status, Message: message} }

// Settings are the gateway-wide switches.
type Settings struct {
	KillSwitch              bool `json:"kill_switch"`
	RequireRegisteredAgents bool `json:"require_registered_agents"`
	// PolicyDefault is what happens to a call no access policy decides:
	// "legacy" (the risk rules) or "deny".
	PolicyDefault string `json:"policy_default"`
}

// LoadSettings reads the switches; a missing row means off.
func LoadSettings(ctx context.Context, db *database.DB) (Settings, error) {
	var s Settings
	err := db.QueryRow(ctx, `
		SELECT COALESCE(bool_or(value = 'true'::jsonb) FILTER (WHERE key = $1), false),
		       COALESCE(bool_or(value = 'true'::jsonb) FILTER (WHERE key = $2), false),
		       CASE WHEN COALESCE(bool_or(value = '"deny"'::jsonb) FILTER (WHERE key = $3), false)
		            THEN 'deny' ELSE 'legacy' END
		  FROM gateway_settings`, SettingKillSwitch, SettingRequireRegistered, policy.SettingDefault).
		Scan(&s.KillSwitch, &s.RequireRegisteredAgents, &s.PolicyDefault)
	return s, err
}

const agentColumns = `a.id::text, a.name, a.owner_id::text, COALESCE(a.profile_id::text, ''), a.status, a.max_risk,
	a.allowed_tools, a.rate_per_minute, a.calls_per_day, a.proposals_per_day, a.audience, a.kind`

func scanAgent(row interface{ Scan(...any) error }, extra ...any) (*Agent, error) {
	var (
		a     Agent
		tools []byte
	)
	dest := append([]any{&a.ID, &a.Name, &a.OwnerID, &a.ProfileID, &a.Status, &a.MaxRisk,
		&tools, &a.RatePerMinute, &a.CallsPerDay, &a.ProposalsPerDay, &a.Audience, &a.Kind}, extra...)
	if err := row.Scan(dest...); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(tools, &a.AllowedTools); err != nil {
		return nil, err // never widen to "every tool" on bad data
	}
	return &a, nil
}

// Load returns one agent by id, or nil.
func Load(ctx context.Context, db *database.DB, id string) (*Agent, error) {
	a, err := scanAgent(db.QueryRow(ctx, `SELECT `+agentColumns+` FROM agents a WHERE a.id = $1`, id))
	if database.IsNoRows(err) {
		return nil, nil
	}
	return a, err
}

// KeyAuth is the result of looking up an agent key.
type KeyAuth struct {
	Agent    *Agent
	KeyID    string
	Username string
	Email    string
}

// AuthenticateKey resolves an agent key. Unknown, revoked and expired keys are
// 401; any key of a revoked agent is 403. Status and profile are checked by
// Resolve.
func AuthenticateKey(ctx context.Context, db *database.DB, token string) (*KeyAuth, error) {
	var (
		out  KeyAuth
		live bool
	)
	a, err := scanAgent(db.QueryRow(ctx, `
		SELECT `+agentColumns+`, k.id::text,
		       k.revoked_at IS NULL AND (k.expires_at IS NULL OR k.expires_at > now()),
		       u.username, u.email
		  FROM agent_keys k
		  JOIN agents a ON a.id = k.agent_id
		  JOIN users u ON u.id = a.owner_id
		 WHERE k.key_hash = $1`, security.SHA256Hex(token)),
		&out.KeyID, &live, &out.Username, &out.Email)
	invalid := deny(http.StatusUnauthorized, "Invalid or expired agent key")
	if database.IsNoRows(err) {
		return nil, invalid
	}
	if err != nil {
		return nil, err
	}
	if a.Status == StatusRevoked {
		return nil, deny(http.StatusForbidden, "agent is revoked")
	}
	if !live {
		return nil, invalid
	}
	out.Agent = a
	return &out, nil
}

// Resolve identifies the agent behind a caller acting as userID on profileID
// and says whether it may use the endpoint at all. The agent is returned even
// when denied, so refusals can be attributed to it. agent == nil with a nil
// denial means an unregistered caller. It reads the database every time, so a
// suspension or key revocation also applies to already open streams.
func Resolve(ctx context.Context, db *database.DB, c Caller, userID, profileID string) (*Agent, *Denial, error) {
	var (
		a       *Agent
		err     error
		keyLive = true
	)
	switch {
	case c.KeyID != "":
		a, err = scanAgent(db.QueryRow(ctx, `
			SELECT `+agentColumns+`, k.revoked_at IS NULL AND (k.expires_at IS NULL OR k.expires_at > now())
			  FROM agent_keys k JOIN agents a ON a.id = k.agent_id
			 WHERE k.id = $1`, c.KeyID), &keyLive)
		if database.IsNoRows(err) {
			return nil, deny(http.StatusUnauthorized, "Invalid or expired agent key"), nil
		}
	case c.OAuthClientID != "":
		// A live binding wins over one left on a revoked agent.
		a, err = scanAgent(db.QueryRow(ctx, `
			SELECT `+agentColumns+` FROM agents a
			 WHERE a.owner_id = $1 AND a.oauth_client_ids ? $2::text
			 ORDER BY (a.status = 'revoked'), a.created_at DESC LIMIT 1`, userID, c.OAuthClientID))
		if database.IsNoRows(err) {
			a, err = nil, nil
		}
	}
	if err != nil {
		return nil, nil, err
	}
	if a == nil {
		return nil, nil, nil
	}
	users := a.Audience == AudienceUsers
	switch {
	case users && !c.AgentAPI:
		return a, deny(http.StatusForbidden, "this agent acts for users: call /agent/v1/mcp with an Act-For header"), nil
	case !users && a.OwnerID != userID:
		return a, deny(http.StatusForbidden, "agent does not belong to this user"), nil
	case !users && !strings.EqualFold(a.ProfileID, profileID):
		return a, deny(http.StatusForbidden, "agent is not allowed to use this profile"), nil
	case a.Status == StatusPending:
		return a, deny(http.StatusForbidden, "agent is pending approval"), nil
	case a.Status != StatusActive:
		return a, deny(http.StatusForbidden, "agent is "+a.Status), nil
	case !keyLive:
		return a, deny(http.StatusUnauthorized, "Invalid or expired agent key"), nil
	}
	if users {
		grant, err := LiveGrant(ctx, db, a.ID, userID)
		if err != nil {
			return nil, nil, err
		}
		if grant == nil || !strings.EqualFold(grant.ProfileID, profileID) {
			return a, deny(http.StatusForbidden, "the user has no active grant for this agent"), nil
		}
		return Effective(a, grant), nil, nil
	}
	return a, nil, nil
}

// UnregisteredDenial is returned to unregistered MCP callers when
// require_registered_agents is on.
func UnregisteredDenial() *Denial {
	return deny(http.StatusForbidden, "this gateway only accepts registered agents")
}

// Admit is the endpoint check: Resolve plus require_registered_agents.
func Admit(ctx context.Context, db *database.DB, c Caller, userID, profileID string) (*Agent, *Denial, error) {
	a, denial, err := Resolve(ctx, db, c, userID, profileID)
	if err != nil || denial != nil || a != nil {
		return a, denial, err
	}
	settings, err := LoadSettings(ctx, db)
	if err != nil {
		return nil, nil, err
	}
	if settings.RequireRegisteredAgents {
		return nil, UnregisteredDenial(), nil
	}
	return nil, nil, nil
}

// Touch records that the agent was used.
func Touch(ctx context.Context, db *database.DB, id string) error {
	_, err := db.Exec(ctx, `UPDATE agents SET last_used_at = now() WHERE id = $1`, id)
	return err
}
