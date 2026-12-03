package httpx

import (
	"net/http"

	"github.com/go-chi/chi/v5"
)

// chiURLParam is isolated so the rest of the package does not need chi types.
func chiURLParam(r *http.Request, name string) string {
	return chi.URLParam(r, name)
}
