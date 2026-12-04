package agentevents

import (
	"context"
	"slices"
	"strings"
	"sync"

	"mcp-relay/api/internal/database"
)

// connBuffer bounds the events handed to a connection but not yet written.
const connBuffer = 64

// Conn is one open stream.
type Conn struct {
	AgentID string
	KeyID   string

	id    int64
	types []string // subscribed types; empty = all
	out   chan Event
	done  chan struct{}
	once  sync.Once
	wake  chan struct{} // the agent's dispatcher
}

// Events delivers what the dispatcher assigned to this connection.
func (c *Conn) Events() <-chan Event { return c.out }

// Done is closed when the stream must end.
func (c *Conn) Done() <-chan struct{} { return c.done }

// Wake asks the dispatcher to look again, e.g. after the buffer drained.
func (c *Conn) Wake() { signal(c.wake) }

func (c *Conn) end() { c.once.Do(func() { close(c.done) }) }

func (c *Conn) ended() bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}

func (c *Conn) wants(eventType string) bool {
	return len(c.types) == 0 || slices.Contains(c.types, eventType)
}

func signal(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

// agentStreams is the open streams of one agent. mu serialises delivery, so each
// event goes to one connection at a time (§11.6.1).
type agentStreams struct {
	mu    sync.Mutex
	conns []*Conn // guarded by registry.mu
	next  int     // round robin, guarded by mu
	wake  chan struct{}
	stop  chan struct{}
}

type registry struct {
	mu     sync.Mutex
	agents map[string]*agentStreams
	lastID int64
}

// hub holds the streams of this process. Delivery is per process: run one
// replica, or pin an agent's connections to one.
var hub = &registry{agents: map[string]*agentStreams{}}

func key(agentID string) string { return strings.ToLower(agentID) }

func (r *registry) get(agentID string) *agentStreams {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.agents[key(agentID)]
}

func (r *registry) conns(s *agentStreams) []*Conn {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(s.conns)
}

func (r *registry) wake(agentID string) {
	if s := r.get(agentID); s != nil {
		signal(s.wake)
	}
}

// OpenStreams counts the open streams of an agent.
func OpenStreams(agentID string) int {
	hub.mu.Lock()
	defer hub.mu.Unlock()
	if s := hub.agents[key(agentID)]; s != nil {
		return len(s.conns)
	}
	return 0
}

// CloseAgent ends every open stream of an agent (disabled, suspended or
// revoked, §6.6).
func CloseAgent(agentID string) {
	hub.mu.Lock()
	defer hub.mu.Unlock()
	if s := hub.agents[key(agentID)]; s != nil {
		for _, c := range s.conns {
			c.end()
		}
	}
}

// Subscribe opens a stream. With resume set, backlog is every kept event after
// lastEventID (§11.4.3), to be written before anything from Events(); when some
// of those were already removed, backlog starts with a stream.gap event for
// gapUser. The caller must call Unsubscribe.
func (s *Service) Subscribe(ctx context.Context, agentID, keyID, gapUser string, types []string, resume bool, lastEventID string) (*Conn, []Event, error) {
	r := hub
	r.mu.Lock()
	streams := r.agents[key(agentID)]
	if streams == nil {
		streams = &agentStreams{wake: make(chan struct{}, 1), stop: make(chan struct{})}
		r.agents[key(agentID)] = streams
	}
	r.lastID++
	c := &Conn{
		AgentID: key(agentID), KeyID: keyID, id: r.lastID, types: types,
		out: make(chan Event, connBuffer), done: make(chan struct{}), wake: streams.wake,
	}
	r.mu.Unlock()

	// Hold the delivery lock until the backlog is read and the connection is
	// registered, so nothing is skipped or delivered twice in between.
	streams.mu.Lock()
	defer streams.mu.Unlock()
	var backlog []Event
	var err error
	if resume {
		backlog, err = s.backlog(ctx, c, gapUser, lastEventID)
	}
	if err == nil {
		err = Seen(ctx, s.DB, agentID)
	}

	r.mu.Lock()
	// The entry may have been dropped while we waited for it.
	if cur := r.agents[key(agentID)]; cur != streams {
		if cur == nil {
			r.agents[key(agentID)] = streams
			streams.stop = make(chan struct{})
		} else {
			r.mu.Unlock()
			if err != nil {
				return nil, nil, err
			}
			return s.Subscribe(ctx, agentID, keyID, gapUser, types, resume, lastEventID)
		}
	}
	if err != nil {
		if len(streams.conns) == 0 {
			delete(r.agents, key(agentID))
		}
		r.mu.Unlock()
		return nil, nil, err
	}
	streams.conns = append(streams.conns, c)
	if len(streams.conns) == 1 {
		go s.run(key(agentID), streams, streams.stop)
	}
	r.mu.Unlock()
	signal(streams.wake)
	return c, backlog, nil
}

func (s *Service) backlog(ctx context.Context, c *Conn, gapUser, lastEventID string) ([]Event, error) {
	// An id this log never produced cannot be resumed from either.
	seq, parseErr := ParseID(lastEventID)
	events, err := collect(s.DB.Query(ctx, `
		SELECT `+eventColumns+` FROM agent_events
		 WHERE agent_id = $1 AND id > $2 AND (cardinality($3::text[]) = 0 OR type = ANY($3))
		 ORDER BY id`, c.AgentID, seq, nonNil(c.types)))
	if err != nil {
		return nil, err
	}
	pruned, err := PrunedThrough(ctx, s.DB, c.AgentID)
	if err != nil {
		return nil, err
	}
	if err := markSent(ctx, s.DB, c, events); err != nil {
		return nil, err
	}
	if parseErr != nil || seq < pruned {
		data, err := encodeData(gapUser, map[string]any{"last_event_id": lastEventID})
		if err != nil {
			return nil, err
		}
		// The gap takes the watermark as its id: above the old cursor, below
		// everything still kept.
		gap := Event{Seq: pruned, Type: StreamGap, Time: s.now(), Data: []byte(data)}
		events = append([]Event{gap}, events...)
	}
	return events, nil
}

// markSent starts the ack deadline of unacknowledged events given to c.
func markSent(ctx context.Context, db *database.DB, c *Conn, events []Event) error {
	if len(events) == 0 {
		return nil
	}
	ids := make([]int64, len(events))
	for i, e := range events {
		ids[i] = e.Seq
	}
	_, err := db.Exec(ctx, `
		UPDATE agent_events SET sent_at = now(), awaiting = true, conn_id = $2
		 WHERE id = ANY($1) AND acked_at IS NULL`, ids, c.id)
	return err
}

// Unsubscribe removes a stream. Events assigned to it but never written become
// deliverable again at once.
func (s *Service) Unsubscribe(c *Conn) {
	c.end()
	r := hub
	r.mu.Lock()
	streams := r.agents[c.AgentID]
	r.mu.Unlock()
	if streams == nil {
		return
	}
	streams.mu.Lock()
	defer streams.mu.Unlock()
	r.mu.Lock()
	streams.conns = slices.DeleteFunc(streams.conns, func(x *Conn) bool { return x == c })
	if len(streams.conns) == 0 && r.agents[c.AgentID] == streams {
		delete(r.agents, c.AgentID)
		close(streams.stop)
	}
	r.mu.Unlock()
	var unwritten []Event
	for len(c.out) > 0 {
		unwritten = append(unwritten, <-c.out)
	}
	s.Release(c, unwritten)
	signal(streams.wake)
}

// Release returns events that could not be written to the queue.
func (s *Service) Release(c *Conn, events []Event) {
	if len(events) == 0 {
		return
	}
	ids := make([]int64, len(events))
	for i, e := range events {
		ids[i] = e.Seq
	}
	ctx, cancel := context.WithTimeout(context.Background(), dbTimeout)
	defer cancel()
	if _, err := s.DB.Exec(ctx, `
		UPDATE agent_events SET awaiting = false, sent_at = NULL
		 WHERE id = ANY($1) AND conn_id = $2 AND acked_at IS NULL`, ids, c.id); err != nil {
		s.warn("failed to release agent events", "agent_id", c.AgentID, "error", err)
	}
}

// dispatch hands every due event (unacknowledged and not within an ack
// deadline) to one connection that subscribed to its type. A resend prefers a
// connection other than the previous one.
func (s *Service) dispatch(ctx context.Context, agentID string, streams *agentStreams) error {
	streams.mu.Lock()
	defer streams.mu.Unlock()
	conns := hub.conns(streams)
	var types []string
	all := false
	free := 0
	for _, c := range conns {
		free += cap(c.out) - len(c.out)
		all = all || len(c.types) == 0
		types = append(types, c.types...)
	}
	if free == 0 {
		return nil
	}
	if all {
		types = nil
	}
	rows, err := s.DB.Query(ctx, `
		SELECT `+eventColumns+`, COALESCE(conn_id, 0) FROM agent_events
		 WHERE agent_id = $1 AND acked_at IS NULL AND NOT awaiting
		   AND (cardinality($2::text[]) = 0 OR type = ANY($2))
		 ORDER BY id LIMIT $3`, agentID, nonNil(types), free)
	if err != nil {
		return err
	}
	type due struct {
		Event
		last int64
	}
	var pending []due
	for rows.Next() {
		var (
			d    due
			data []byte
		)
		if err := rows.Scan(&d.Seq, &d.Type, &d.Time, &data, &d.last); err != nil {
			rows.Close()
			return err
		}
		d.Data = data
		pending = append(pending, d)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, d := range pending {
		var pick *Conn
		for i := range conns {
			c := conns[(streams.next+i)%len(conns)]
			if c.ended() || !c.wants(d.Type) || len(c.out) == cap(c.out) {
				continue
			}
			if pick == nil || pick.id == d.last {
				pick = c
			}
			if pick.id != d.last {
				break
			}
		}
		if pick == nil {
			continue
		}
		// Mark before handing over, so an immediate ack cannot be overwritten.
		if err := markSent(ctx, s.DB, pick, []Event{d.Event}); err != nil {
			return err
		}
		pick.out <- d.Event // room checked; only dispatch sends, under mu
		streams.next = (slices.Index(conns, pick) + 1) % len(conns)
	}
	return nil
}
