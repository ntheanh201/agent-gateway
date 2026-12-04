-- Agent Gateway: first-class agents, their keys and the gateway-wide settings.

CREATE TABLE public.agents (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name text NOT NULL UNIQUE,
    description text,
    purpose text,
    owner_id uuid NOT NULL REFERENCES public.users(id),
    profile_id uuid NOT NULL REFERENCES public.profiles(id) ON DELETE CASCADE,
    status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'active', 'suspended', 'revoked')),
    max_risk text NOT NULL DEFAULT 'write' CHECK (max_risk IN ('read', 'write', 'destructive')),
    allowed_tools jsonb NOT NULL DEFAULT '[]', -- prefixed tool names as the agent sees them; [] = every tool of the profile
    rate_per_minute int NOT NULL DEFAULT 60,
    calls_per_day int NOT NULL DEFAULT 1000,
    proposals_per_day int NOT NULL DEFAULT 50,
    oauth_client_ids jsonb NOT NULL DEFAULT '[]',
    approved_by uuid,
    approved_at timestamptz,
    last_used_at timestamptz,
    created_at timestamptz DEFAULT now(),
    updated_at timestamptz DEFAULT now()
);

CREATE INDEX agents_owner_idx ON public.agents (owner_id);

CREATE TABLE public.agent_keys (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    agent_id uuid NOT NULL REFERENCES public.agents(id) ON DELETE CASCADE,
    prefix text NOT NULL,
    key_hash text NOT NULL,
    created_at timestamptz DEFAULT now(),
    expires_at timestamptz,
    revoked_at timestamptz
);

CREATE UNIQUE INDEX agent_keys_hash_idx ON public.agent_keys (key_hash);
CREATE INDEX agent_keys_agent_idx ON public.agent_keys (agent_id);

CREATE TABLE public.gateway_settings (
    key text PRIMARY KEY, -- 'kill_switch', 'require_registered_agents'
    value jsonb NOT NULL,
    updated_by uuid,
    updated_at timestamptz DEFAULT now()
);

-- No foreign keys: events and proposals outlive a deleted agent.
ALTER TABLE public.gateway_events ADD COLUMN agent_id uuid;
ALTER TABLE public.proposals ADD COLUMN agent_id uuid;

ALTER TABLE public.gateway_events DROP CONSTRAINT gateway_events_decision_check;
ALTER TABLE public.gateway_events ADD CONSTRAINT gateway_events_decision_check
    CHECK (decision IN ('allowed', 'proposal', 'blocked', 'error', 'executed', 'rate_limited'));

CREATE INDEX gateway_events_agent_idx ON public.gateway_events (agent_id, ts DESC);
CREATE INDEX proposals_agent_idx ON public.proposals (agent_id, created_at DESC);
