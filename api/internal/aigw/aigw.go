// Package aigw is the adapter to the AI Gateway (AIGW), the LLM data plane.
// Agent Gateway owns agent identity; AIGW holds the LLM keys. The package
// only talks to the provider's admin API: no database, no HTTP handlers.
package aigw

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// KeySpec is the desired configuration of an agent's LLM key.
type KeySpec struct {
	Alias          string   // "agent:<agent name>"
	Models         []string // empty = no model at all, never "every model"
	MaxBudgetUSD   *float64
	BudgetDuration string // "30d"
	RPM, TPM       *int
	TeamID         string            // "" = none
	Metadata       map[string]string // agent_id, agent_name, owner_email, managed_by="agent-gateway"
}

// IssuedKey is a freshly created key. Secret is shown once and never stored.
type IssuedKey struct {
	Secret     string `json:"-"`
	ExternalID string `json:"external_id"`
	Prefix     string `json:"prefix"`
}

// KeyState is what AIGW currently holds for a key.
type KeyState struct {
	ExternalID    string     `json:"external_id"`
	Blocked       bool       `json:"blocked"`
	Exists        bool       `json:"exists"`
	SpendUSD      float64    `json:"spend_usd"`
	MaxBudgetUSD  *float64   `json:"budget_usd"`
	BudgetResetAt *time.Time `json:"budget_reset_at"`
	Models        []string   `json:"models"`
	RPM           *int       `json:"rpm"`
	TPM           *int       `json:"tpm"`
}

// Call is one LLM request made with a key.
type Call struct {
	RequestID        string    `json:"request_id"`
	Model            string    `json:"model"`
	Status           string    `json:"status"` // "success" | "failure"
	PromptTokens     int       `json:"prompt_tokens"`
	CompletionTokens int       `json:"completion_tokens"`
	SpendUSD         float64   `json:"spend_usd"`
	StartedAt        time.Time `json:"started_at"`
	DurationMS       int       `json:"duration_ms"`
	// TraceID and ParentSpanID are the W3C trace context the caller sent with
	// the request, or "".
	TraceID      string `json:"trace_id,omitempty"`
	ParentSpanID string `json:"parent_span_id,omitempty"`
}

// Status describes the connection to AIGW.
type Status struct {
	Provider  string   `json:"provider"`
	BaseURL   string   `json:"base_url"`
	Reachable bool     `json:"reachable"`
	Version   string   `json:"version"`
	Models    []string `json:"models"`
	Error     string   `json:"error"`
}

// Provider manages LLM keys in one AIGW implementation.
type Provider interface {
	Name() string
	Status(ctx context.Context) Status
	Models(ctx context.Context) ([]string, error)
	CreateKey(ctx context.Context, spec KeySpec) (IssuedKey, error)
	UpdateKey(ctx context.Context, externalID string, spec KeySpec) error
	SetBlocked(ctx context.Context, externalID string, blocked bool) error
	DeleteKey(ctx context.Context, externalID string) error
	// KeyState returns Exists=false and no error when AIGW no longer has the key.
	KeyState(ctx context.Context, externalID string) (KeyState, error)
	// Calls returns the calls started at or after since, oldest first. A
	// provider may also return slightly older ones (late log writes), so
	// callers must dedupe on RequestID.
	Calls(ctx context.Context, externalID string, since time.Time) ([]Call, error)
}

// ErrNotFound is returned when AIGW does not have the key.
var ErrNotFound = errors.New("aigw: key not found")

// errNoModels guards CreateKey: some gateways read an empty list as "all models".
var errNoModels = errors.New("aigw: a key needs at least one model")

// New builds the provider named by provider ("" means "litellm").
// A nil httpClient gets a default one; every call is bounded to 10s either way.
func New(provider, baseURL, masterKey string, httpClient *http.Client) (Provider, error) {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "", "litellm":
		return newLiteLLM(baseURL, masterKey, httpClient)
	default:
		return nil, fmt.Errorf("aigw: unknown provider %q (supported: litellm)", provider)
	}
}

// keyPrefix is the displayable start of a secret.
func keyPrefix(secret string) string {
	r := []rune(secret)
	if len(r) > 7 {
		r = r[:7]
	}
	return string(r) + "…"
}
