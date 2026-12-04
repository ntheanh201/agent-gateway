package aigwsync

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"mcp-relay/api/internal/aigw"
	"mcp-relay/api/internal/config"
	"mcp-relay/api/internal/database"
	"mcp-relay/api/internal/security"
)

// Connection sources, and the name of the one bootstrapped from the env.
const (
	SourceUI       = "ui"
	SourceEnv      = "env"
	EnvConnectName = "default"
)

// Connection is a declared AI Gateway. The sealed master key never leaves this
// struct as JSON.
type Connection struct {
	ID            string    `json:"id"`
	Name          string    `json:"name"`
	Provider      string    `json:"provider"`
	BaseURL       string    `json:"base_url"`
	PublicBaseURL *string   `json:"public_base_url"`
	DefaultTeam   *string   `json:"default_team"`
	Enabled       bool      `json:"enabled"`
	Source        string    `json:"source"`
	HasToken      bool      `json:"has_introspect_token"`
	AgentsCount   int       `json:"agents_count"`
	CreatedAt     string    `json:"created_at"`
	UpdatedAt     string    `json:"updated_at"`
	SealedKey     string    `json:"-"`
	updated       time.Time `json:"-"`
}

// PublicURL is the OpenAI base URL agents use.
func (c *Connection) PublicURL() string {
	if c.PublicBaseURL != nil && *c.PublicBaseURL != "" {
		return *c.PublicBaseURL
	}
	return c.BaseURL
}

func (c *Connection) team() string {
	if c.DefaultTeam == nil {
		return ""
	}
	return *c.DefaultTeam
}

const isoLayout = "2006-01-02T15:04:05.000Z"

const connectionQuery = `
	SELECT c.id::text, c.name, c.provider, c.base_url, c.public_base_url, c.default_team, c.enabled, c.source,
	       c.introspect_token_hash IS NOT NULL,
	       (SELECT count(*) FROM agents a WHERE a.llm_connection_id = c.id AND a.status <> 'revoked')::int,
	       c.created_at, c.updated_at, c.master_key_enc
	  FROM aigw_connections c `

// Connections lists connections matching the clause appended to the query.
func (s *Syncer) Connections(ctx context.Context, clause string, args ...any) ([]*Connection, error) {
	rows, err := s.DB.Query(ctx, connectionQuery+clause, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (*Connection, error) {
		var (
			c       Connection
			created time.Time
		)
		err := row.Scan(&c.ID, &c.Name, &c.Provider, &c.BaseURL, &c.PublicBaseURL, &c.DefaultTeam, &c.Enabled, &c.Source,
			&c.HasToken, &c.AgentsCount, &created, &c.updated, &c.SealedKey)
		c.CreatedAt, c.UpdatedAt = created.UTC().Format(isoLayout), c.updated.UTC().Format(isoLayout)
		return &c, err
	})
}

// Connection returns one connection by id, or nil.
func (s *Syncer) Connection(ctx context.Context, id string) (*Connection, error) {
	list, err := s.Connections(ctx, `WHERE c.id = $1`, id)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	return list[0], nil
}

// Seal encrypts a master key for storage.
func (s *Syncer) Seal(masterKey string) (string, error) {
	return security.IronSeal(masterKey, s.Secret)
}

func (s *Syncer) unseal(sealed string) (string, error) {
	var masterKey string
	if err := security.IronUnseal(sealed, s.Secret, &masterKey); err != nil {
		return "", fmt.Errorf("cannot decrypt the connection's master key (IRON_SECRET changed?): %w", err)
	}
	return masterKey, nil
}

// Build makes an adapter without caching it.
func (s *Syncer) Build(provider, baseURL, masterKey string) (aigw.Provider, error) {
	if s.NewProvider != nil {
		return s.NewProvider(provider, baseURL, masterKey)
	}
	return aigw.New(provider, baseURL, masterKey, nil)
}

type cachedProvider struct {
	updated  time.Time
	provider aigw.Provider
}

var errNoConnection = errors.New("AIGW connection not found")

// Provider returns the adapter of a connection, cached until the connection
// changes. The connection is returned even when disabled or broken.
func (s *Syncer) Provider(ctx context.Context, connectionID string) (aigw.Provider, *Connection, error) {
	c, err := s.Connection(ctx, connectionID)
	if err != nil {
		return nil, nil, err
	}
	if c == nil {
		return nil, nil, errNoConnection
	}
	if !c.Enabled {
		return nil, c, errors.New(msgDisabled)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if cached, ok := s.providers[c.ID]; ok && cached.updated.Equal(c.updated) {
		return cached.provider, c, nil
	}
	masterKey, err := s.unseal(c.SealedKey)
	if err != nil {
		return nil, c, err
	}
	provider, err := s.Build(c.Provider, c.BaseURL, masterKey)
	if err != nil {
		return nil, c, err
	}
	if s.providers == nil {
		s.providers = map[string]cachedProvider{}
	}
	s.providers[c.ID] = cachedProvider{c.updated, provider}
	return provider, c, nil
}

// MatchIntrospectToken returns the enabled connections whose introspect token
// this is. configured is false when no enabled connection has a token at all.
func (s *Syncer) MatchIntrospectToken(ctx context.Context, token string) (ids []string, configured bool, err error) {
	rows, err := s.DB.Query(ctx,
		`SELECT id::text, introspect_token_hash FROM aigw_connections WHERE enabled AND introspect_token_hash IS NOT NULL`)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	got := []byte(security.SHA256Hex(token))
	for rows.Next() {
		var id, hash string
		if err := rows.Scan(&id, &hash); err != nil {
			return nil, false, err
		}
		configured = true
		if subtle.ConstantTimeCompare(got, []byte(hash)) == 1 && token != "" {
			ids = append(ids, id)
		}
	}
	return ids, configured, rows.Err()
}

// Bootstrap upserts the connection "default" from the AIGW_* variables. It is
// idempotent and leaves enabled as the admin set it.
func (s *Syncer) Bootstrap(ctx context.Context, cfg *config.Config) error {
	if cfg.AIGWBaseURL == "" {
		return nil
	}
	provider := cfg.AIGWProvider
	if provider == "" {
		provider = "litellm"
	}
	if _, err := s.Build(provider, cfg.AIGWBaseURL, cfg.AIGWMasterKey); err != nil {
		return err
	}
	optional := func(v string) *string {
		if v == "" {
			return nil
		}
		return &v
	}
	public := cfg.AIGWPublicBaseURL
	if public == "" {
		public = cfg.AIGWBaseURL
	}
	var tokenHash *string
	if cfg.AIGWIntrospectToken != "" {
		tokenHash = new(security.SHA256Hex(cfg.AIGWIntrospectToken))
	}
	// Sealing is randomized: keep the stored value unless the key changed.
	var sealed string
	err := s.DB.QueryRow(ctx, `SELECT master_key_enc FROM aigw_connections WHERE name = $1`, EnvConnectName).Scan(&sealed)
	if err != nil && !database.IsNoRows(err) {
		return err
	}
	if stored, err := s.unseal(sealed); sealed == "" || err != nil || stored != cfg.AIGWMasterKey {
		if sealed, err = s.Seal(cfg.AIGWMasterKey); err != nil {
			return err
		}
	}
	_, err = s.DB.Exec(ctx, `
		INSERT INTO aigw_connections AS c (name, provider, base_url, public_base_url, master_key_enc, default_team, introspect_token_hash, source)
		VALUES ($1, $2, $3, $4, $5, $6, $7, 'env')
		ON CONFLICT (name) DO UPDATE SET provider = EXCLUDED.provider, base_url = EXCLUDED.base_url,
		       public_base_url = EXCLUDED.public_base_url, master_key_enc = EXCLUDED.master_key_enc,
		       default_team = EXCLUDED.default_team, introspect_token_hash = EXCLUDED.introspect_token_hash,
		       source = 'env', updated_at = now()
		 WHERE (c.provider, c.base_url, c.public_base_url, c.master_key_enc, c.default_team, c.introspect_token_hash, c.source)
		       IS DISTINCT FROM (EXCLUDED.provider, EXCLUDED.base_url, EXCLUDED.public_base_url, EXCLUDED.master_key_enc,
		                         EXCLUDED.default_team, EXCLUDED.introspect_token_hash, EXCLUDED.source)`,
		EnvConnectName, provider, cfg.AIGWBaseURL, public, sealed, optional(cfg.AIGWDefaultTeam), tokenHash)
	return err
}
