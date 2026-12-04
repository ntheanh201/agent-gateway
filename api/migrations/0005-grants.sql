-- Agent Gateway: AAP Grants (§7), acting users on Proposals and chat identity
-- links (§7.7).

-- 'owner': the agent acts only for its owner, on its own profile.
-- 'users': the agent acts for any user who granted it, on that user's profile.
ALTER TABLE public.agents ADD COLUMN audience text NOT NULL DEFAULT 'owner'
    CHECK (audience IN ('owner', 'users'));

CREATE TABLE public.grants (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    agent_id uuid NOT NULL REFERENCES public.agents(id) ON DELETE CASCADE,
    user_id uuid NOT NULL REFERENCES public.users(id) ON DELETE CASCADE,
    profile_id uuid NOT NULL REFERENCES public.profiles(id) ON DELETE CASCADE,
    max_risk text NOT NULL CHECK (max_risk IN ('read', 'write', 'destructive')),
    allowed_tools jsonb NOT NULL DEFAULT '[]', -- [] = every tool the agent may use
    expires_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    last_used_at timestamptz,
    revoked_at timestamptz,
    ended_reason text CHECK (ended_reason IN ('revoked', 'expired', 'agent_revoked', 'audience_changed'))
);

-- One live grant per agent and user. Expired grants are ended (revoked_at set)
-- by the sweep, or when the user grants again.
CREATE UNIQUE INDEX grants_live_idx ON public.grants (agent_id, user_id) WHERE revoked_at IS NULL;
CREATE INDEX grants_user_idx ON public.grants (user_id, created_at DESC);

CREATE TABLE public.user_links (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id uuid NOT NULL REFERENCES public.users(id) ON DELETE CASCADE,
    system text NOT NULL,
    external_id text NOT NULL,
    linked_by_agent_id uuid NOT NULL, -- the agent that redeemed the code; only that agent may use the link
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (system, external_id, linked_by_agent_id)
);

CREATE INDEX user_links_user_idx ON public.user_links (user_id);

CREATE TABLE public.link_codes (
    code_hash text PRIMARY KEY,
    user_id uuid NOT NULL REFERENCES public.users(id) ON DELETE CASCADE,
    expires_at timestamptz NOT NULL,
    used_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now()
);

-- Who the proposal acts for, the grant it was created under (agents with
-- audience 'users'). No foreign keys: proposals outlive users and grants.
ALTER TABLE public.proposals ADD COLUMN acting_user_id uuid;
ALTER TABLE public.proposals ADD COLUMN grant_id uuid;
UPDATE public.proposals SET acting_user_id = user_id;
