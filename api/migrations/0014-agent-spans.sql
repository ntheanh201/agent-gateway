-- Spans agents send about their own work (OTLP, POST /v1/traces). They join the
-- gateway's spans by W3C trace id. The service of a span is the agent whose key
-- sent it, whatever the payload claims.
CREATE TABLE public.agent_spans (
    id              bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    agent_id        uuid        NOT NULL REFERENCES public.agents(id) ON DELETE CASCADE,
    trace_id        text        NOT NULL,
    span_id         text        NOT NULL,
    parent_span_id  text,
    name            text        NOT NULL,
    kind            text        NOT NULL DEFAULT 'internal',
    service_name    text,       -- service.name as reported; informational
    scope_name      text,
    status          text        NOT NULL DEFAULT 'unset',
    status_message  text,
    started_at      timestamptz NOT NULL,
    ended_at        timestamptz NOT NULL,
    attributes      jsonb       NOT NULL DEFAULT '{}'::jsonb,
    findings        jsonb       NOT NULL DEFAULT '[]'::jsonb, -- guard findings in the span's text
    received_at     timestamptz NOT NULL DEFAULT now(),
    -- An exporter retries a batch it is unsure about.
    UNIQUE (agent_id, trace_id, span_id)
);

CREATE INDEX agent_spans_trace_idx ON public.agent_spans (trace_id);
CREATE INDEX agent_spans_received_idx ON public.agent_spans (received_at);
