-- Agent Gateway: REST APIs described by OpenAPI 3.0/3.1 become MCP tools served
-- by the gateway itself, and every upstream tool is pinned by the hash of its
-- name, description and input schema so a changed tool needs re-approval.

ALTER TABLE public.mcp_servers
    ADD COLUMN kind text NOT NULL DEFAULT 'mcp' CHECK (kind IN ('mcp', 'openapi')),
    ADD COLUMN openapi_spec jsonb,      -- the parsed-as-served document (JSON only)
    ADD COLUMN openapi_spec_url text,   -- where a URL-sourced spec is refreshed from
    ADD COLUMN base_url text;           -- server the operations are called on

COMMENT ON COLUMN public.mcp_servers.kind IS 'mcp = upstream MCP server; openapi = OpenAPI-backed, served in process.';
COMMENT ON COLUMN public.mcp_servers.openapi_spec IS 'The OpenAPI document as JSON. YAML is not accepted (no YAML parser dependency).';

CREATE TABLE public.tool_pins (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    server_id uuid NOT NULL REFERENCES public.mcp_servers(id) ON DELETE CASCADE,
    tool_name text NOT NULL,
    hash text NOT NULL,                 -- hash of what the upstream serves now
    approved_hash text NOT NULL,        -- hash an admin (or first sight) approved
    state text NOT NULL DEFAULT 'ok' CHECK (state IN ('ok', 'changed')),
    snapshot jsonb,                     -- current {name, description, input_schema}
    previous jsonb,                     -- the approved snapshot when it changed
    approved_by uuid REFERENCES public.users(id) ON DELETE SET NULL,
    approved_at timestamptz,
    first_seen_at timestamptz NOT NULL DEFAULT now(),
    changed_at timestamptz,
    rejected_by uuid REFERENCES public.users(id) ON DELETE SET NULL,
    rejected_at timestamptz,
    UNIQUE (server_id, tool_name)
);

CREATE INDEX tool_pins_changed_idx ON public.tool_pins (changed_at DESC) WHERE state = 'changed';
CREATE INDEX tool_pins_server_idx ON public.tool_pins (server_id);
