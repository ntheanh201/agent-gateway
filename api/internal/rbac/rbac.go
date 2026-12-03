// Package rbac implements capability/role checks and role assignment with
// privilege-escalation prevention.
package rbac

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"

	"mcp-relay/api/internal/audit"
	"mcp-relay/api/internal/database"
	"mcp-relay/api/internal/httpx"
)

// Capability names.
const (
	ManageRegistry       = "manage-registry"
	AccessAudit          = "access-audit"
	ManageUserProfiles   = "manage-user-profiles"
	ManageRoles          = "manage-roles"
	ManageModelProviders = "manage-model-providers"
)

// AllCapabilities lists every capability understood by the API.
var AllCapabilities = []string{
	ManageRegistry, AccessAudit, ManageUserProfiles, ManageRoles, ManageModelProviders,
}

// Capability is a named permission.
type Capability struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	Description *string `json:"description"`
	IsSensitive bool    `json:"is_sensitive"`
}

// Role groups capabilities.
type Role struct {
	ID           string       `json:"id"`
	Name         string       `json:"name"`
	Description  *string      `json:"description"`
	IsSystemRole bool         `json:"is_system_role"`
	Capabilities []Capability `json:"capabilities"`
}

// Service performs RBAC queries.
type Service struct {
	DB  *database.DB
	Log *slog.Logger
}

// New builds an RBAC service.
func New(db *database.DB, log *slog.Logger) *Service { return &Service{DB: db, Log: log} }

// HasCapability reports whether the user actively holds capabilityName.
func (s *Service) HasCapability(ctx context.Context, userID, capabilityName string) bool {
	var one int
	err := s.DB.QueryRow(ctx, `
		SELECT 1 FROM user_roles ur
		JOIN role_capabilities rc ON ur.role_id = rc.role_id
		JOIN capabilities c ON rc.capability_id = c.id
		WHERE ur.user_id = $1 AND ur.is_active = true AND c.name = $2
		LIMIT 1`, userID, capabilityName).Scan(&one)
	if err != nil {
		return false
	}
	return true
}

// HasAnyCapability reports whether the user holds at least one capability.
func (s *Service) HasAnyCapability(ctx context.Context, userID string, names []string) bool {
	if len(names) == 0 {
		return false
	}
	var one int
	err := s.DB.QueryRow(ctx, `
		SELECT 1 FROM user_roles ur
		JOIN role_capabilities rc ON ur.role_id = rc.role_id
		JOIN capabilities c ON rc.capability_id = c.id
		WHERE ur.user_id = $1 AND ur.is_active = true AND c.name = ANY($2)
		LIMIT 1`, userID, names).Scan(&one)
	return err == nil
}

// UserCapabilities returns the distinct capabilities of a user.
func (s *Service) UserCapabilities(ctx context.Context, userID string) []Capability {
	rows, err := s.DB.Query(ctx, `
		SELECT DISTINCT c.id, c.name, c.description, c.is_sensitive
		FROM user_roles ur
		JOIN role_capabilities rc ON ur.role_id = rc.role_id
		JOIN capabilities c ON rc.capability_id = c.id
		WHERE ur.user_id = $1 AND ur.is_active = true
		ORDER BY c.name`, userID)
	if err != nil {
		return []Capability{}
	}
	defer rows.Close()
	out := []Capability{}
	for rows.Next() {
		var c Capability
		if err := rows.Scan(&c.ID, &c.Name, &c.Description, &c.IsSensitive); err != nil {
			return []Capability{}
		}
		out = append(out, c)
	}
	return out
}

// UserRoles returns roles (with capabilities) held by a user.
func (s *Service) UserRoles(ctx context.Context, userID string) []Role {
	rows, err := s.DB.Query(ctx, `
		SELECT r.id, r.name, r.description, r.is_system_role,
			COALESCE(
				JSON_AGG(
					JSON_BUILD_OBJECT(
						'id', c.id,
						'name', c.name,
						'description', c.description,
						'is_sensitive', c.is_sensitive
					)
				) FILTER (WHERE c.id IS NOT NULL),
				'[]'
			) as capabilities
		FROM user_roles ur
		JOIN roles r ON ur.role_id = r.id
		LEFT JOIN role_capabilities rc ON r.id = rc.role_id
		LEFT JOIN capabilities c ON rc.capability_id = c.id
		WHERE ur.user_id = $1 AND ur.is_active = true
		GROUP BY r.id, r.name, r.description, r.is_system_role
		ORDER BY r.name`, userID)
	if err != nil {
		return []Role{}
	}
	defer rows.Close()
	roles, _ := scanRoles(rows)
	return roles
}

// AllRoles returns every role with its capabilities.
func (s *Service) AllRoles(ctx context.Context) ([]Role, error) {
	rows, err := s.DB.Query(ctx, `
		SELECT r.id, r.name, r.description, r.is_system_role,
			COALESCE(
				JSON_AGG(
					JSON_BUILD_OBJECT(
						'id', c.id,
						'name', c.name,
						'description', c.description,
						'is_sensitive', c.is_sensitive
					)
				) FILTER (WHERE c.id IS NOT NULL),
				'[]'
			) as capabilities
		FROM roles r
		LEFT JOIN role_capabilities rc ON r.id = rc.role_id
		LEFT JOIN capabilities c ON rc.capability_id = c.id
		GROUP BY r.id, r.name, r.description, r.is_system_role
		ORDER BY r.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanRoles(rows)
}

func scanRoles(rows interface {
	Next() bool
	Scan(...any) error
	Err() error
}) ([]Role, error) {
	out := []Role{}
	for rows.Next() {
		var (
			r    Role
			caps []byte
		)
		if err := rows.Scan(&r.ID, &r.Name, &r.Description, &r.IsSystemRole, &caps); err != nil {
			return nil, err
		}
		r.Capabilities = []Capability{}
		if len(caps) > 0 {
			_ = json.Unmarshal(caps, &r.Capabilities)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// CanAssignRole enforces the privilege-escalation rules.
func (s *Service) CanAssignRole(ctx context.Context, actorID, roleID string) bool {
	if !s.HasCapability(ctx, actorID, ManageRoles) {
		return false
	}
	var one int
	err := s.DB.QueryRow(ctx, `
		SELECT 1 FROM user_roles ur
		JOIN role_assignment_permissions rap ON ur.role_id = rap.grantor_role_id
		WHERE ur.user_id = $1 AND ur.is_active = true AND rap.grantable_role_id = $2
		LIMIT 1`, actorID, roleID).Scan(&one)
	return err == nil
}

// ErrInsufficientPrivileges is returned when a role assignment is not allowed.
var ErrInsufficientPrivileges = errors.New("Insufficient privileges to assign this role")

// ErrAlreadyHasRole is returned when the target already holds the role.
var ErrAlreadyHasRole = errors.New("User already has this role")

// ErrRoleNotActive is returned when revoking a missing/inactive role.
var ErrRoleNotActive = errors.New("User does not have this role or it is already inactive")

// AssignRole grants roleID to userID on behalf of actorID.
func (s *Service) AssignRole(ctx context.Context, actorID, userID, roleID string) error {
	if !s.CanAssignRole(ctx, actorID, roleID) {
		s.audit(ctx, audit.EventRBACAccessDenied, actorID, map[string]any{
			"action":         "assign_role",
			"target_user_id": userID,
			"role_id":        roleID,
			"reason":         "insufficient_privileges",
		})
		return ErrInsufficientPrivileges
	}

	var isActive bool
	err := s.DB.QueryRow(ctx, `SELECT is_active FROM user_roles WHERE user_id = $1 AND role_id = $2`, userID, roleID).Scan(&isActive)
	switch {
	case err == nil && isActive:
		return ErrAlreadyHasRole
	case err == nil:
		if _, err := s.DB.Exec(ctx, `UPDATE user_roles SET is_active = true, assigned_by = $1, assigned_at = NOW() WHERE user_id = $2 AND role_id = $3`, actorID, userID, roleID); err != nil {
			return err
		}
	default:
		if _, err := s.DB.Exec(ctx, `INSERT INTO user_roles (user_id, role_id, assigned_by) VALUES ($1, $2, $3)`, userID, roleID, actorID); err != nil {
			return err
		}
	}

	roleName := roleID
	_ = s.DB.QueryRow(ctx, `SELECT name FROM roles WHERE id = $1`, roleID).Scan(&roleName)
	s.audit(ctx, audit.EventRoleAssigned, actorID, map[string]any{
		"target_user_id": userID,
		"role_id":        roleID,
		"role_name":      roleName,
	})
	return nil
}

// RevokeRole removes roleID from userID on behalf of actorID.
func (s *Service) RevokeRole(ctx context.Context, actorID, userID, roleID string) error {
	if !s.CanAssignRole(ctx, actorID, roleID) {
		s.audit(ctx, audit.EventRBACAccessDenied, actorID, map[string]any{
			"action":         "revoke_role",
			"target_user_id": userID,
			"role_id":        roleID,
			"reason":         "insufficient_privileges",
		})
		return ErrInsufficientPrivileges
	}
	tag, err := s.DB.Exec(ctx, `UPDATE user_roles SET is_active = false WHERE user_id = $1 AND role_id = $2 AND is_active = true`, userID, roleID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrRoleNotActive
	}
	roleName := roleID
	_ = s.DB.QueryRow(ctx, `SELECT name FROM roles WHERE id = $1`, roleID).Scan(&roleName)
	s.audit(ctx, audit.EventRoleRevoked, actorID, map[string]any{
		"target_user_id": userID,
		"role_id":        roleID,
		"role_name":      roleName,
	})
	return nil
}

// IsFirstUser reports whether there is at most one user.
func (s *Service) IsFirstUser(ctx context.Context) bool {
	var count int64
	if err := s.DB.QueryRow(ctx, `SELECT COUNT(*) FROM users`).Scan(&count); err != nil {
		return false
	}
	return count <= 1
}

// AssignSuperAdminToFirstUser grants Super Admin to a user when they are the
// first account in the system.
func (s *Service) AssignSuperAdminToFirstUser(ctx context.Context, userID string) error {
	if !s.IsFirstUser(ctx) {
		return nil
	}
	var roleID string
	if err := s.DB.QueryRow(ctx, `SELECT id FROM roles WHERE name = $1`, "Super Admin").Scan(&roleID); err != nil {
		return errors.New("Super Admin role not found")
	}
	var one int
	if err := s.DB.QueryRow(ctx, `SELECT 1 FROM user_roles WHERE user_id = $1 AND role_id = $2 AND is_active = true`, userID, roleID).Scan(&one); err == nil {
		return nil
	}
	if _, err := s.DB.Exec(ctx, `
		INSERT INTO user_roles (user_id, role_id, assigned_by) VALUES ($1, $2, NULL)
		ON CONFLICT (user_id, role_id) DO UPDATE SET is_active = true, assigned_at = NOW()`, userID, roleID); err != nil {
		return err
	}
	s.audit(ctx, audit.EventRoleAssigned, userID, map[string]any{
		"target_user_id": userID,
		"role_id":        roleID,
		"role_name":      "Super Admin",
		"reason":         "first_user_auto_assignment",
	})
	return nil
}

// LogUnauthorizedAccess records a denied RBAC check.
func (s *Service) LogUnauthorizedAccess(ctx context.Context, userID string, required []string, ip string) {
	s.audit(ctx, audit.EventRBACAccessDenied, userID, map[string]any{
		"required_capabilities": required,
		"ip_address":            ip,
		"timestamp":             httpx.NowISO(),
	})
}

func (s *Service) audit(ctx context.Context, event, userID string, details map[string]any) {
	if s.Log == nil {
		return
	}
	_ = (&audit.Service{DB: s.DB}).Log(ctx, event, userID, details)
}
