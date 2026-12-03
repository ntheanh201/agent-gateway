// Package modelproviders implements model provider CRUD, validation and
// decrypted provider lookup.
package modelproviders

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"mcp-relay/api/internal/ai"
	"mcp-relay/api/internal/audit"
	"mcp-relay/api/internal/auth"
	"mcp-relay/api/internal/config"
	"mcp-relay/api/internal/database"
	"mcp-relay/api/internal/httpx"
	"mcp-relay/api/internal/rbac"
	"mcp-relay/api/internal/security"
)

// Provider is a stored model provider.
type Provider struct {
	ID         string
	Name       string
	Type       string
	BaseURL    *string
	Settings   map[string]any
	Secrets    ai.Secrets
	RawSecrets *string
	CreatedAt  time.Time
	ModifiedAt time.Time
}

// Service provides provider storage operations.
type Service struct {
	DB     *database.DB
	Config *config.Config
	Log    *slog.Logger
}

// New builds a provider service.
func New(db *database.DB, cfg *config.Config, log *slog.Logger) *Service {
	return &Service{DB: db, Config: cfg, Log: log}
}

// AIProvider converts a stored provider into an AI client provider.
func (p *Provider) AIProvider() ai.Provider {
	base := ""
	if p.BaseURL != nil {
		base = *p.BaseURL
	}
	return ai.Provider{
		Type:     p.Type,
		BaseURL:  base,
		Model:    httpx.String(p.Settings, "model"),
		Settings: p.Settings,
		Secrets:  p.Secrets,
	}
}

// DecryptSecrets decrypts the Iron-sealed secrets JSON.
func (s *Service) DecryptSecrets(sealed string) (ai.Secrets, error) {
	var out ai.Secrets
	if sealed == "" {
		return out, nil
	}
	var raw string
	if err := security.IronUnseal(sealed, s.Config.IronSecret, &raw); err != nil {
		return out, err
	}
	if raw == "" {
		return out, nil
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return out, err
	}
	return out, nil
}

// EncryptSecrets seals secrets JSON exactly like Iron.seal(JSON.stringify(secrets)).
func (s *Service) EncryptSecrets(secrets ai.Secrets) (string, error) {
	raw, err := json.Marshal(secrets)
	if err != nil {
		return "", err
	}
	return security.IronSeal(string(raw), s.Config.IronSecret)
}

// List returns all providers (without secrets).
func (s *Service) List(ctx context.Context) ([]*Provider, error) {
	rows, err := s.DB.Query(ctx, `
		SELECT id, name, provider_type, base_url, settings, secrets, created_at, modified_at
		FROM model_providers ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Provider{}
	for rows.Next() {
		p, err := scanProvider(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// Get returns a single provider with decrypted secrets.
func (s *Service) Get(ctx context.Context, id string) (*Provider, error) {
	row := s.DB.QueryRow(ctx, `
		SELECT id, name, provider_type, base_url, settings, secrets, created_at, modified_at
		FROM model_providers WHERE id = $1`, id)
	p, err := scanProvider(row)
	if err != nil {
		return nil, err
	}
	if p.RawSecrets != nil && *p.RawSecrets != "" {
		secrets, err := s.DecryptSecrets(*p.RawSecrets)
		if err != nil {
			return nil, err
		}
		p.Secrets = secrets
	}
	return p, nil
}

// ErrNotFound is returned when a provider does not exist.
var ErrNotFound = errors.New("model provider not found")

type scanner interface {
	Scan(...any) error
}

func scanProvider(row scanner) (*Provider, error) {
	var (
		p          Provider
		settings   []byte
		secretsRaw *string
	)
	if err := row.Scan(&p.ID, &p.Name, &p.Type, &p.BaseURL, &settings, &secretsRaw, &p.CreatedAt, &p.ModifiedAt); err != nil {
		if database.IsNoRows(err) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	p.Settings = map[string]any{}
	if len(settings) > 0 {
		_ = json.Unmarshal(settings, &p.Settings)
	}
	p.RawSecrets = secretsRaw
	return &p, nil
}

// Handler serves model provider routes.
type Handler struct {
	DB     *database.DB
	Config *config.Config
	Auth   *auth.Service
	RBAC   *rbac.Service
	Audit  *audit.Service
	Log    *slog.Logger
	svc    *Service
}

// NewHandler builds a model provider handler.
func NewHandler(db *database.DB, cfg *config.Config, a *auth.Service, r *rbac.Service, au *audit.Service, log *slog.Logger) *Handler {
	return &Handler{DB: db, Config: cfg, Auth: a, RBAC: r, Audit: au, Log: log, svc: New(db, cfg, log)}
}

// Register mounts the routes.
func (h *Handler) Register(r chi.Router) {
	r.With(h.Auth.Authenticate, h.RBAC.RequireModelProviderManager).Get("/api/model-providers", h.list)
	r.With(h.Auth.Authenticate, h.RBAC.RequireModelProviderManager).Post("/api/model-providers", h.create)
	r.With(h.Auth.Authenticate, h.RBAC.RequireModelProviderManager).Put("/api/model-providers/{id}", h.update)
	r.With(h.Auth.Authenticate, h.RBAC.RequireModelProviderManager).Delete("/api/model-providers/{id}", h.remove)
	r.With(h.Auth.Authenticate, h.RBAC.RequireModelProviderManager).Post("/api/model-providers/validate", h.validate)
}

func providerJSON(p *Provider) map[string]any {
	var baseURL any
	if p.BaseURL != nil {
		baseURL = *p.BaseURL
	}
	return map[string]any{
		"id":            p.ID,
		"name":          p.Name,
		"provider_type": p.Type,
		"base_url":      baseURL,
		"settings":      p.Settings,
		"created_at":    httpx.ISOString(p.CreatedAt),
		"modified_at":   httpx.ISOString(p.ModifiedAt),
	}
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	providers, err := h.svc.List(r.Context())
	if err != nil {
		httpx.JSON(w, http.StatusInternalServerError, map[string]any{"error": "Failed to retrieve model providers"})
		return
	}
	out := []map[string]any{}
	for _, p := range providers {
		out = append(out, providerJSON(p))
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"providers": out})
}

type upsertBody struct {
	Name         string         `json:"name"`
	ProviderType string         `json:"provider_type"`
	BaseURL      *string        `json:"base_url"`
	Secrets      *ai.Secrets    `json:"secrets"`
	Settings     map[string]any `json:"settings"`
}

func validateUpsert(body *upsertBody, requireName, requireSecrets bool) error {
	if requireName && body.Name == "" {
		return httpx.Validation("body must have required property 'name'")
	}
	switch body.ProviderType {
	case "anthropic", "openai", "bedrock", "openai-compatible":
	default:
		return httpx.Validation("body/provider_type must be equal to one of the allowed values")
	}
	if requireSecrets && body.Secrets == nil {
		return httpx.Validation("body must have required property 'secrets'")
	}
	if body.Settings == nil {
		return httpx.Validation("body must have required property 'settings'")
	}
	if model, ok := body.Settings["model"].(string); !ok || model == "" {
		return httpx.Validation("body/settings must have required property 'model'")
	}
	return nil
}

func (h *Handler) validationConfig(body *upsertBody) ai.Provider {
	base := ""
	if body.BaseURL != nil {
		base = *body.BaseURL
	}
	secrets := ai.Secrets{}
	if body.Secrets != nil {
		secrets = *body.Secrets
	}
	return ai.Provider{
		Type:     body.ProviderType,
		BaseURL:  base,
		Model:    httpx.String(body.Settings, "model"),
		Settings: body.Settings,
		Secrets:  secrets,
	}
}

func validProvider(ctx context.Context, body *upsertBody) ai.ValidationResult {
	p := &ai.Provider{
		Type:     body.ProviderType,
		Model:    httpx.String(body.Settings, "model"),
		Settings: body.Settings,
	}
	if body.BaseURL != nil {
		p.BaseURL = *body.BaseURL
	}
	if body.Secrets != nil {
		p.Secrets = *body.Secrets
	}
	return ai.Validate(ctx, *p)
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request) {
	var body upsertBody
	if err := httpx.DecodeJSON(r, &body); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if err := validateUpsert(&body, true, true); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if result := validProvider(r.Context(), &body); !result.Valid {
		httpx.JSON(w, http.StatusBadRequest, map[string]any{
			"error": "Invalid provider configuration: " + result.Message,
		})
		return
	}

	var existing string
	if err := h.DB.QueryRow(r.Context(), `SELECT id FROM model_providers WHERE name = $1`, body.Name).Scan(&existing); err == nil {
		httpx.JSON(w, http.StatusConflict, map[string]any{"error": "A provider with this name already exists"})
		return
	}

	sealed, err := h.svc.EncryptSecrets(*body.Secrets)
	if err != nil {
		httpx.JSON(w, http.StatusInternalServerError, map[string]any{"error": "Failed to save model provider"})
		return
	}

	var (
		id        string
		name, typ string
		baseURL   *string
		settings  []byte
		created   time.Time
		modified  time.Time
	)
	err = h.DB.QueryRow(r.Context(), `
		INSERT INTO model_providers (name, provider_type, base_url, settings, secrets)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING id, name, provider_type, base_url, settings, created_at, modified_at`,
		body.Name, body.ProviderType, body.BaseURL, body.Settings, sealed).
		Scan(&id, &name, &typ, &baseURL, &settings, &created, &modified)
	if err != nil {
		httpx.JSON(w, http.StatusInternalServerError, map[string]any{"error": "Failed to save model provider"})
		return
	}
	p := &Provider{ID: id, Name: name, Type: typ, BaseURL: baseURL, CreatedAt: created, ModifiedAt: modified}
	_ = json.Unmarshal(settings, &p.Settings)

	user := auth.UserFrom(r.Context())
	if h.Audit != nil && user != nil {
		h.Audit.MustLog(r.Context(), audit.EventModelProviderCreated, user.ID, map[string]any{
			"provider_id":   p.ID,
			"provider_name": p.Name,
			"provider_type": body.ProviderType,
			"model":         httpx.String(body.Settings, "model"),
			"method":        r.Method,
			"ip":            httpx.ClientIP(r),
			"user_agent":    r.Header.Get("User-Agent"),
		})
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"provider": providerJSON(p)})
}

func (h *Handler) update(w http.ResponseWriter, r *http.Request) {
	id := httpx.PathParam(r, "id")
	var body upsertBody
	if err := httpx.DecodeJSON(r, &body); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if err := validateUpsert(&body, true, false); err != nil {
		httpx.WriteError(w, err)
		return
	}
	var existing string
	if err := h.DB.QueryRow(r.Context(), `SELECT id FROM model_providers WHERE id = $1`, id).Scan(&existing); err != nil {
		if database.IsNoRows(err) {
			httpx.JSON(w, http.StatusNotFound, map[string]any{"error": "Model provider not found"})
		} else {
			httpx.JSON(w, http.StatusInternalServerError, map[string]any{"error": "Failed to update model provider"})
		}
		return
	}
	var conflict string
	if err := h.DB.QueryRow(r.Context(), `SELECT id FROM model_providers WHERE name = $1 AND id != $2`, body.Name, id).Scan(&conflict); err == nil {
		httpx.JSON(w, http.StatusConflict, map[string]any{"error": "A provider with this name already exists"})
		return
	}
	if body.Secrets != nil {
		if result := validProvider(r.Context(), &body); !result.Valid {
			httpx.JSON(w, http.StatusBadRequest, map[string]any{
				"error": "Invalid provider configuration: " + result.Message,
			})
			return
		}
	}

	var (
		name, typ string
		baseURL   *string
		settings  []byte
		created   time.Time
		modified  time.Time
	)
	var err error
	if body.Secrets != nil {
		sealed, encErr := h.svc.EncryptSecrets(*body.Secrets)
		if encErr != nil {
			httpx.JSON(w, http.StatusInternalServerError, map[string]any{"error": "Failed to update model provider"})
			return
		}
		err = h.DB.QueryRow(r.Context(), `
			UPDATE model_providers SET name = $2, provider_type = $3, base_url = $4, settings = $5, secrets = $6, modified_at = NOW()
			WHERE id = $1
			RETURNING id, name, provider_type, base_url, settings, created_at, modified_at`,
			id, body.Name, body.ProviderType, body.BaseURL, body.Settings, sealed).
			Scan(&id, &name, &typ, &baseURL, &settings, &created, &modified)
	} else {
		err = h.DB.QueryRow(r.Context(), `
			UPDATE model_providers SET name = $2, provider_type = $3, base_url = $4, settings = $5, modified_at = NOW()
			WHERE id = $1
			RETURNING id, name, provider_type, base_url, settings, created_at, modified_at`,
			id, body.Name, body.ProviderType, body.BaseURL, body.Settings).
			Scan(&id, &name, &typ, &baseURL, &settings, &created, &modified)
	}
	if err != nil {
		httpx.JSON(w, http.StatusInternalServerError, map[string]any{"error": "Failed to update model provider"})
		return
	}
	p := &Provider{ID: id, Name: name, Type: typ, BaseURL: baseURL, CreatedAt: created, ModifiedAt: modified}
	_ = json.Unmarshal(settings, &p.Settings)

	user := auth.UserFrom(r.Context())
	if h.Audit != nil && user != nil {
		h.Audit.MustLog(r.Context(), audit.EventModelProviderUpdated, user.ID, map[string]any{
			"provider_id":     p.ID,
			"provider_name":   p.Name,
			"provider_type":   body.ProviderType,
			"model":           httpx.String(body.Settings, "model"),
			"secrets_updated": body.Secrets != nil,
			"method":          r.Method,
			"ip":              httpx.ClientIP(r),
			"user_agent":      r.Header.Get("User-Agent"),
		})
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"provider": providerJSON(p)})
}

func (h *Handler) remove(w http.ResponseWriter, r *http.Request) {
	id := httpx.PathParam(r, "id")
	var name string
	if err := h.DB.QueryRow(r.Context(), `SELECT name FROM model_providers WHERE id = $1`, id).Scan(&name); err != nil {
		if database.IsNoRows(err) {
			httpx.JSON(w, http.StatusNotFound, map[string]any{"error": "Model provider not found"})
		} else {
			httpx.JSON(w, http.StatusInternalServerError, map[string]any{"error": "Failed to delete model provider"})
		}
		return
	}
	tag, err := h.DB.Exec(r.Context(), `DELETE FROM model_providers WHERE id = $1`, id)
	if err != nil || tag.RowsAffected() == 0 {
		httpx.JSON(w, http.StatusNotFound, map[string]any{"error": "Model provider not found"})
		return
	}
	user := auth.UserFrom(r.Context())
	if h.Audit != nil && user != nil {
		h.Audit.MustLog(r.Context(), audit.EventModelProviderDeleted, user.ID, map[string]any{
			"provider_id":   id,
			"provider_name": name,
			"method":        r.Method,
			"ip":            httpx.ClientIP(r),
			"user_agent":    r.Header.Get("User-Agent"),
		})
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"success": true})
}

func (h *Handler) validate(w http.ResponseWriter, r *http.Request) {
	var body upsertBody
	if err := httpx.DecodeJSON(r, &body); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if err := validateUpsert(&body, false, true); err != nil {
		httpx.WriteError(w, err)
		return
	}
	result := validProvider(r.Context(), &body)
	payload := map[string]any{"valid": result.Valid, "message": result.Message}
	if result.ProviderResponse != "" {
		payload["provider_response"] = result.ProviderResponse
	}
	httpx.JSON(w, http.StatusOK, payload)
}
