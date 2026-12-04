-- Agent Gateway: risk policy, proposals (human approval) and gateway events.

CREATE TABLE public.tool_policies (
    server_id uuid NOT NULL REFERENCES public.mcp_servers(id) ON DELETE CASCADE,
    tool_name text NOT NULL,
    risk text NOT NULL CHECK (risk IN ('read', 'write', 'destructive', 'blocked')),
    effect_template text,
    updated_by uuid,
    updated_at timestamptz DEFAULT now(),
    PRIMARY KEY (server_id, tool_name)
);

CREATE TABLE public.proposals (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    profile_id uuid NOT NULL,
    user_id uuid NOT NULL,
    server_id uuid,
    tool_name text NOT NULL, -- prefixed name as the agent called it
    upstream_tool text NOT NULL,
    arguments jsonb NOT NULL,
    risk text NOT NULL,
    effect text NOT NULL,
    effect_generic boolean NOT NULL DEFAULT false,
    reason text,
    state text NOT NULL CHECK (state IN ('pending', 'approved', 'rejected', 'expired', 'executed', 'failed')),
    dedupe_key text NOT NULL,
    result jsonb,
    error text,
    decided_by uuid,
    decided_at timestamptz,
    created_at timestamptz DEFAULT now(),
    expires_at timestamptz NOT NULL,
    executed_at timestamptz
);

CREATE UNIQUE INDEX proposals_pending_dedupe_idx ON public.proposals (dedupe_key) WHERE state = 'pending';
CREATE INDEX proposals_user_created_idx ON public.proposals (user_id, created_at DESC);

CREATE TABLE public.gateway_events (
    id bigserial PRIMARY KEY,
    ts timestamptz NOT NULL DEFAULT now(),
    profile_id uuid,
    user_id uuid,
    client text,
    tool_name text NOT NULL,
    server_id uuid,
    risk text NOT NULL,
    decision text NOT NULL CHECK (decision IN ('allowed', 'proposal', 'blocked', 'error', 'executed')),
    proposal_id uuid,
    latency_ms int,
    findings jsonb NOT NULL DEFAULT '[]',
    args_preview jsonb,
    result_preview text
);

CREATE INDEX gateway_events_ts_idx ON public.gateway_events (ts DESC);
CREATE INDEX gateway_events_user_idx ON public.gateway_events (user_id, id DESC);
CREATE INDEX gateway_events_profile_idx ON public.gateway_events (profile_id, id DESC);
