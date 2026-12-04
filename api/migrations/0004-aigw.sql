-- Agent Gateway: LLM access for agents through the AI Gateway (AIGW).

ALTER TABLE public.agents
    ADD COLUMN llm_enabled boolean NOT NULL DEFAULT false,
    ADD COLUMN llm_models jsonb NOT NULL DEFAULT '[]', -- [] = no model (LLM access needs at least one)
    ADD COLUMN llm_budget_usd numeric(12,4),           -- null = no budget cap
    ADD COLUMN llm_budget_duration text NOT NULL DEFAULT '30d',
    ADD COLUMN llm_rpm int,                            -- null = AIGW default
    ADD COLUMN llm_tpm int;                            -- null = AIGW default

-- AI Gateways declared by admins; each agent with LLM access picks one.
CREATE TABLE public.aigw_connections (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name text NOT NULL UNIQUE,
    provider text NOT NULL DEFAULT 'litellm',
    base_url text NOT NULL,              -- admin API
    public_base_url text,                -- what agents call; null = base_url
    master_key_enc text NOT NULL,        -- Iron-sealed with IRON_SECRET, like model provider secrets
    default_team text,
    introspect_token_hash text,          -- sha256; the token is shown once
    enabled boolean NOT NULL DEFAULT true,
    source text NOT NULL DEFAULT 'ui' CHECK (source IN ('ui', 'env')),
    created_by uuid,
    created_at timestamptz DEFAULT now(),
    updated_at timestamptz DEFAULT now()
);

ALTER TABLE public.agents ADD COLUMN llm_connection_id uuid REFERENCES public.aigw_connections(id);

CREATE TABLE public.agent_llm_keys (
    agent_id uuid PRIMARY KEY REFERENCES public.agents(id) ON DELETE CASCADE,
    connection_id uuid NOT NULL REFERENCES public.aigw_connections(id),
    provider text NOT NULL,
    external_id text NOT NULL, -- AIGW key id (LiteLLM: the hashed token)
    key_prefix text NOT NULL,
    state text NOT NULL CHECK (state IN ('active', 'blocked', 'deleted', 'error')),
    last_error text,
    spend_usd numeric(14,6) NOT NULL DEFAULT 0,
    budget_reset_at timestamptz,
    synced_at timestamptz,
    created_at timestamptz DEFAULT now(),
    updated_at timestamptz DEFAULT now(),
    -- What the reconciler last applied successfully; a difference between this
    -- and AIGW while the desired state is unchanged is drift.
    applied_blocked boolean NOT NULL DEFAULT false,
    applied_spec text NOT NULL DEFAULT ''
);

-- Keys that no longer belong to a row above: rotated out (already deleted in
-- AIGW, kept a while to collect late spend logs), or left behind by a deleted
-- agent or a change of connection (still to be deleted in AIGW).
CREATE TABLE public.llm_retired_keys (
    external_id text PRIMARY KEY,
    connection_id uuid NOT NULL REFERENCES public.aigw_connections(id),
    agent_id uuid NOT NULL,
    owner_id uuid,
    deleted_at timestamptz, -- null = still to be deleted in AIGW
    retired_at timestamptz NOT NULL DEFAULT now()
);

-- Runs before the cascade removes agent_llm_keys, whatever deleted the agent.
CREATE FUNCTION public.retire_agent_llm_key() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO public.llm_retired_keys (external_id, connection_id, agent_id, owner_id)
    SELECT k.external_id, k.connection_id, k.agent_id, OLD.owner_id FROM public.agent_llm_keys k
     WHERE k.agent_id = OLD.id AND k.state <> 'deleted'
    ON CONFLICT (external_id) DO NOTHING;
    RETURN OLD;
END
$$;

CREATE TRIGGER agents_retire_llm_key BEFORE DELETE ON public.agents
    FOR EACH ROW EXECUTE FUNCTION public.retire_agent_llm_key();

CREATE TABLE public.llm_calls (
    request_id text PRIMARY KEY, -- pulled from AIGW spend logs, deduped here
    agent_id uuid NOT NULL,      -- no foreign key: usage outlives the agent
    model text,
    status text,                 -- 'success' | 'failure'
    prompt_tokens int NOT NULL DEFAULT 0,
    completion_tokens int NOT NULL DEFAULT 0,
    spend_usd numeric(14,6) NOT NULL DEFAULT 0,
    started_at timestamptz NOT NULL,
    duration_ms int
);

CREATE INDEX llm_calls_agent_idx ON public.llm_calls (agent_id, started_at DESC);
CREATE INDEX llm_calls_started_idx ON public.llm_calls (started_at DESC);
