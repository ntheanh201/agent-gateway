-- The trace list also finds traces made only of agent spans, by start time.
CREATE INDEX agent_spans_started_idx ON public.agent_spans (started_at);
