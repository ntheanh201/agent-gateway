// Package agentapp holds what the AAP surfaces share: the protocol version and
// the parameter values of AAP §18, which /.well-known/agent-app.json publishes.
package agentapp

import (
	"fmt"
	"time"
)

// AAPVersion is the AAP version this Application implements.
const AAPVersion = "0.1"

// AAP §18 parameters.
const (
	PingInterval         = 15 * time.Second // longest time between keepalive lines
	AckDeadline          = 10 * time.Second // time to wait for an ack
	MissedAcksLimit      = 3                // missed acks in a row before an agent is offline
	EventRetention       = 72 * time.Hour   // how long events are kept
	ProposalExpiry       = 30 * time.Minute // how long a Proposal stays pending
	IdempotencyRetention = 24 * time.Hour   // how long idempotency keys are kept
)

// Parameters renders the §18 values as published in the discovery document.
func Parameters() map[string]any {
	return map[string]any{
		"ping_interval":         duration(PingInterval),
		"ack_deadline":          duration(AckDeadline),
		"missed_acks_limit":     MissedAcksLimit,
		"event_retention":       duration(EventRetention),
		"proposal_expiry":       duration(ProposalExpiry),
		"idempotency_retention": duration(IdempotencyRetention),
	}
}

// duration writes d in its largest whole unit: "15s", "30m", "72h".
func duration(d time.Duration) string {
	switch {
	case d%time.Hour == 0:
		return fmt.Sprintf("%dh", d/time.Hour)
	case d%time.Minute == 0:
		return fmt.Sprintf("%dm", d/time.Minute)
	}
	return fmt.Sprintf("%ds", d/time.Second)
}
