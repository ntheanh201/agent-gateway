package policy

import (
	"context"
	"net"
	"net/http"
)

// Check decides one call identified by ids. With no enabled policy and the
// legacy default nothing else is read.
func (e *Engine) Check(ctx context.Context, c Call) (Decision, error) {
	var idle bool
	err := e.DB.QueryRow(ctx, `
		SELECT NOT EXISTS (SELECT 1 FROM policies WHERE enabled)
		   AND NOT EXISTS (SELECT 1 FROM gateway_settings WHERE key = $1 AND value = '"deny"'::jsonb)`,
		SettingDefault).Scan(&idle)
	if err != nil {
		return Decision{}, err
	}
	if idle {
		return Decision{Effect: Allow, Matched: []Hit{}, AuditOnly: []Hit{}}, nil
	}
	if c.IP == "" {
		c.IP = IPFrom(ctx)
	}
	in, err := e.Build(ctx, c)
	if err != nil {
		return Decision{}, err
	}
	return e.Evaluate(ctx, in)
}

// Decided reports whether a policy, or the default deny, produced the outcome.
func (d *Decision) Decided() bool { return d.PolicyID != "" || d.Effect == Deny }

type ipKey struct{}

// ClientIP keeps the peer address of a request for request.ip. Forwarding
// headers are not trusted: behind a proxy this is the proxy's address.
func ClientIP(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil {
			host = r.RemoteAddr
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ipKey{}, host)))
	})
}

// IPFrom returns the peer address of the request behind ctx, or "".
func IPFrom(ctx context.Context) string {
	v, _ := ctx.Value(ipKey{}).(string)
	return v
}

// WithoutIP hides the peer address of ctx.
func WithoutIP(ctx context.Context) context.Context { return context.WithValue(ctx, ipKey{}, "") }
