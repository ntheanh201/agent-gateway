-- Agent Gateway: W3C trace context on tool calls, proposals and LLM calls.

ALTER TABLE public.gateway_events
    ADD COLUMN trace_id text,
    ADD COLUMN span_id text,
    ADD COLUMN parent_span_id text;

-- span_id is the proposal's own span, a child of the call that created it.
-- Approval (or rejection) and execution are children of it.
ALTER TABLE public.proposals
    ADD COLUMN trace_id text,
    ADD COLUMN span_id text,
    ADD COLUMN parent_span_id text,
    ADD COLUMN decision_span_id text;

-- LLM calls are pulled from the AIGW; trace_id is the one the agent sent to it.
ALTER TABLE public.llm_calls
    ADD COLUMN trace_id text,
    ADD COLUMN span_id text,
    ADD COLUMN parent_span_id text;

CREATE INDEX gateway_events_trace_idx ON public.gateway_events (trace_id) WHERE trace_id IS NOT NULL;
CREATE INDEX proposals_trace_idx ON public.proposals (trace_id) WHERE trace_id IS NOT NULL;
CREATE INDEX proposals_created_idx ON public.proposals (created_at DESC) WHERE trace_id IS NOT NULL;
CREATE INDEX llm_calls_trace_idx ON public.llm_calls (trace_id) WHERE trace_id IS NOT NULL;
