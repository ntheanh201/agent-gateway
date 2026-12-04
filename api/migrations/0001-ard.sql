-- Agent Resource Discovery (ARD): searchable metadata for the public registry.

ALTER TABLE public.mcp_servers
    ADD COLUMN representative_queries jsonb NOT NULL DEFAULT '[]'::jsonb,
    ADD COLUMN capabilities jsonb NOT NULL DEFAULT '[]'::jsonb;
