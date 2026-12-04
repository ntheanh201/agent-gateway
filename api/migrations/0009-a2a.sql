-- Agent Gateway: external agents declared by their teams, and agent-to-agent
-- calls through the gateway (A2A).

ALTER TABLE public.agents
    ADD COLUMN kind text NOT NULL DEFAULT 'hosted' CHECK (kind IN ('hosted', 'external')),
    ADD COLUMN team text,
    ADD COLUMN framework text,
    ADD COLUMN endpoint_url text,
    ADD COLUMN card_url text,
    ADD COLUMN agent_card jsonb,          -- last fetched, as served by the agent
    ADD COLUMN card_fetched_at timestamptz,
    ADD COLUMN card_error text,
    ADD COLUMN prompt_summary text,       -- owner-written description of the system prompt
    ADD COLUMN declared jsonb NOT NULL DEFAULT '{}', -- {llm: [...], mcp: [...], notes}
    ADD COLUMN upstream_auth_enc text,    -- sealed bearer token the gateway sends to the agent
    ADD COLUMN a2a_callers text NOT NULL DEFAULT 'allowlist' CHECK (a2a_callers IN ('allowlist', 'registered'));

-- An external agent may have no profile; a hosted one always has one.
ALTER TABLE public.agents ALTER COLUMN profile_id DROP NOT NULL;
ALTER TABLE public.agents ADD CONSTRAINT agents_hosted_profile CHECK (kind = 'external' OR profile_id IS NOT NULL);

-- Deleting a profile still deletes its hosted agents (the existing cascade), but
-- an external agent is a declaration of something that runs elsewhere: it stays
-- and only loses the profile.
CREATE FUNCTION public.agents_keep_external() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    UPDATE public.agents SET profile_id = NULL, updated_at = now() WHERE profile_id = OLD.id AND kind = 'external';
    RETURN OLD;
END $$;
CREATE TRIGGER profiles_keep_external_agents BEFORE DELETE ON public.profiles
    FOR EACH ROW EXECUTE FUNCTION public.agents_keep_external();

CREATE TABLE public.a2a_allow (
    target_agent_id uuid NOT NULL REFERENCES public.agents(id) ON DELETE CASCADE,
    caller_agent_id uuid NOT NULL REFERENCES public.agents(id) ON DELETE CASCADE,
    created_by uuid,
    created_at timestamptz DEFAULT now(),
    PRIMARY KEY (target_agent_id, caller_agent_id)
);

-- No foreign keys: calls outlive a deleted agent.
CREATE TABLE public.a2a_calls (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    trace_id text,
    span_id text,
    parent_span_id text,
    caller_agent_id uuid,
    target_agent_id uuid,
    method text NOT NULL DEFAULT '',
    a2a_task_id text,
    context_id text,
    decision text NOT NULL CHECK (decision IN ('allowed', 'blocked', 'rate_limited', 'error')),
    reason text,
    status_code int,                      -- HTTP status of the target's answer
    task_state text,
    latency_ms int,
    findings jsonb NOT NULL DEFAULT '[]',
    started_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX a2a_calls_started_idx ON public.a2a_calls (started_at DESC);
CREATE INDEX a2a_calls_caller_idx ON public.a2a_calls (caller_agent_id, started_at DESC);
CREATE INDEX a2a_calls_target_idx ON public.a2a_calls (target_agent_id, started_at DESC);
CREATE INDEX a2a_calls_trace_idx ON public.a2a_calls (trace_id);
CREATE INDEX a2a_calls_task_idx ON public.a2a_calls (target_agent_id, a2a_task_id) WHERE a2a_task_id IS NOT NULL;
