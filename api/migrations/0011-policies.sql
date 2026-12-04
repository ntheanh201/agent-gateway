-- Agent Gateway: CEL access policies and what they decided on each call.

CREATE TABLE public.policies (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name text NOT NULL UNIQUE,
    description text,
    scope text NOT NULL CHECK (scope IN ('global', 'agent', 'profile', 'server')),
    scope_id uuid, -- agent, profile or MCP server; NULL for global
    applies_to text NOT NULL DEFAULT 'all' CHECK (applies_to IN ('tool', 'a2a', 'all')),
    condition text NOT NULL, -- CEL, boolean
    effect text NOT NULL CHECK (effect IN ('allow', 'deny', 'require_approval')),
    mode text NOT NULL DEFAULT 'enforce' CHECK (mode IN ('enforce', 'audit')),
    priority int NOT NULL DEFAULT 0, -- higher is named first among equal effects
    enabled boolean NOT NULL DEFAULT true,
    managed boolean NOT NULL DEFAULT false, -- written by a registry manager: owners may not change it
    created_by uuid,
    updated_by uuid,
    created_at timestamptz DEFAULT now(),
    updated_at timestamptz DEFAULT now(),
    CHECK ((scope = 'global') = (scope_id IS NULL))
);

-- No foreign keys on events: they outlive a deleted policy.
ALTER TABLE public.gateway_events
    ADD COLUMN policy_id uuid,
    ADD COLUMN policy_name text,
    ADD COLUMN policy_effect text,
    ADD COLUMN policy_audit jsonb, -- would-be hits of log-only policies
    ADD COLUMN policy_matched jsonb; -- every enforced policy that matched

ALTER TABLE public.a2a_calls
    ADD COLUMN policy_id uuid,
    ADD COLUMN policy_name text,
    ADD COLUMN policy_effect text,
    ADD COLUMN policy_audit jsonb,
    ADD COLUMN policy_matched jsonb;

CREATE INDEX gateway_events_policy_idx ON public.gateway_events (policy_id, id DESC) WHERE policy_id IS NOT NULL;
CREATE INDEX gateway_events_policy_audit_idx ON public.gateway_events USING gin (policy_audit jsonb_path_ops);
CREATE INDEX gateway_events_policy_matched_idx ON public.gateway_events USING gin (policy_matched jsonb_path_ops);
CREATE INDEX a2a_calls_policy_audit_idx ON public.a2a_calls USING gin (policy_audit jsonb_path_ops);
CREATE INDEX a2a_calls_policy_matched_idx ON public.a2a_calls USING gin (policy_matched jsonb_path_ops);
