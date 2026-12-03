package oauth

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"mcp-relay/api/internal/httpx"
	"mcp-relay/api/internal/oauthdiscovery"
	"mcp-relay/api/internal/tasks"
)

// discoverOAuth implements POST /api/oauth/discover. It performs OAuth
// discovery server-side so browser CORS restrictions do not block providers
// such as GitLab and Supabase.
func (h *Handler) discoverOAuth(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.authUser(w, r); !ok {
		return
	}
	body, err := httpx.DecodeMap(r)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	rawURL, _ := body["url"].(string)
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		httpx.WriteError(w, httpx.Validation("body must have required property 'url'"))
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()

	discoverer := h.Discovery
	if discoverer == nil {
		discoverer = &oauthdiscovery.Discoverer{
			Client: &http.Client{
				Timeout: 15 * time.Second,
				CheckRedirect: func(*http.Request, []*http.Request) error {
					return http.ErrUseLastResponse
				},
			},
			Guard: h.discoveryGuard(),
		}
	}

	result, err := discoverer.Discover(ctx, rawURL)
	if err != nil {
		message := err.Error()
		status := http.StatusBadGateway
		if strings.HasPrefix(message, "Invalid URL") || strings.HasPrefix(message, "URL blocked") {
			status = http.StatusBadRequest
		}
		httpx.JSON(w, status, map[string]any{"error": message})
		return
	}
	httpx.JSON(w, http.StatusOK, result)
}

// discoveryGuard validates every URL fetched during discovery against the same
// SSRF rules used for webhooks. Validation results are cached per origin.
func (h *Handler) discoveryGuard() func(context.Context, string) error {
	validator := tasks.NewWebhookValidator(h.Config, h.Log)
	results := map[string]string{}
	return func(ctx context.Context, rawURL string) error {
		parsed, err := url.Parse(rawURL)
		if err != nil || parsed.Host == "" {
			return fmt.Errorf("URL blocked: invalid URL")
		}
		key := strings.ToLower(parsed.Scheme + "://" + parsed.Host)
		message, ok := results[key]
		if !ok {
			message = validator.ValidateURL(ctx, rawURL)
			if message != "" {
				message = strings.ReplaceAll(message, "Webhook URL", "URL")
			}
			results[key] = message
		}
		if message != "" {
			return fmt.Errorf("%s", message)
		}
		return nil
	}
}
