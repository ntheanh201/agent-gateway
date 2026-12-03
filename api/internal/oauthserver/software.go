package oauthserver

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"strconv"
	"strings"
	"time"
)

// SoftwareStatement is the RFC 7591 software-statement claim set. Optional
// fields are pointers so they can be omitted exactly like the Node.js spreads.
type SoftwareStatement struct {
	ISS                     string
	IAT                     int64
	EXP                     int64
	SoftwareID              string
	ClientName              string
	ClientURI               *string
	LogoURI                 *string
	RedirectURIs            []string
	GrantTypes              []string
	ResponseTypes           []string
	TokenEndpointAuthMethod string
	Scope                   *string
	Contacts                []string
	TosURI                  *string
	PolicyURI               *string
	SoftwareVersion         *string
}

// orderedWriter serializes an object preserving insertion order, which keeps
// the JWT payload byte-compatible with jose's SignJWT.
type orderedWriter struct {
	b     strings.Builder
	first bool
}

func newOrderedWriter() *orderedWriter {
	w := &orderedWriter{first: true}
	w.b.WriteByte('{')
	return w
}

func (w *orderedWriter) key(k string) {
	if !w.first {
		w.b.WriteByte(',')
	}
	w.first = false
	raw, _ := json.Marshal(k)
	w.b.Write(raw)
	w.b.WriteByte(':')
}

func (w *orderedWriter) String(k, v string) {
	w.key(k)
	raw, _ := json.Marshal(v)
	w.b.Write(raw)
}

func (w *orderedWriter) Int64(k string, v int64) {
	w.key(k)
	w.b.WriteString(strconv.FormatInt(v, 10))
}

func (w *orderedWriter) Strings(k string, v []string) {
	w.key(k)
	raw, _ := json.Marshal(v)
	w.b.Write(raw)
}

func (w *orderedWriter) Pointer(k string, v *string) {
	if v == nil {
		return
	}
	w.String(k, *v)
}

func (w *orderedWriter) Array(k string, v []string) {
	if len(v) == 0 {
		return
	}
	w.Strings(k, v)
}

func (w *orderedWriter) finish() []byte {
	w.b.WriteByte('}')
	return []byte(w.b.String())
}

// payload builds the claim object in the documented key order.
func (c SoftwareStatement) payload() []byte {
	w := newOrderedWriter()
	w.String("iss", c.ISS)
	w.Int64("iat", c.IAT)
	w.Int64("exp", c.EXP)
	w.String("software_id", c.SoftwareID)
	w.String("client_name", c.ClientName)
	w.Pointer("client_uri", c.ClientURI)
	w.Pointer("logo_uri", c.LogoURI)
	w.Strings("redirect_uris", c.RedirectURIs)
	w.Strings("grant_types", c.GrantTypes)
	w.Strings("response_types", c.ResponseTypes)
	w.String("token_endpoint_auth_method", c.TokenEndpointAuthMethod)
	w.Pointer("scope", c.Scope)
	w.Array("contacts", c.Contacts)
	w.Pointer("tos_uri", c.TosURI)
	w.Pointer("policy_uri", c.PolicyURI)
	w.Pointer("software_version", c.SoftwareVersion)
	return w.finish()
}

// Metadata returns the claim set as a generic map for the API response.
func (c SoftwareStatement) Metadata() map[string]any {
	out := map[string]any{
		"iss":                        c.ISS,
		"iat":                        c.IAT,
		"exp":                        c.EXP,
		"software_id":                c.SoftwareID,
		"client_name":                c.ClientName,
		"redirect_uris":              c.RedirectURIs,
		"grant_types":                c.GrantTypes,
		"response_types":             c.ResponseTypes,
		"token_endpoint_auth_method": c.TokenEndpointAuthMethod,
	}
	if c.ClientURI != nil {
		out["client_uri"] = *c.ClientURI
	}
	if c.LogoURI != nil {
		out["logo_uri"] = *c.LogoURI
	}
	if c.Scope != nil {
		out["scope"] = *c.Scope
	}
	if len(c.Contacts) > 0 {
		out["contacts"] = c.Contacts
	}
	if c.TosURI != nil {
		out["tos_uri"] = *c.TosURI
	}
	if c.PolicyURI != nil {
		out["policy_uri"] = *c.PolicyURI
	}
	if c.SoftwareVersion != nil {
		out["software_version"] = *c.SoftwareVersion
	}
	return out
}

// GenerateSoftwareStatement signs the claim set as an HS256 JWT using
// sha256(IRON_SECRET || "software-statement") and returns the compact JWT plus
// the metadata object.
func (s *Service) GenerateSoftwareStatement(c SoftwareStatement) (string, map[string]any, error) {
	header := []byte(`{"alg":"HS256","typ":"JWT"}`)
	payload := c.payload()
	signingInput := b64(header) + "." + b64(payload)
	mac := hmac.New(sha256.New, s.softwareStatementKey())
	mac.Write([]byte(signingInput))
	jwt := signingInput + "." + b64(mac.Sum(nil))
	return jwt, c.Metadata(), nil
}

// NewSoftwareStatement builds a claim set with the documented defaults.
func NewSoftwareStatement(iss, softwareID, clientName string, redirectURIs []string) SoftwareStatement {
	now := time.Now().Unix()
	return SoftwareStatement{
		ISS:                     iss,
		IAT:                     now,
		EXP:                     now + 365*24*60*60,
		SoftwareID:              softwareID,
		ClientName:              clientName,
		RedirectURIs:            redirectURIs,
		GrantTypes:              []string{"authorization_code", "refresh_token"},
		ResponseTypes:           []string{"code"},
		TokenEndpointAuthMethod: "client_secret_post",
	}
}
