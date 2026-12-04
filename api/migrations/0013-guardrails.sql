-- Agent Gateway: guardrail providers (external guardrails) and the
-- tool_result_injection gateway setting.

CREATE TABLE public.guardrail_providers (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name text NOT NULL UNIQUE,
    kind text NOT NULL CHECK (kind IN ('webhook', 'openai_moderation')),
    url text NOT NULL,
    auth_enc text,                        -- sealed auth: "Bearer <token>" or "Header: value"
    phases text[] NOT NULL DEFAULT '{}',
    action text NOT NULL DEFAULT 'flag' CHECK (action IN ('block', 'redact', 'flag')),
    timeout_ms int NOT NULL DEFAULT 3000,
    fail_mode text NOT NULL DEFAULT 'open' CHECK (fail_mode IN ('open', 'closed')),
    enabled bool NOT NULL DEFAULT true,
    "order" int NOT NULL DEFAULT 0,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX guardrail_providers_phases_idx ON public.guardrail_providers USING gin (phases);
