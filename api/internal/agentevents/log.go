// Package agentevents is the AAP event stream (§11): a durable per-agent log of
// CloudEvents, the hub of open streams, acknowledgement tracking, resend,
// presence and retention.
package agentevents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"mcp-relay/api/internal/database"
)

// Event types (§11.3).
const (
	GrantCreated     = "agentapp.grant.created"
	GrantRevoked     = "agentapp.grant.revoked"
	ProposalExecuted = "agentapp.proposal.executed"
	ProposalFailed   = "agentapp.proposal.failed"
	ProposalRejected = "agentapp.proposal.rejected"
	ProposalExpired  = "agentapp.proposal.expired"
	StreamGap        = "agentapp.stream.gap"
)

var (
	// ErrNotFound means the agent has no event with that id.
	ErrNotFound = errors.New("event not found")
	// ErrBadID means an id that this log never produced.
	ErrBadID = errors.New("malformed event id")
	// ErrCursorExpired means events after the cursor were already removed.
	ErrCursorExpired = errors.New("cursor is older than the event log")
)

// Event is one entry of an agent's log.
type Event struct {
	Seq  int64
	Type string
	Time time.Time
	Data json.RawMessage
}

// ID is the opaque, increasing event id: both the CloudEvent and the SSE id.
func (e Event) ID() string { return FormatID(e.Seq) }

// FormatID renders a log position as an event id.
func FormatID(seq int64) string { return fmt.Sprintf("%020d", seq) }

// ParseID reverses FormatID.
func ParseID(id string) (int64, error) {
	if len(id) != 20 || strings.Trim(id, "0123456789") != "" {
		return 0, ErrBadID
	}
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return 0, ErrBadID
	}
	return n, nil
}

// CloudEvent is the wire form (§11.2).
type CloudEvent struct {
	SpecVersion     string          `json:"specversion"`
	ID              string          `json:"id"`
	Source          string          `json:"source"`
	Type            string          `json:"type"`
	Time            string          `json:"time"`
	DataContentType string          `json:"datacontenttype"`
	Data            json.RawMessage `json:"data"`
}

// Source is the CloudEvent source of a gateway reachable at origin.
func Source(origin string) string { return strings.TrimRight(origin, "/") + "/agent/v1" }

// CloudEvent renders the event.
func (e Event) CloudEvent(source string) CloudEvent {
	return CloudEvent{
		SpecVersion: "1.0", ID: e.ID(), Source: source, Type: e.Type,
		Time: e.Time.UTC().Format(time.RFC3339Nano), DataContentType: "application/json", Data: e.Data,
	}
}

var credentialPattern = regexp.MustCompile(`\b(agt_|mcpr_|sk-)[A-Za-z0-9_\-]{8,}|(?i:bearer)\s+[A-Za-z0-9._~+/\-]{16,}=*|\beyJ[A-Za-z0-9_\-]{8,}\.[A-Za-z0-9_\-]{8,}\.[A-Za-z0-9_\-]+`)

var credentialNames = map[string]bool{
	"token": true, "access_token": true, "refresh_token": true, "id_token": true, "key": true,
	"api_key": true, "apikey": true, "secret": true, "client_secret": true, "password": true,
	"authorization": true, "cookie": true,
}

const redacted = "[redacted]"

// scrub removes tokens and keys from event data (§11.2.4). Results carry
// upstream text, so this does not trust the emitter.
func scrub(v any) any {
	switch x := v.(type) {
	case map[string]any:
		for k, child := range x {
			if _, isString := child.(string); isString && credentialNames[strings.ToLower(k)] {
				x[k] = redacted
				continue
			}
			x[k] = scrub(child)
		}
	case []any:
		for i := range x {
			x[i] = scrub(x[i])
		}
	case string:
		return credentialPattern.ReplaceAllString(x, redacted)
	}
	return v
}

func encodeData(userID string, data map[string]any) (string, error) {
	raw, err := json.Marshal(data)
	if err != nil {
		return "", err
	}
	m := map[string]any{}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()
	if err := dec.Decode(&m); err != nil {
		return "", err
	}
	if m == nil {
		m = map[string]any{}
	}
	scrub(m)
	m["user"] = userID
	out, err := json.Marshal(m)
	return string(out), err
}

// insert appends within tx. The per-agent lock makes ids commit in order, so a
// reader that has seen an id never later finds a smaller new one.
func insert(ctx context.Context, tx pgx.Tx, agentID, userID, eventType string, data map[string]any) error {
	payload, err := encodeData(userID, data)
	if err != nil {
		return fmt.Errorf("encode event data: %w", err)
	}
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('agent_events:' || lower($1), 0))`, agentID); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO agent_events (agent_id, type, data) VALUES ($1, $2, $3)`, agentID, eventType, payload)
	return err
}

// Emit appends an event about userID to the agent's log and wakes its open
// streams. data gets "user": userID added.
func Emit(ctx context.Context, db *database.DB, agentID, userID, eventType string, data map[string]any) error {
	if err := db.Transaction(ctx, func(tx pgx.Tx) error {
		return insert(ctx, tx, agentID, userID, eventType, data)
	}); err != nil {
		return fmt.Errorf("emit %s: %w", eventType, err)
	}
	hub.wake(agentID)
	return nil
}

const eventColumns = `id, type, created_at, data`

func collect(rows pgx.Rows, err error) ([]Event, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Event{}
	for rows.Next() {
		var (
			e    Event
			data []byte
		)
		if err := rows.Scan(&e.Seq, &e.Type, &e.Time, &data); err != nil {
			return nil, err
		}
		e.Data = data
		out = append(out, e)
	}
	return out, rows.Err()
}

// PrunedThrough is the highest event id retention has removed, or 0.
func PrunedThrough(ctx context.Context, db *database.DB, agentID string) (int64, error) {
	var n int64
	err := db.QueryRow(ctx, `SELECT pruned_through FROM agent_event_state WHERE agent_id = $1`, agentID).Scan(&n)
	if database.IsNoRows(err) {
		return 0, nil
	}
	return n, err
}

// List is the catch-up read (§11.7): events after the id `after` ("" = from the
// oldest kept), oldest first. types empty means every type.
func List(ctx context.Context, db *database.DB, agentID, after string, types []string, limit int) ([]Event, error) {
	var seq int64
	if after != "" {
		var err error
		if seq, err = ParseID(after); err != nil {
			return nil, err
		}
	}
	events, err := collect(db.Query(ctx, `
		SELECT `+eventColumns+` FROM agent_events
		 WHERE agent_id = $1 AND id > $2 AND (cardinality($3::text[]) = 0 OR type = ANY($3))
		 ORDER BY id LIMIT $4`, agentID, seq, nonNil(types), limit))
	if err != nil {
		return nil, err
	}
	// Read the watermark after the events: a prune in between is then reported.
	pruned, err := PrunedThrough(ctx, db, agentID)
	if err != nil {
		return nil, err
	}
	if after != "" && seq < pruned {
		return nil, ErrCursorExpired
	}
	return events, nil
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// Ack records that the agent stored an event (§11.5). Repeating it succeeds.
// The id of a stream.gap event (the pruned watermark) is accepted too.
func Ack(ctx context.Context, db *database.DB, agentID, id string) error {
	seq, err := ParseID(id)
	if err != nil {
		return ErrNotFound
	}
	tag, err := db.Exec(ctx, `
		UPDATE agent_events SET acked_at = COALESCE(acked_at, now()), awaiting = false
		 WHERE agent_id = $1 AND id = $2`, agentID, seq)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		pruned, err := PrunedThrough(ctx, db, agentID)
		if err != nil {
			return err
		}
		if seq == 0 || seq != pruned {
			return ErrNotFound
		}
	}
	_, err = db.Exec(ctx, `
		INSERT INTO agent_event_state (agent_id, last_seen) VALUES ($1, now())
		ON CONFLICT (agent_id) DO UPDATE SET missed_acks = 0, offline = false, last_seen = now()`, agentID)
	return err
}

// Seen records that the agent contacted the event API.
func Seen(ctx context.Context, db *database.DB, agentID string) error {
	_, err := db.Exec(ctx, `
		INSERT INTO agent_event_state (agent_id, last_seen) VALUES ($1, now())
		ON CONFLICT (agent_id) DO UPDATE SET last_seen = now()`, agentID)
	return err
}

// Presence reports whether the agent is online: it has an open stream here and
// has not missed missed_acks_limit acks in a row (§11.5.3). lastSeen is nil for
// an agent that never connected.
func Presence(ctx context.Context, db *database.DB, agentID string) (online bool, lastSeen *time.Time, missedAcks int, err error) {
	var offline bool
	err = db.QueryRow(ctx, `SELECT offline, last_seen, missed_acks FROM agent_event_state WHERE agent_id = $1`, agentID).
		Scan(&offline, &lastSeen, &missedAcks)
	if database.IsNoRows(err) {
		err = nil
	}
	if err != nil {
		return false, nil, 0, err
	}
	return !offline && OpenStreams(agentID) > 0, lastSeen, missedAcks, nil
}
