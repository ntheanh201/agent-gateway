package a2a

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Limits of a card fetch.
const (
	CardTimeout  = 5 * time.Second
	CardMaxBytes = 256 << 10
)

// WellKnownPath is where an agent publishes its card.
const WellKnownPath = "/.well-known/agent-card.json"

// Protocol bindings.
const (
	BindingJSONRPC = "JSONRPC"
	BindingREST    = "HTTP+JSON"
)

// ExtensionURI marks a card that the gateway rewrote.
const ExtensionURI = "urn:mcp-relay:a2a:gateway"

// Interface is one way to reach an agent.
type Interface struct {
	URL             string `json:"url"`
	ProtocolBinding string `json:"protocolBinding"`
	ProtocolVersion string `json:"protocolVersion,omitempty"`
}

// Card is the part of an Agent Card the gateway reads.
type Card struct {
	Name       string
	Version    string
	Legacy     bool // 0.3 shape: top-level url, no supportedInterfaces
	Interfaces []Interface
}

// ParseCard reads a 1.0 card, or a 0.3 card whose url and preferredTransport
// become interface entries.
func ParseCard(raw []byte) (*Card, error) {
	var doc struct {
		Name                 string      `json:"name"`
		Version              string      `json:"version"`
		SupportedInterfaces  []Interface `json:"supportedInterfaces"`
		URL                  string      `json:"url"`
		PreferredTransport   string      `json:"preferredTransport"`
		ProtocolVersion      string      `json:"protocolVersion"`
		AdditionalInterfaces []struct {
			URL       string `json:"url"`
			Transport string `json:"transport"`
		} `json:"additionalInterfaces"`
		Skills []map[string]any `json:"skills"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, errors.New("the card is not a valid Agent Card JSON object")
	}
	if strings.TrimSpace(doc.Name) == "" {
		return nil, errors.New("the card has no name")
	}
	c := &Card{Name: doc.Name, Version: doc.Version, Interfaces: doc.SupportedInterfaces}
	if len(c.Interfaces) == 0 {
		if doc.URL == "" {
			return nil, errors.New("the card has neither supportedInterfaces nor url")
		}
		c.Legacy = true
		version := doc.ProtocolVersion
		if version == "" {
			version = "0.3.0"
		}
		transport := doc.PreferredTransport
		if transport == "" {
			transport = BindingJSONRPC
		}
		c.Interfaces = []Interface{{URL: doc.URL, ProtocolBinding: transport, ProtocolVersion: version}}
		for _, i := range doc.AdditionalInterfaces {
			if i.URL != doc.URL || i.Transport != transport {
				c.Interfaces = append(c.Interfaces, Interface{URL: i.URL, ProtocolBinding: i.Transport, ProtocolVersion: version})
			}
		}
	}
	return c, nil
}

// Preferred is the first interface the gateway can forward to: JSON-RPC, else
// HTTP+JSON.
func (c *Card) Preferred() (Interface, bool) {
	for _, binding := range []string{BindingJSONRPC, BindingREST} {
		for _, i := range c.Interfaces {
			if strings.EqualFold(i.ProtocolBinding, binding) {
				i.ProtocolBinding = binding
				return i, true
			}
		}
	}
	return Interface{}, false
}

// FetchCard downloads and parses a card: 5 s, 256 KiB, no redirect to another
// host, addresses checked by transport.
func FetchCard(ctx context.Context, transport http.RoundTripper, cardURL string) (json.RawMessage, *Card, error) {
	if err := ValidateURL(cardURL); err != nil {
		return nil, nil, fmt.Errorf("card URL %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, CardTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cardURL, nil)
	if err != nil {
		return nil, nil, errors.New("card URL is invalid")
	}
	req.Header.Set("Accept", "application/json")
	client := &http.Client{Transport: transport, CheckRedirect: sameHostRedirects}
	resp, err := client.Do(req)
	if err != nil {
		return nil, nil, fetchError(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, nil, fmt.Errorf("card fetch answered HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, CardMaxBytes+1))
	if err != nil {
		return nil, nil, fetchError(err)
	}
	if len(body) > CardMaxBytes {
		return nil, nil, fmt.Errorf("the card is larger than %d KiB", CardMaxBytes>>10)
	}
	// jsonb cannot hold U+0000.
	if bytes.Contains(body, []byte(`\u0000`)) {
		return nil, nil, errors.New("the card contains a NUL character")
	}
	card, err := ParseCard(body)
	if err != nil {
		return nil, nil, err
	}
	return body, card, nil
}

func fetchError(err error) error {
	switch {
	case errors.Is(err, ErrBlockedAddress):
		return fmt.Errorf("card fetch refused: %w", ErrBlockedAddress)
	case errors.Is(err, errRedirect):
		return fmt.Errorf("card fetch refused: %w", errRedirect)
	case errors.Is(err, context.DeadlineExceeded):
		return fmt.Errorf("card fetch timed out after %s", CardTimeout)
	}
	return errors.New("card fetch failed: the agent could not be reached")
}

// Rewrite is the card callers see: the only interface is the gateway, the only
// credential the caller's agent key. Signatures are dropped because the card is
// altered, and so are the features the gateway does not forward (push
// notifications, extended card).
func Rewrite(raw []byte, gatewayURL string) (map[string]any, error) {
	card, err := ParseCard(raw)
	if err != nil {
		return nil, err
	}
	var doc map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		return nil, err
	}
	_, signed := doc["signatures"]
	for _, key := range []string{"signatures", "url", "preferredTransport", "additionalInterfaces", "protocolVersion",
		"securitySchemes", "securityRequirements", "security", "supportsAuthenticatedExtendedCard"} {
		delete(doc, key)
	}
	if skills, ok := doc["skills"].([]any); ok {
		for _, s := range skills {
			if skill, ok := s.(map[string]any); ok {
				delete(skill, "security")
				delete(skill, "securityRequirements")
			}
		}
	}
	iface := Interface{URL: gatewayURL, ProtocolBinding: BindingJSONRPC, ProtocolVersion: "1.0"}
	if p, ok := card.Preferred(); ok {
		// An agent without JSON-RPC cannot be offered as if it had it.
		iface.ProtocolBinding = p.ProtocolBinding
		if p.ProtocolVersion != "" {
			iface.ProtocolVersion = p.ProtocolVersion
		}
	}
	doc["supportedInterfaces"] = []Interface{iface}
	const scheme = "gatewayAgentKey"
	const hint = "Agent key (agt_…) of the calling agent, issued by the gateway"
	if card.Legacy {
		doc["url"], doc["preferredTransport"], doc["protocolVersion"] = gatewayURL, iface.ProtocolBinding, iface.ProtocolVersion
		doc["securitySchemes"] = map[string]any{scheme: map[string]any{"type": "http", "scheme": "bearer", "description": hint}}
		doc["security"] = []any{map[string]any{scheme: []string{}}}
	} else {
		doc["securitySchemes"] = map[string]any{scheme: map[string]any{
			"httpAuthSecurityScheme": map[string]any{"scheme": "Bearer", "description": hint}}}
		doc["securityRequirements"] = []any{map[string]any{"schemes": map[string]any{scheme: map[string]any{"list": []string{}}}}}
	}
	caps, _ := doc["capabilities"].(map[string]any)
	if caps == nil {
		caps = map[string]any{}
	}
	caps["pushNotifications"] = false
	delete(caps, "extendedAgentCard")
	extensions, _ := caps["extensions"].([]any)
	caps["extensions"] = append(extensions, map[string]any{
		"uri":         ExtensionURI,
		"description": "Card rewritten by the Agent Gateway; calls go through the gateway. The agent's signatures do not cover this card and were removed.",
		"required":    false,
		"params":      map[string]any{"signaturesRemoved": signed},
	})
	doc["capabilities"] = caps
	return doc, nil
}
