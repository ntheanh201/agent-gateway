// Package audit records and queries platform audit-log events.
package audit

import (
	"context"
	"encoding/json"
	"strconv"
	"time"

	"mcp-relay/api/internal/database"
	"mcp-relay/api/internal/httpx"
)

// Event names used across the API.
const (
	EventServerRegistrationSubmitted    = "server_registration_submitted"
	EventServerRegistrationUpdated      = "server_registration_updated"
	EventServerRegistrationApproved     = "server_registration_approved"
	EventServerRegistrationRejected     = "server_registration_rejected"
	EventProfileCreated                 = "profile_created"
	EventProfileUpdated                 = "profile_updated"
	EventProfileDeleted                 = "profile_deleted"
	EventProfileTemplateCreated         = "profile_template_created"
	EventServerInstalledIntoProfile     = "server_installed_into_profile"
	EventProfileServerEnabled           = "profile_server_enabled"
	EventProfileServerDisabled          = "profile_server_disabled"
	EventAuthClientRegistered           = "auth_client_registered"
	EventAuthClientUpdated              = "auth_client_updated"
	EventAuthClientDeleted              = "auth_client_deleted"
	EventAuthClientAuthorizationRevoked = "auth_client_authorization_revoked"
	EventAPIKeyCreated                  = "api_key_created"
	EventAPIKeyDeleted                  = "api_key_deleted"
	EventToolCallExecuted               = "tool_call_executed"
	EventModelProviderCreated           = "model_provider_created"
	EventModelProviderUpdated           = "model_provider_updated"
	EventModelProviderDeleted           = "model_provider_deleted"
	EventRoleAssigned                   = "role_assigned"
	EventRoleRevoked                    = "role_revoked"
	EventRBACAccessDenied               = "rbac_access_denied"
	EventTaskCreated                    = "task_created"
	EventTaskUpdated                    = "task_updated"
	EventTaskDeleted                    = "task_deleted"
	EventTaskRunCreated                 = "task_run_created"
	EventTaskRunStopped                 = "task_run_stopped"
	EventWebhookURLGenerated            = "webhook_url_generated"
	EventWebhookExpiredURLRejected      = "webhook_expired_url_rejected"
	EventProposalCreated                = "proposal_created"
	EventProposalApproved               = "proposal_approved"
	EventProposalRejected               = "proposal_rejected"
	EventProposalExecuted               = "proposal_executed"
	EventAgentCreated                   = "agent_created"
	EventAgentUpdated                   = "agent_updated"
	EventAgentApproved                  = "agent_approved"
	EventAgentSuspended                 = "agent_suspended"
	EventAgentResumed                   = "agent_resumed"
	EventAgentRevoked                   = "agent_revoked"
	EventAgentKeyCreated                = "agent_key_created"
	EventAgentKeyRevoked                = "agent_key_revoked"
	EventAgentOAuthClientBound          = "agent_oauth_client_bound"
	EventAgentOAuthClientUnbound        = "agent_oauth_client_unbound"
	EventGatewaySettingsUpdated         = "gateway_settings_updated"
	EventAccessPolicyCreated            = "access_policy_created"
	EventAccessPolicyUpdated            = "access_policy_updated"
	EventAccessPolicyDeleted            = "access_policy_deleted"
	EventAgentLLMKeyIssued              = "agent_llm_key_issued"
	EventAgentLLMKeyBlocked             = "agent_llm_key_blocked"
	EventAgentLLMKeyUnblocked           = "agent_llm_key_unblocked"
	EventAgentLLMKeyDeleted             = "agent_llm_key_deleted"
	EventAgentLLMKeyUpdated             = "agent_llm_key_updated"
	EventAgentLLMKeyDriftRepaired       = "agent_llm_key_drift_repaired"
	EventGrantCreated                   = "grant_created"
	EventGrantRevoked                   = "grant_revoked"
	EventChatIdentityLinked             = "chat_identity_linked"
	EventChatIdentityUnlinked           = "chat_identity_unlinked"
	EventAgentCardRefreshed             = "agent_card_refreshed"
	EventAgentA2AAccessUpdated          = "agent_a2a_access_updated"
	EventAgentA2ACall                   = "agent_a2a_call"
	EventAgentA2ABlocked                = "agent_a2a_blocked"
	EventAIGWConnectionCreated          = "aigw_connection_created"
	EventAIGWConnectionUpdated          = "aigw_connection_updated"
	EventAIGWConnectionDeleted          = "aigw_connection_deleted"
	EventAIGWIntrospectTokenRotated     = "aigw_introspect_token_rotated"
	EventOpenAPIServerRegistered        = "openapi_server_registered"
	EventOpenAPIServerRefreshed         = "openapi_server_refreshed"
	EventOpenAPIServerDeleted           = "openapi_server_deleted"
	EventToolChanged                    = "tool_changed"
	EventToolReapproved                 = "tool_reapproved"
	EventToolChangeRejected             = "tool_change_rejected"
)

// Service writes and reads audit logs.
type Service struct {
	DB *database.DB
}

// New builds an audit service.
func New(db *database.DB) *Service { return &Service{DB: db} }

// Log inserts an audit event.
func (s *Service) Log(ctx context.Context, event, userID string, details map[string]any) error {
	if details == nil {
		details = map[string]any{}
	}
	_, err := s.DB.Exec(ctx,
		`INSERT INTO audit_logs (event, user_id, details) VALUES ($1, $2, $3)`,
		event, userID, details)
	return err
}

// MustLog logs and swallows errors (audit failures must never break requests).
func (s *Service) MustLog(ctx context.Context, event, userID string, details map[string]any) {
	_ = s.Log(ctx, event, userID, details)
}

// Filters narrow audit log queries.
type Filters struct {
	UserID    string
	Event     string
	StartDate *time.Time
	EndDate   *time.Time
	Limit     int
	Offset    int
}

// Record is a row returned by the list query.
type Record struct {
	ID        string         `json:"id"`
	Event     string         `json:"event"`
	UserID    string         `json:"user_id"`
	UserEmail string         `json:"user_email"`
	Timestamp string         `json:"timestamp"`
	Details   map[string]any `json:"details"`
	CreatedAt string         `json:"created_at"`
}

// List returns audit logs, newest first.
func (s *Service) List(ctx context.Context, f Filters) ([]Record, error) {
	query := `
		SELECT al.id, al.event, al.user_id, al.timestamp, al.details, al.created_at, u.email as user_email
		FROM audit_logs al
		JOIN users u ON al.user_id = u.id
		WHERE 1=1`
	args := []any{}
	n := 0
	if f.UserID != "" {
		n++
		query += " AND al.user_id = $" + itoa(n)
		args = append(args, f.UserID)
	}
	if f.Event != "" {
		n++
		query += " AND al.event = $" + itoa(n)
		args = append(args, f.Event)
	}
	if f.StartDate != nil {
		n++
		query += " AND al.timestamp >= $" + itoa(n)
		args = append(args, *f.StartDate)
	}
	if f.EndDate != nil {
		n++
		query += " AND al.timestamp <= $" + itoa(n)
		args = append(args, *f.EndDate)
	}
	query += " ORDER BY al.timestamp DESC"
	limit := f.Limit
	if limit <= 0 {
		limit = 100
	}
	n++
	query += " LIMIT $" + itoa(n)
	args = append(args, limit)
	if f.Offset > 0 {
		n++
		query += " OFFSET $" + itoa(n)
		args = append(args, f.Offset)
	}

	rows, err := s.DB.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []Record{}
	for rows.Next() {
		var (
			r         Record
			ts        time.Time
			createdAt time.Time
			details   []byte
		)
		if err := rows.Scan(&r.ID, &r.Event, &r.UserID, &ts, &details, &createdAt, &r.UserEmail); err != nil {
			return nil, err
		}
		r.Timestamp = httpx.ISOString(ts)
		r.CreatedAt = httpx.ISOString(createdAt)
		if len(details) > 0 {
			_ = json.Unmarshal(details, &r.Details)
		}
		if r.Details == nil {
			r.Details = map[string]any{}
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// Stat is a per-event count.
type Stat struct {
	Event string `json:"event"`
	// Count is a string to keep the API schema stable.
	Count string `json:"count"`
}

// Stats returns event counts.
func (s *Service) Stats(ctx context.Context, userID string, start, end *time.Time) ([]Stat, error) {
	query := `SELECT event, COUNT(*) as count FROM audit_logs WHERE 1=1`
	args := []any{}
	n := 0
	if userID != "" {
		n++
		query += " AND user_id = $" + itoa(n)
		args = append(args, userID)
	}
	if start != nil {
		n++
		query += " AND timestamp >= $" + itoa(n)
		args = append(args, *start)
	}
	if end != nil {
		n++
		query += " AND timestamp <= $" + itoa(n)
		args = append(args, *end)
	}
	query += " GROUP BY event ORDER BY count DESC"
	rows, err := s.DB.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Stat{}
	for rows.Next() {
		var st Stat
		var count int64
		if err := rows.Scan(&st.Event, &count); err != nil {
			return nil, err
		}
		st.Count = strconv.FormatInt(count, 10)
		out = append(out, st)
	}
	return out, rows.Err()
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [8]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
