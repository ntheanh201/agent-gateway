-- Agent Gateway: the per-agent event log behind the AAP event stream (§11).

CREATE TABLE public.agent_events (
    id bigserial PRIMARY KEY,
    agent_id uuid NOT NULL REFERENCES public.agents(id) ON DELETE CASCADE,
    type text NOT NULL,
    data jsonb NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    sent_at timestamptz,              -- last delivery on a stream
    awaiting boolean NOT NULL DEFAULT false, -- delivered, ack_deadline not yet passed
    conn_id bigint,                   -- connection of the last delivery
    acked_at timestamptz
);

CREATE INDEX agent_events_agent_idx ON public.agent_events (agent_id, id);
CREATE INDEX agent_events_unacked_idx ON public.agent_events (agent_id, id) WHERE acked_at IS NULL;
CREATE INDEX agent_events_awaiting_idx ON public.agent_events (sent_at) WHERE awaiting;
CREATE INDEX agent_events_created_idx ON public.agent_events (created_at);

CREATE TABLE public.agent_event_state (
    agent_id uuid PRIMARY KEY REFERENCES public.agents(id) ON DELETE CASCADE,
    pruned_through bigint NOT NULL DEFAULT 0, -- highest event id removed by retention
    missed_acks int NOT NULL DEFAULT 0,       -- unacknowledged deliveries in a row
    offline boolean NOT NULL DEFAULT false,
    last_seen timestamptz
);

-- Proposals whose expiry was already announced.
CREATE TABLE public.agent_event_expired_proposals (
    proposal_id uuid PRIMARY KEY REFERENCES public.proposals(id) ON DELETE CASCADE,
    emitted_at timestamptz NOT NULL DEFAULT now()
);

-- Proposals that expired before the stream existed are not announced.
INSERT INTO public.agent_event_expired_proposals (proposal_id)
    SELECT id FROM public.proposals WHERE state = 'expired';
