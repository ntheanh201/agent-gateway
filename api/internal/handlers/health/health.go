// Package health implements /api/health and /api/ready.
package health

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"mcp-relay/api/internal/config"
	"mcp-relay/api/internal/httpx"
)

// Handler serves health routes.
type Handler struct {
	Config *config.Config
}

// Register mounts the health routes.
func (h *Handler) Register(r chi.Router) {
	r.Get("/api/health", func(w http.ResponseWriter, r *http.Request) {
		httpx.JSON(w, http.StatusOK, map[string]any{
			"status":    "ok",
			"timestamp": httpx.NowISO(),
			"commit":    h.Config.GitCommit,
		})
	})
	r.Get("/api/ready", func(w http.ResponseWriter, r *http.Request) {
		httpx.JSON(w, http.StatusOK, map[string]any{"ready": true})
	})
}
