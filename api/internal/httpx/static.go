package httpx

import (
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// Static serves files from root and falls back to index.html for HTML
// navigations, matching @fastify/static plus the SPA not-found handler.
type Static struct {
	Root     string
	Log      interface{ Warn(string, ...any) }
	NotFound http.Handler
}

// ServeHTTP implements http.Handler.
func (s *Static) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		JSON(w, http.StatusNotFound, map[string]any{"message": "not found"})
		return
	}
	upath := path.Clean("/" + r.URL.Path)
	if strings.Contains(upath, "..") {
		http.NotFound(w, r)
		return
	}
	// Root maps to index.html.
	rel := strings.TrimPrefix(upath, "/")
	if rel == "" {
		rel = "index.html"
	}
	full := filepath.Join(s.Root, filepath.FromSlash(rel))

	// Refuse to escape the static root.
	if rootAbs, err := filepath.Abs(s.Root); err == nil {
		if abs, err := filepath.Abs(full); err != nil || !strings.HasPrefix(abs, rootAbs+string(os.PathSeparator)) && abs != rootAbs {
			http.NotFound(w, r)
			return
		}
	}

	if info, err := os.Stat(full); err == nil && !info.IsDir() {
		http.ServeFile(w, r, full)
		return
	}

	// An unknown file with an extension is a genuine 404, not an SPA route.
	if ext := path.Ext(upath); ext != "" {
		// Missing assets use the same JSON not-found body as unknown API paths.
		JSON(w, http.StatusNotFound, map[string]any{"message": "not found"})
		return
	}

	if WantsHTML(r) {
		index := filepath.Join(s.Root, "index.html")
		if _, err := os.Stat(index); err == nil {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			http.ServeFile(w, r, index)
			return
		}
	}
	if s.NotFound != nil {
		s.NotFound.ServeHTTP(w, r)
		return
	}
	JSON(w, http.StatusNotFound, map[string]any{"message": "not found"})
}
