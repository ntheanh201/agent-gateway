// Package oauthserver implements the OAuth 2.1 authorization-server engine used
// by the /api/oauth/* routes, the discovery documents and the MCP
// resource-server middleware.
package oauthserver

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"os"
	"strings"

	"mcp-relay/api/internal/config"
	"mcp-relay/api/internal/database"
)

// Default lifetimes, matching the token adapter overrides.
const (
	AccessTokenLifetime  = 3600
	RefreshTokenLifetime = 604800
	AuthorizationCodeTTL = 600
)

// Service is the OAuth 2.1 engine. All fields are safe to read after New.
type Service struct {
	DB     *database.DB
	Config *config.Config
	Log    *slog.Logger

	// SigningKey is the HMAC key for mcprelay_* keys (OAUTH_SIGNING_SECRET or
	// SESSION_SECRET).
	SigningKey []byte
	// IronSecret is used for Iron sealing of outbound tokens and for the
	// software-statement HMAC key.
	IronSecret string
	// AdminEmailDomain is the configurable e-mail domain admin gate.
	AdminEmailDomain string
}

// resolveSigningSecret mirrors oauth-keys.ts: OAUTH_SIGNING_SECRET falls back
// to SESSION_SECRET, then a development-only default. Production requires a
// secret of at least 32 characters.
func resolveSigningSecret(cfg *config.Config) (string, error) {
	secret := os.Getenv("OAUTH_SIGNING_SECRET")
	if secret == "" {
		secret = cfg.SessionSecret
	}
	if len(secret) < 32 {
		if cfg.IsProduction() {
			return "", fmt.Errorf("FATAL: OAUTH_SIGNING_SECRET or SESSION_SECRET must be set with at least 32 characters in production")
		}
		secret = "default-dev-secret-please-change-in-production"
	}
	return secret, nil
}

// AdminDomain returns the configured admin e-mail domain (without "@").
func AdminDomain() string {
	d := strings.TrimSpace(os.Getenv("ADMIN_EMAIL_DOMAIN"))
	if d == "" {
		d = "example.com"
	}
	d = strings.TrimPrefix(d, "@")
	return strings.ToLower(d)
}

// New builds the engine and validates the signing configuration.
func New(db *database.DB, cfg *config.Config, log *slog.Logger) (*Service, error) {
	secret, err := resolveSigningSecret(cfg)
	if err != nil {
		return nil, err
	}
	return &Service{
		DB:               db,
		Config:           cfg,
		Log:              log,
		SigningKey:       []byte(secret),
		IronSecret:       cfg.IronSecret,
		AdminEmailDomain: AdminDomain(),
	}, nil
}

// SigningKeyHex is exposed for diagnostics/tests (never log the raw key).
func (s *Service) SigningKeyHex() string {
	sum := sha256.Sum256(s.SigningKey)
	return hex.EncodeToString(sum[:])
}

// GenerateKey builds a signed mcprelay_* key.
func (s *Service) GenerateKey(prefix string) (string, error) {
	return generateKey(s.SigningKey, prefix)
}

// ParseKey validates a signed mcprelay_* key.
func (s *Service) ParseKey(token, prefix string) (*ParsedKey, error) {
	return parseKey(s.SigningKey, token, prefix)
}

// PrepKeyForStorage salts/hashes a key for storage.
func (s *Service) PrepKeyForStorage(key, prefix string) (*StoredSecret, error) {
	return prepKeyForStorage(s.SigningKey, key, prefix, nil)
}

// softwareStatementKey derives the HS256 key used for software statements:
// sha256(IRON_SECRET || "software-statement").
func (s *Service) softwareStatementKey() []byte {
	sum := sha256.Sum256([]byte(s.IronSecret + "software-statement"))
	return sum[:]
}

// DCRSealKey derives the Iron password for a DCR client secret:
// sha256(IRON_SECRET || (serverID || installationID || "")).
func (s *Service) DCRSealKey(serverID, installationID string) []byte {
	id := serverID
	if id == "" {
		id = installationID
	}
	sum := sha256.Sum256([]byte(s.IronSecret + id))
	return sum[:]
}

// SealDCRSecret seals a DCR-provided client secret for storage.
func (s *Service) SealDCRSecret(secret, serverID, installationID string) (string, error) {
	return sealWithRawKey(secret, s.DCRSealKey(serverID, installationID))
}

// UnsealDCRSecret decrypts a stored DCR client secret.
func (s *Service) UnsealDCRSecret(sealed, serverID, installationID string) (string, error) {
	return unsealWithRawKey(sealed, s.DCRSealKey(serverID, installationID))
}
