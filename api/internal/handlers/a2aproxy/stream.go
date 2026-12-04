package a2aproxy

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"mcp-relay/api/internal/agents"
	"mcp-relay/api/internal/guard"
	"mcp-relay/api/internal/guardrails"
	"mcp-relay/api/internal/mcpclient"
)

var errTooLarge = errors.New("event too large")

// lineReader splits an event stream on CR, LF or CRLF, as clients do, so no
// line can slip past inspection. It never waits for the byte after a CR.
type lineReader struct {
	r      *bufio.Reader
	skipLF bool
}

func (l *lineReader) next(limit int) (string, error) {
	var b strings.Builder
	for {
		c, err := l.r.ReadByte()
		if err != nil {
			return b.String(), err
		}
		skip := l.skipLF
		l.skipLF = false
		switch c {
		case '\n':
			if skip {
				continue
			}
			return b.String(), nil
		case '\r':
			l.skipLF = true
			return b.String(), nil
		}
		if b.Len() >= limit {
			return "", errTooLarge
		}
		b.WriteByte(c)
	}
}

type revoked struct{ reason string }

func (r revoked) Error() string { return r.reason }

// watch ends an open stream when the call would no longer be admitted.
func (h *Handler) watch(ctx context.Context, cancel context.CancelCauseFunc, c *call) {
	tick := time.NewTicker(recheckInterval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		var reason string
		err := h.DB.QueryRow(ctx, `
			SELECT CASE
			  WHEN EXISTS (SELECT 1 FROM gateway_settings WHERE key = $4 AND value = 'true'::jsonb) THEN 'gateway kill switch is on'
			  WHEN NOT EXISTS (SELECT 1 FROM agents a JOIN agent_keys k ON k.agent_id = a.id
			                    WHERE a.id = $1 AND k.id = $3 AND a.status = 'active' AND k.revoked_at IS NULL
			                      AND (k.expires_at IS NULL OR k.expires_at > now())) THEN 'calling agent or its key is no longer active'
			  WHEN NOT EXISTS (SELECT 1 FROM agents t WHERE t.id = $2 AND t.status = 'active') THEN 'target agent is no longer active'
			  WHEN NOT EXISTS (SELECT 1 FROM agents t WHERE t.id = $2 AND (t.a2a_callers = 'registered'
			                    OR EXISTS (SELECT 1 FROM a2a_allow l WHERE l.target_agent_id = t.id AND l.caller_agent_id = $1)))
			       THEN 'calling agent is no longer allowed to call this agent'
			  ELSE '' END`, c.key.Agent.ID, c.target.ID, c.key.KeyID, agents.SettingKillSwitch).Scan(&reason)
		if err == nil && reason != "" {
			cancel(revoked{reason})
			return
		}
	}
}

// stream relays server-sent events one by one, each redacted and flushed as it
// arrives.
func (h *Handler) stream(ctx context.Context, cancel context.CancelCauseFunc, c *call, resp *http.Response) {
	header := c.w.Header()
	header.Set("Content-Type", "text/event-stream")
	header.Set("Cache-Control", "no-cache, no-store")
	header.Set("X-Accel-Buffering", "no")
	header.Set("X-Content-Type-Options", "nosniff")
	c.w.WriteHeader(http.StatusOK)
	mcpclient.Flush(c.w)

	done := make(chan struct{})
	go func() {
		defer close(done)
		h.watch(ctx, cancel, c)
	}()

	write := func(s string) bool {
		if _, err := io.WriteString(c.w, s); err != nil {
			return false
		}
		mcpclient.Flush(c.w)
		return true
	}

	var (
		lines    = &lineReader{r: bufio.NewReader(resp.Body)}
		fields   []string // event, id and retry lines of the pending event
		data     []string
		size     int
		decision = "allowed"
		reason   string
		readErr  error
	)
	for {
		line, err := lines.next(maxResponseBytes)
		if err == nil {
			if size += len(line); size > maxResponseBytes {
				err = errTooLarge
			}
		}
		if err != nil {
			readErr = err // an event without its blank line is incomplete and dropped
			break
		}
		if line != "" {
			name, value, _ := strings.Cut(line, ":")
			value = strings.TrimPrefix(value, " ")
			switch name {
			case "": // comment: keeps the connection alive, its text is dropped
				if len(data) == 0 && !write(":\n\n") {
					readErr = context.Canceled
				}
			case "data":
				data = append(data, value)
			case "event", "id", "retry":
				fields = append(fields, name+": "+value)
			}
			if readErr != nil {
				break
			}
			continue
		}
		if len(data) > 0 {
			out, failure := h.event(c, strings.Join(data, "\n"))
			if failure != "" {
				decision, reason = "error", failure
			}
			var b strings.Builder
			for _, f := range fields {
				b.WriteString(f + "\n")
			}
			for _, l := range strings.Split(out, "\n") {
				b.WriteString("data: " + l + "\n")
			}
			b.WriteString("\n")
			if !write(b.String()) {
				readErr = context.Canceled
				break
			}
		}
		fields, data, size = nil, nil, 0
	}
	var cut revoked
	switch {
	case errors.As(context.Cause(ctx), &cut):
		decision, reason = "blocked", cut.reason
		write("data: " + string(c.streamError(callerDisabled, cut.reason)) + "\n\n")
	case c.r.Context().Err() != nil || errors.Is(readErr, context.Canceled):
		if reason == "" {
			reason = "the caller disconnected"
		}
	case !errors.Is(readErr, io.EOF):
		decision, reason = "error", "the stream from the target agent broke off"
		switch {
		case errors.Is(context.Cause(ctx), context.DeadlineExceeded):
			reason = "the stream reached the gateway's time limit"
		case errors.Is(readErr, errTooLarge):
			reason = "the target agent sent an event that is too large"
		}
		write("data: " + string(c.streamError(upstreamFailed, reason)) + "\n\n")
	}
	cancel(nil)
	<-done
	h.update(c, decision, reason, resp.StatusCode)
	h.audit(c, decision, reason)
}

// event inspects one event's data and returns what to send, and the error the
// event carries, if any.
func (h *Handler) event(c *call, data string) (out, failure string) {
	value, err := decode([]byte(data))
	object, ok := value.(map[string]any)
	if err != nil || !ok {
		return h.redactEventText(c, data), ""
	}
	payload := object
	if c.rpc {
		payload, _ = object["result"].(map[string]any)
	}
	if payload != nil {
		before := c.taskID
		c.observe(payload)
		if c.taskID != before {
			// Recorded before the caller learns the id.
			h.update(c, "allowed", "", http.StatusOK)
		}
	}
	redact(object, c)
	raw, err := encode(object)
	if err != nil {
		return "{}", "an event could not be encoded"
	}
	return string(raw), errorMessage(object)
}

// redactEventText runs the built-in result guard over one non-JSON event body.
// Its notice to a model is not added to agent-to-agent traffic; the finding is
// recorded.
func (h *Handler) redactEventText(c *call, data string) string {
	findings := []guard.Finding{}
	out := guardrails.RedactText(data, &findings)
	c.findings = append(c.findings, findings...)
	return out
}
