// Package app wires all services and HTTP routes together.
package app

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"log/slog"

	"mcp-relay/api/internal/audit"
	"mcp-relay/api/internal/auth"
	"mcp-relay/api/internal/config"
	"mcp-relay/api/internal/database"
	"mcp-relay/api/internal/email"
	"mcp-relay/api/internal/handlers/apikeys"
	audithandlers "mcp-relay/api/internal/handlers/auditlogs"
	authhandlers "mcp-relay/api/internal/handlers/auth"
	"mcp-relay/api/internal/handlers/health"
	"mcp-relay/api/internal/handlers/mcpprofiles"
	"mcp-relay/api/internal/handlers/mcpservers"
	"mcp-relay/api/internal/handlers/mcpsse"
	"mcp-relay/api/internal/handlers/mcptools"
	"mcp-relay/api/internal/handlers/oauth"
	"mcp-relay/api/internal/handlers/profiles"
	rbachandlers "mcp-relay/api/internal/handlers/rbac"
	runhandlers "mcp-relay/api/internal/handlers/runs"
	taskhandlers "mcp-relay/api/internal/handlers/tasks"
	"mcp-relay/api/internal/handlers/users"
	webhookhandlers "mcp-relay/api/internal/handlers/webhooks"
	"mcp-relay/api/internal/handlers/wellknown"
	"mcp-relay/api/internal/httpx"
	"mcp-relay/api/internal/modelproviders"
	"mcp-relay/api/internal/oauthserver"
	"mcp-relay/api/internal/oidc"
	"mcp-relay/api/internal/profilemcp"
	"mcp-relay/api/internal/rbac"
	"mcp-relay/api/internal/session"
	"mcp-relay/api/internal/storage"
	"mcp-relay/api/internal/tasks"
)

// App bundles the assembled application.
type App struct {
	Config      *config.Config
	DB          *database.DB
	Log         *slog.Logger
	Router      http.Handler
	Session     *session.Manager
	Auth        *auth.Service
	RBAC        *rbac.Service
	Audit       *audit.Service
	OIDC        *oidc.Client
	Storage     *storage.Service
	Email       *email.Service
	Providers   *modelproviders.Service
	OAuthEngine *oauthserver.Service
	Runner      *tasks.Runner
}

// New builds the application.
func New(ctx context.Context, cfg *config.Config, db *database.DB, log *slog.Logger) (*App, error) {
	a := &App{Config: cfg, DB: db, Log: log}

	a.Audit = audit.New(db)
	a.RBAC = rbac.New(db, log)
	a.Session = session.New(db, cfg.SessionSecret, cfg.IsProduction(), time.Duration(cfg.SessionMaxAge())*time.Millisecond, log)

	redirectURL := cfg.CORSOrigin + "/api/auth/callback"
	a.OIDC = oidc.New(cfg.OIDCIssuerURL, cfg.OIDCClientID, cfg.OIDCClientSecret, redirectURL, cfg.IsDevelopment())
	a.Auth = auth.New(db, cfg, a.OIDC, log)
	a.Storage = storage.New(cfg, log)
	a.Email = email.New(cfg, log)
	a.Providers = modelproviders.New(db, cfg, log)
	a.Email.ValidateConfiguration()
	// Warn but continue when object storage is unavailable.
	if err := a.Storage.EnsureBucket(ctx); err != nil {
		log.Warn("failed to initialize S3 bucket - file uploads may not work", "error", err, "bucket", cfg.S3BucketName)
	}

	r := chi.NewRouter()
	r.Use(httpx.Recover(log))
	r.Use(httpx.HeadAsGet)
	r.Use(httpx.AccessLog(log))
	r.Use(httpx.CORS(cfg.CORSOrigins()))
	r.Use(httpx.MaxBodyBytes(8 << 20))
	r.Use(a.Session.Middleware)
	r.Use(noCacheAPI)

	healthHandler := &health.Handler{Config: cfg}
	healthHandler.Register(r)

	authHandler := &authhandlers.Handler{DB: db, Config: cfg, OIDC: a.OIDC, RBAC: a.RBAC, Audit: a.Audit}
	authHandler.Register(r)

	usersHandler := &users.Handler{DB: db, Auth: a.Auth, RBAC: a.RBAC}
	usersHandler.Register(r)

	apiKeysHandler := &apikeys.Handler{DB: db, Auth: a.Auth, Audit: a.Audit}
	apiKeysHandler.Register(r)

	rbacHandler := &rbachandlers.Handler{Auth: a.Auth, RBAC: a.RBAC}
	rbacHandler.Register(r)

	auditHandler := &audithandlers.Handler{DB: db, Auth: a.Auth, Audit: a.Audit, RBAC: a.RBAC}
	auditHandler.Register(r)

	providerHandler := modelproviders.NewHandler(db, cfg, a.Auth, a.RBAC, a.Audit, log)
	providerHandler.Register(r)

	mcpServersHandler := mcpservers.NewHandler(db, cfg, a.Auth, a.RBAC, a.Audit, a.Storage, log)
	mcpServersHandler.Register(r)
	mcpToolsHandler := mcptools.NewHandler(db, cfg, a.Auth, a.RBAC, a.Audit, a.Storage, log)
	mcpToolsHandler.Register(r)
	mcpSSEHandler := mcpsse.NewHandler(db, cfg, a.Auth, a.RBAC, a.Audit, a.Storage, log)
	mcpSSEHandler.Register(r)

	profilesHandler := profiles.NewHandler(db, cfg, a.Auth, a.RBAC, a.Audit, a.Storage, log)
	profilesHandler.Register(r)

	mcpProfilesHandler := mcpprofiles.NewHandler(db, cfg, a.Auth, a.RBAC, a.Audit, a.Storage, log)
	mcpProfilesHandler.Register(r)

	engine, err := oauthserver.New(db, cfg, log)
	if err != nil {
		return nil, fmt.Errorf("initialize oauth server: %w", err)
	}
	a.OAuthEngine = engine
	oauthHandler := &oauth.Handler{
		DB: db, Config: cfg, Auth: a.Auth, RBAC: a.RBAC, Audit: a.Audit,
		OIDC: a.OIDC, Log: log, Engine: engine,
	}
	oauthHandler.Register(r)
	wellknownHandler := &wellknown.Handler{DB: db, Config: cfg, Log: log}
	wellknownHandler.Register(r)

	taskHandler := taskhandlers.NewHandler(db, cfg, a.Auth, a.Audit, log)
	taskHandler.Register(r)
	runHandler := runhandlers.NewHandler(db, a.Auth, a.Audit, log)
	runHandler.Register(r)
	webhookHandler := webhookhandlers.NewHandler(db, cfg, a.Auth, a.Audit, log)
	webhookHandler.Register(r)

	executor := profilemcp.NewExecutor(db, cfg, log)
	a.Runner = tasks.NewRunner(db, cfg, log, executor)

	// Static SPA plus SPA-aware not-found behaviour.
	static := &httpx.Static{Root: cfg.StaticDir}
	r.NotFound(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet && req.Method != http.MethodHead {
			httpx.JSON(w, http.StatusNotFound, map[string]any{"message": "not found"})
			return
		}
		static.ServeHTTP(w, req)
	})
	r.Handle("/*", static)

	a.Router = r
	return a, nil
}

// noCacheAPI prevents intermediary caching of authenticated API responses.
func noCacheAPI(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(r.URL.Path) >= 4 && r.URL.Path[:4] == "/api" {
			w.Header().Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}

// ListenAndServe starts the HTTP server.
func (a *App) ListenAndServe(ctx context.Context) error {
	srv := &http.Server{
		Addr:              fmt.Sprintf("%s:%d", a.Config.Host, a.Config.Port),
		Handler:           a.Router,
		ReadHeaderTimeout: 30 * time.Second,
	}
	return srv.ListenAndServe()
}

// Handler is exposed for tests.
func (a *App) Handler() http.Handler { return a.Router }
