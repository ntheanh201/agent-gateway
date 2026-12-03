-- MCP Relay database schema.

CREATE TYPE public.profile_server_status AS ENUM (
    'draft',
    'installed',
    'active'
);

CREATE TYPE public.run_status AS ENUM (
    'pending',
    'running',
    'completed',
    'failed',
    'stopped',
    'input_wait'
);

CREATE DOMAIN public.username AS text
	CONSTRAINT username_check CHECK ((VALUE ~* '^[a-zA-Z]{1}[A-Za-z0-9_-]+$'::text));

CREATE FUNCTION public.update_modified_at() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
  NEW.modified_at = NOW();
  RETURN NEW;
END;
$$;

SET default_tablespace = '';

SET default_table_access_method = heap;

CREATE TABLE public.api_keys (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    user_id uuid NOT NULL,
    name text NOT NULL,
    key_hash text NOT NULL,
    scopes jsonb DEFAULT '[]'::jsonb NOT NULL,
    last_used_at timestamp with time zone,
    expires_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now(),
    modified_at timestamp with time zone DEFAULT now()
);

CREATE TABLE public.audit_logs (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    event character varying(100) NOT NULL,
    user_id uuid NOT NULL,
    "timestamp" timestamp with time zone DEFAULT now() NOT NULL,
    details jsonb DEFAULT '{}'::jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now()
);

COMMENT ON TABLE public.audit_logs IS 'Audit trail for user and admin activity.';

COMMENT ON COLUMN public.audit_logs.event IS 'Event name.';

COMMENT ON COLUMN public.audit_logs.user_id IS 'Acting user.';

COMMENT ON COLUMN public.audit_logs.details IS 'Event context.';

CREATE TABLE public.capabilities (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    name character varying(100) NOT NULL,
    description text,
    is_sensitive boolean DEFAULT false NOT NULL,
    created_at timestamp with time zone DEFAULT now()
);

COMMENT ON TABLE public.capabilities IS 'Assignable permissions.';

CREATE TABLE public.mcp_message_queue (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    session_id text NOT NULL,
    data jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now()
);

CREATE TABLE public.mcp_oauth_tokens (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    server_id uuid NOT NULL,
    user_id uuid NOT NULL,
    created_at timestamp with time zone DEFAULT now(),
    modified_at timestamp with time zone DEFAULT now(),
    encrypted_token text NOT NULL,
    client_id text,
    encrypted_client_secret text
);

CREATE TABLE public.mcp_server_reviews (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    server_id uuid NOT NULL,
    reviewer_id uuid,
    old_status text NOT NULL,
    new_status text NOT NULL,
    reason text,
    created_at timestamp with time zone DEFAULT now(),
    config_snapshot jsonb,
    CONSTRAINT mcp_server_reviews_new_status_check CHECK ((new_status = ANY (ARRAY['submitted'::text, 'approved'::text, 'rejected'::text])))
);

CREATE TABLE public.mcp_servers (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    name text NOT NULL,
    description text,
    endpoint text NOT NULL,
    transport text NOT NULL,
    auth_type text NOT NULL,
    auth_config jsonb DEFAULT '{}'::jsonb NOT NULL,
    headers jsonb DEFAULT '{}'::jsonb NOT NULL,
    logo_key text,
    status text DEFAULT 'pending'::text NOT NULL,
    submitter_id uuid NOT NULL,
    created_at timestamp with time zone DEFAULT now(),
    modified_at timestamp with time zone DEFAULT now(),
    tools_metadata jsonb DEFAULT '{}'::jsonb,
    allowed_tools jsonb DEFAULT '[]'::jsonb,
    CONSTRAINT mcp_servers_auth_type_check CHECK ((auth_type = ANY (ARRAY['none'::text, 'oauth'::text, 'apikey'::text]))),
    CONSTRAINT mcp_servers_status_check CHECK ((status = ANY (ARRAY['pending'::text, 'published'::text, 'rejected'::text, 'draft'::text]))),
    CONSTRAINT mcp_servers_transport_check CHECK ((transport = 'http'::text))
);

COMMENT ON COLUMN public.mcp_servers.allowed_tools IS 'Allowed tools with metadata.';

CREATE TABLE public.model_providers (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    name character varying(255) NOT NULL,
    provider_type character varying(50) NOT NULL,
    settings jsonb DEFAULT '{}'::jsonb NOT NULL,
    secrets text,
    base_url text,
    created_at timestamp with time zone DEFAULT now(),
    modified_at timestamp with time zone DEFAULT now(),
    CONSTRAINT model_providers_provider_type_check CHECK (((provider_type)::text = ANY ((ARRAY['anthropic'::character varying, 'openai'::character varying, 'bedrock'::character varying, 'openai-compatible'::character varying])::text[])))
);

CREATE TABLE public.oauth_authorizations (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    user_id uuid NOT NULL,
    client_id uuid NOT NULL,
    resource_uri text NOT NULL,
    scope text DEFAULT ''::text,
    granted_at timestamp with time zone DEFAULT now(),
    expires_at timestamp with time zone
);

CREATE TABLE public.oauth_clients (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    client_id text NOT NULL,
    meta jsonb DEFAULT '{}'::jsonb NOT NULL,
    secrets jsonb DEFAULT '[]'::jsonb NOT NULL,
    owner_id uuid,
    created_at timestamp with time zone DEFAULT now(),
    modified_at timestamp with time zone DEFAULT now()
);

CREATE TABLE public.oauth_codes (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    code text NOT NULL,
    code_id text,
    code_secret text,
    client_id uuid NOT NULL,
    user_id uuid NOT NULL,
    resource_uri text NOT NULL,
    redirect_uri text NOT NULL,
    scope text DEFAULT ''::text,
    code_challenge text,
    code_challenge_method text DEFAULT 'S256'::text,
    expires_at timestamp with time zone NOT NULL,
    used_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now()
);

CREATE TABLE public.oauth_tokens (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    access_token text NOT NULL,
    refresh_token text,
    token_id text,
    token_secret text,
    refresh_token_id text,
    refresh_token_secret text,
    token_type text DEFAULT 'Bearer'::text NOT NULL,
    client_id uuid NOT NULL,
    user_id uuid NOT NULL,
    resource_uri text NOT NULL,
    scope text DEFAULT ''::text,
    access_token_expires_at timestamp with time zone NOT NULL,
    refresh_token_expires_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now(),
    revoked_at timestamp with time zone
);

CREATE TABLE public.profile_servers (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    profile_id uuid NOT NULL,
    server_id uuid NOT NULL,
    name character varying(255) NOT NULL,
    config jsonb DEFAULT '{}'::jsonb NOT NULL,
    status public.profile_server_status DEFAULT 'draft'::public.profile_server_status NOT NULL,
    oauth_token_id uuid,
    allowed_tools jsonb DEFAULT '[]'::jsonb,
    dcr_client jsonb,
    created_at timestamp with time zone DEFAULT now(),
    modified_at timestamp with time zone DEFAULT now()
);

COMMENT ON COLUMN public.profile_servers.allowed_tools IS 'Allowed tools for this installation.';

COMMENT ON COLUMN public.profile_servers.dcr_client IS 'Encrypted DCR client credentials.';

CREATE TABLE public.profiles (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    name character varying(255) NOT NULL,
    description text,
    user_id uuid NOT NULL,
    is_public boolean DEFAULT false,
    created_at timestamp with time zone DEFAULT now(),
    modified_at timestamp with time zone DEFAULT now()
);

CREATE TABLE public.role_assignment_permissions (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    grantor_role_id uuid NOT NULL,
    grantable_role_id uuid NOT NULL,
    created_at timestamp with time zone DEFAULT now()
);

COMMENT ON TABLE public.role_assignment_permissions IS 'Roles each role may assign.';

CREATE TABLE public.role_capabilities (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    role_id uuid NOT NULL,
    capability_id uuid NOT NULL,
    created_at timestamp with time zone DEFAULT now()
);

COMMENT ON TABLE public.role_capabilities IS 'Role-to-capability mapping.';

CREATE TABLE public.roles (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    name character varying(100) NOT NULL,
    description text,
    is_system_role boolean DEFAULT false NOT NULL,
    created_at timestamp with time zone DEFAULT now()
);

COMMENT ON TABLE public.roles IS 'Grouped capabilities.';

CREATE TABLE public.runs (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    task_id uuid NOT NULL,
    name text NOT NULL,
    slug text,
    profile_id uuid,
    model_provider_id uuid,
    status public.run_status DEFAULT 'pending'::public.run_status,
    payload jsonb DEFAULT '{}'::jsonb,
    checkpoint jsonb DEFAULT '{}'::jsonb NOT NULL,
    inference_turns jsonb DEFAULT '[]'::jsonb,
    tool_calls_count integer DEFAULT 0,
    output text,
    started_at timestamp with time zone,
    completed_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now(),
    modified_at timestamp with time zone DEFAULT now()
);

CREATE TABLE public.sessions (
    id text NOT NULL,
    data jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now(),
    modified_at timestamp with time zone DEFAULT now()
);

CREATE TABLE public.tasks (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    slug text NOT NULL,
    name text NOT NULL,
    description text,
    prompt_template text NOT NULL,
    default_profile_id uuid,
    default_model_provider_id uuid,
    settings jsonb DEFAULT '{}'::jsonb,
    owner_id uuid NOT NULL,
    is_active boolean DEFAULT true,
    created_at timestamp with time zone DEFAULT now(),
    modified_at timestamp with time zone DEFAULT now(),
    output_config jsonb,
    CONSTRAINT output_config_valid CHECK (((output_config IS NULL) OR ((output_config ? 'action'::text) AND (output_config ? 'config'::text) AND ((output_config ->> 'action'::text) = ANY (ARRAY['log'::text, 'structured'::text, 'email'::text, 'webhook'::text, 'task'::text])))))
);

COMMENT ON COLUMN public.tasks.output_config IS 'Task output settings.';

CREATE TABLE public.user_roles (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    user_id uuid NOT NULL,
    role_id uuid NOT NULL,
    assigned_by uuid,
    assigned_at timestamp with time zone DEFAULT now(),
    is_active boolean DEFAULT true NOT NULL
);

COMMENT ON TABLE public.user_roles IS 'User-to-role assignments.';

CREATE TABLE public.users (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    username text NOT NULL,
    email text NOT NULL,
    credentials jsonb DEFAULT '{}'::jsonb NOT NULL,
    meta jsonb DEFAULT '{}'::jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now(),
    modified_at timestamp with time zone DEFAULT now(),
    external_id text
);

-- Seed RBAC roles and capabilities.
INSERT INTO public.capabilities (id, name, description, is_sensitive) VALUES
    ('bce91b27-f931-4830-8fcf-a27647fbdd4b', 'manage-registry', 'Approve and manage registry servers', false),
    ('320e359e-1151-4dee-9ba4-59aaee795b28', 'access-audit', 'Read platform audit activity', true),
    ('f4e57bc8-81a3-44d9-af0c-455c14c7eead', 'manage-user-profiles', 'Manage user profiles', false),
    ('a806d88c-ed6f-4ddf-83c9-9c78d300f0eb', 'manage-roles', 'Grant and revoke user roles', true),
    ('03cc7f3e-12de-4c6f-97c2-bff55832e172', 'manage-model-providers', 'Manage LLM provider settings', false);

INSERT INTO public.roles (id, name, description, is_system_role) VALUES
    ('720edc52-bb3d-4853-91e1-36bfb9093983', 'Registry Manager', 'Reviews and publishes MCP servers', true),
    ('59b22c44-f9aa-405e-9cf3-bef9209ad480', 'Auditor', 'Reads audit logs and activity', true),
    ('52ab81e0-5e2f-4d63-baa9-14a05ed5eb9c', 'Super Admin', 'Full platform administration', true),
    ('f322e5f9-2623-4c05-93d3-f7b35a2c888a', 'Model Provider Manager', 'Manages LLM provider connections', true);

INSERT INTO public.role_capabilities (id, role_id, capability_id) VALUES
    ('075d31b6-e075-43ff-bada-d78768a228ea', '720edc52-bb3d-4853-91e1-36bfb9093983', 'bce91b27-f931-4830-8fcf-a27647fbdd4b'),
    ('7153c424-fc08-4bc3-b5b8-dd7dc27de2cc', '59b22c44-f9aa-405e-9cf3-bef9209ad480', '320e359e-1151-4dee-9ba4-59aaee795b28'),
    ('3b45f121-0c86-4161-9267-b2de31094f6b', '52ab81e0-5e2f-4d63-baa9-14a05ed5eb9c', 'bce91b27-f931-4830-8fcf-a27647fbdd4b'),
    ('36bcc6d0-7c61-419d-9d5b-d62534f563a2', '52ab81e0-5e2f-4d63-baa9-14a05ed5eb9c', '320e359e-1151-4dee-9ba4-59aaee795b28'),
    ('4b18b695-16e0-4057-89b0-e0ae43234406', '52ab81e0-5e2f-4d63-baa9-14a05ed5eb9c', 'f4e57bc8-81a3-44d9-af0c-455c14c7eead'),
    ('25513b79-d384-48e3-b99a-3b481d047cba', '52ab81e0-5e2f-4d63-baa9-14a05ed5eb9c', 'a806d88c-ed6f-4ddf-83c9-9c78d300f0eb'),
    ('f6741bfc-4bdb-426f-914f-362e7ff0f43a', '52ab81e0-5e2f-4d63-baa9-14a05ed5eb9c', '03cc7f3e-12de-4c6f-97c2-bff55832e172'),
    ('c67d2eb1-af12-4921-a676-a8908c87a19f', 'f322e5f9-2623-4c05-93d3-f7b35a2c888a', '03cc7f3e-12de-4c6f-97c2-bff55832e172');

INSERT INTO public.role_assignment_permissions (id, grantor_role_id, grantable_role_id) VALUES
    ('fd285d08-ac21-4ba5-b467-5bd428e9f890', '52ab81e0-5e2f-4d63-baa9-14a05ed5eb9c', '720edc52-bb3d-4853-91e1-36bfb9093983'),
    ('a846c63d-a647-4f8d-8ae5-8a390674a5ae', '52ab81e0-5e2f-4d63-baa9-14a05ed5eb9c', '59b22c44-f9aa-405e-9cf3-bef9209ad480'),
    ('8dd15fc3-246d-4821-8ee1-c82a905fdae5', '52ab81e0-5e2f-4d63-baa9-14a05ed5eb9c', '52ab81e0-5e2f-4d63-baa9-14a05ed5eb9c'),
    ('9ed98098-cdef-4f18-9efc-5c88d5de2c5c', '52ab81e0-5e2f-4d63-baa9-14a05ed5eb9c', 'f322e5f9-2623-4c05-93d3-f7b35a2c888a');

ALTER TABLE ONLY public.api_keys
    ADD CONSTRAINT api_keys_key_hash_key UNIQUE (key_hash);

ALTER TABLE ONLY public.api_keys
    ADD CONSTRAINT api_keys_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.audit_logs
    ADD CONSTRAINT audit_logs_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.capabilities
    ADD CONSTRAINT capabilities_name_key UNIQUE (name);

ALTER TABLE ONLY public.capabilities
    ADD CONSTRAINT capabilities_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.mcp_message_queue
    ADD CONSTRAINT mcp_message_queue_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.mcp_oauth_tokens
    ADD CONSTRAINT mcp_oauth_tokens_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.mcp_server_reviews
    ADD CONSTRAINT mcp_server_reviews_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.mcp_servers
    ADD CONSTRAINT mcp_servers_name_key UNIQUE (name);

ALTER TABLE ONLY public.mcp_servers
    ADD CONSTRAINT mcp_servers_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.model_providers
    ADD CONSTRAINT model_providers_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.oauth_authorizations
    ADD CONSTRAINT oauth_authorizations_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.oauth_authorizations
    ADD CONSTRAINT oauth_authorizations_user_id_client_id_resource_uri_key UNIQUE (user_id, client_id, resource_uri);

ALTER TABLE ONLY public.oauth_clients
    ADD CONSTRAINT oauth_clients_client_id_key UNIQUE (client_id);

ALTER TABLE ONLY public.oauth_clients
    ADD CONSTRAINT oauth_clients_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.oauth_codes
    ADD CONSTRAINT oauth_codes_code_key UNIQUE (code);

ALTER TABLE ONLY public.oauth_codes
    ADD CONSTRAINT oauth_codes_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.oauth_tokens
    ADD CONSTRAINT oauth_tokens_access_token_key UNIQUE (access_token);

ALTER TABLE ONLY public.oauth_tokens
    ADD CONSTRAINT oauth_tokens_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.oauth_tokens
    ADD CONSTRAINT oauth_tokens_refresh_token_key UNIQUE (refresh_token);

ALTER TABLE ONLY public.profile_servers
    ADD CONSTRAINT profile_servers_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.profile_servers
    ADD CONSTRAINT profile_servers_profile_id_name_key UNIQUE (profile_id, name);

ALTER TABLE ONLY public.profiles
    ADD CONSTRAINT profiles_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.profiles
    ADD CONSTRAINT profiles_user_id_name_key UNIQUE (user_id, name);

ALTER TABLE ONLY public.role_assignment_permissions
    ADD CONSTRAINT role_assignment_permissions_grantor_role_id_grantable_role__key UNIQUE (grantor_role_id, grantable_role_id);

ALTER TABLE ONLY public.role_assignment_permissions
    ADD CONSTRAINT role_assignment_permissions_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.role_capabilities
    ADD CONSTRAINT role_capabilities_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.role_capabilities
    ADD CONSTRAINT role_capabilities_role_id_capability_id_key UNIQUE (role_id, capability_id);

ALTER TABLE ONLY public.roles
    ADD CONSTRAINT roles_name_key UNIQUE (name);

ALTER TABLE ONLY public.roles
    ADD CONSTRAINT roles_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.runs
    ADD CONSTRAINT runs_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.sessions
    ADD CONSTRAINT sessions_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.tasks
    ADD CONSTRAINT tasks_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.tasks
    ADD CONSTRAINT tasks_slug_key UNIQUE (slug);

ALTER TABLE ONLY public.model_providers
    ADD CONSTRAINT unique_model_provider_name UNIQUE (name);

ALTER TABLE ONLY public.user_roles
    ADD CONSTRAINT user_roles_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.user_roles
    ADD CONSTRAINT user_roles_user_id_role_id_key UNIQUE (user_id, role_id);

ALTER TABLE ONLY public.users
    ADD CONSTRAINT users_email_key UNIQUE (email);

ALTER TABLE ONLY public.users
    ADD CONSTRAINT users_external_id_key UNIQUE (external_id);

ALTER TABLE ONLY public.users
    ADD CONSTRAINT users_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.users
    ADD CONSTRAINT users_username_key UNIQUE (username);

CREATE INDEX api_keys_key_hash_idx ON public.api_keys USING btree (key_hash);

CREATE INDEX api_keys_user_id_idx ON public.api_keys USING btree (user_id);

CREATE INDEX audit_logs_created_at_idx ON public.audit_logs USING btree (created_at);

CREATE INDEX audit_logs_details_idx ON public.audit_logs USING gin (details);

CREATE INDEX audit_logs_event_idx ON public.audit_logs USING btree (event);

CREATE INDEX audit_logs_timestamp_event_idx ON public.audit_logs USING btree ("timestamp" DESC, event);

CREATE INDEX audit_logs_timestamp_idx ON public.audit_logs USING btree ("timestamp");

CREATE INDEX audit_logs_user_id_idx ON public.audit_logs USING btree (user_id);

CREATE INDEX audit_logs_user_timestamp_idx ON public.audit_logs USING btree (user_id, "timestamp" DESC);

CREATE INDEX idx_mcp_message_queue_created_at ON public.mcp_message_queue USING btree (created_at);

CREATE INDEX idx_mcp_message_queue_session_id ON public.mcp_message_queue USING btree (session_id);

CREATE INDEX idx_mcp_servers_allowed_tools ON public.mcp_servers USING gin (allowed_tools);

CREATE INDEX idx_model_providers_name ON public.model_providers USING btree (name);

CREATE INDEX idx_model_providers_provider_type ON public.model_providers USING btree (provider_type);

CREATE INDEX idx_profile_servers_allowed_tools ON public.profile_servers USING gin (allowed_tools);

CREATE INDEX idx_profile_servers_dcr_client ON public.profile_servers USING btree (dcr_client) WHERE (dcr_client IS NOT NULL);

CREATE INDEX mcp_oauth_tokens_client_id_idx ON public.mcp_oauth_tokens USING btree (client_id) WHERE (client_id IS NOT NULL);

CREATE INDEX mcp_oauth_tokens_server_id_idx ON public.mcp_oauth_tokens USING btree (server_id);

CREATE INDEX mcp_oauth_tokens_user_id_idx ON public.mcp_oauth_tokens USING btree (user_id);

CREATE INDEX mcp_server_reviews_created_at_idx ON public.mcp_server_reviews USING btree (created_at DESC);

CREATE INDEX mcp_server_reviews_reviewer_id_idx ON public.mcp_server_reviews USING btree (reviewer_id);

CREATE INDEX mcp_server_reviews_server_history_idx ON public.mcp_server_reviews USING btree (server_id, created_at DESC);

CREATE INDEX mcp_server_reviews_server_id_idx ON public.mcp_server_reviews USING btree (server_id);

CREATE INDEX mcp_servers_logo_key_idx ON public.mcp_servers USING btree (logo_key) WHERE (logo_key IS NOT NULL);

CREATE INDEX mcp_servers_name_idx ON public.mcp_servers USING btree (name);

CREATE INDEX mcp_servers_status_idx ON public.mcp_servers USING btree (status);

CREATE INDEX mcp_servers_submitter_idx ON public.mcp_servers USING btree (submitter_id);

CREATE INDEX oauth_authorizations_client_id_idx ON public.oauth_authorizations USING btree (client_id);

CREATE INDEX oauth_authorizations_resource_uri_idx ON public.oauth_authorizations USING btree (resource_uri);

CREATE INDEX oauth_authorizations_user_id_idx ON public.oauth_authorizations USING btree (user_id);

CREATE INDEX oauth_clients_client_id_idx ON public.oauth_clients USING btree (client_id);

CREATE INDEX oauth_clients_owner_id_idx ON public.oauth_clients USING btree (owner_id);

CREATE INDEX oauth_codes_client_id_idx ON public.oauth_codes USING btree (client_id);

CREATE INDEX oauth_codes_code_id_idx ON public.oauth_codes USING btree (code_id) WHERE (code_id IS NOT NULL);

CREATE INDEX oauth_codes_code_idx ON public.oauth_codes USING btree (code);

CREATE INDEX oauth_codes_expires_at_idx ON public.oauth_codes USING btree (expires_at);

CREATE INDEX oauth_codes_resource_uri_idx ON public.oauth_codes USING btree (resource_uri);

CREATE INDEX oauth_tokens_access_token_idx ON public.oauth_tokens USING btree (access_token);

CREATE INDEX oauth_tokens_active_idx ON public.oauth_tokens USING btree (access_token_expires_at, revoked_at) WHERE (revoked_at IS NULL);

CREATE INDEX oauth_tokens_client_id_idx ON public.oauth_tokens USING btree (client_id);

CREATE INDEX oauth_tokens_expires_at_idx ON public.oauth_tokens USING btree (access_token_expires_at);

CREATE INDEX oauth_tokens_refresh_token_id_idx ON public.oauth_tokens USING btree (refresh_token_id) WHERE (refresh_token_id IS NOT NULL);

CREATE INDEX oauth_tokens_refresh_token_idx ON public.oauth_tokens USING btree (refresh_token) WHERE (refresh_token IS NOT NULL);

CREATE INDEX oauth_tokens_resource_uri_idx ON public.oauth_tokens USING btree (resource_uri);

CREATE INDEX oauth_tokens_token_id_idx ON public.oauth_tokens USING btree (token_id) WHERE (token_id IS NOT NULL);

CREATE INDEX oauth_tokens_user_id_idx ON public.oauth_tokens USING btree (user_id);

CREATE INDEX profile_servers_oauth_token_id_idx ON public.profile_servers USING btree (oauth_token_id) WHERE (oauth_token_id IS NOT NULL);

CREATE INDEX profile_servers_profile_id_idx ON public.profile_servers USING btree (profile_id);

CREATE INDEX profile_servers_server_id_idx ON public.profile_servers USING btree (server_id);

CREATE INDEX profile_servers_status_idx ON public.profile_servers USING btree (status);

CREATE INDEX profiles_is_public_idx ON public.profiles USING btree (is_public) WHERE (is_public = true);

CREATE INDEX profiles_user_id_idx ON public.profiles USING btree (user_id);

CREATE INDEX role_assignment_permissions_grantor_idx ON public.role_assignment_permissions USING btree (grantor_role_id);

CREATE INDEX role_capabilities_capability_id_idx ON public.role_capabilities USING btree (capability_id);

CREATE INDEX role_capabilities_role_id_idx ON public.role_capabilities USING btree (role_id);

CREATE INDEX runs_checkpoint_status_idx ON public.runs USING btree (((checkpoint ->> 'status'::text)));

CREATE INDEX runs_created_at_idx ON public.runs USING btree (created_at DESC);

CREATE INDEX runs_slug_idx ON public.runs USING btree (slug);

CREATE INDEX runs_status_created_at_idx ON public.runs USING btree (status, created_at) WHERE (status = ANY (ARRAY['pending'::public.run_status, 'running'::public.run_status, 'input_wait'::public.run_status]));

CREATE INDEX runs_status_idx ON public.runs USING btree (status);

CREATE INDEX runs_task_id_created_at_idx ON public.runs USING btree (task_id, created_at DESC);

CREATE INDEX runs_task_id_idx ON public.runs USING btree (task_id);

CREATE UNIQUE INDEX runs_task_name_unique ON public.runs USING btree (task_id, name);

CREATE INDEX sessions_created_at_idx ON public.sessions USING btree (created_at);

CREATE INDEX tasks_created_at_idx ON public.tasks USING btree (created_at DESC);

CREATE INDEX tasks_default_profile_id_idx ON public.tasks USING btree (default_profile_id);

CREATE INDEX tasks_is_active_idx ON public.tasks USING btree (is_active) WHERE (is_active = true);

CREATE INDEX tasks_owner_id_idx ON public.tasks USING btree (owner_id);

CREATE INDEX tasks_slug_idx ON public.tasks USING btree (slug);

CREATE INDEX user_roles_active_idx ON public.user_roles USING btree (is_active);

CREATE INDEX user_roles_assigned_by_idx ON public.user_roles USING btree (assigned_by);

CREATE INDEX user_roles_role_id_idx ON public.user_roles USING btree (role_id);

CREATE INDEX user_roles_user_id_idx ON public.user_roles USING btree (user_id);

CREATE INDEX users_external_id_idx ON public.users USING btree (external_id);

CREATE TRIGGER update_runs_modified_at BEFORE UPDATE ON public.runs FOR EACH ROW EXECUTE FUNCTION public.update_modified_at();

CREATE TRIGGER update_tasks_modified_at BEFORE UPDATE ON public.tasks FOR EACH ROW EXECUTE FUNCTION public.update_modified_at();

ALTER TABLE ONLY public.api_keys
    ADD CONSTRAINT api_keys_user_id_fkey FOREIGN KEY (user_id) REFERENCES public.users(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.audit_logs
    ADD CONSTRAINT audit_logs_user_id_fkey FOREIGN KEY (user_id) REFERENCES public.users(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.mcp_oauth_tokens
    ADD CONSTRAINT mcp_oauth_tokens_server_id_fkey FOREIGN KEY (server_id) REFERENCES public.mcp_servers(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.mcp_oauth_tokens
    ADD CONSTRAINT mcp_oauth_tokens_user_id_fkey FOREIGN KEY (user_id) REFERENCES public.users(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.mcp_server_reviews
    ADD CONSTRAINT mcp_server_reviews_reviewer_id_fkey FOREIGN KEY (reviewer_id) REFERENCES public.users(id) ON DELETE SET NULL;

ALTER TABLE ONLY public.mcp_server_reviews
    ADD CONSTRAINT mcp_server_reviews_server_id_fkey FOREIGN KEY (server_id) REFERENCES public.mcp_servers(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.mcp_servers
    ADD CONSTRAINT mcp_servers_submitter_id_fkey FOREIGN KEY (submitter_id) REFERENCES public.users(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.oauth_authorizations
    ADD CONSTRAINT oauth_authorizations_client_id_fkey FOREIGN KEY (client_id) REFERENCES public.oauth_clients(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.oauth_authorizations
    ADD CONSTRAINT oauth_authorizations_user_id_fkey FOREIGN KEY (user_id) REFERENCES public.users(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.oauth_clients
    ADD CONSTRAINT oauth_clients_owner_id_fkey FOREIGN KEY (owner_id) REFERENCES public.users(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.oauth_codes
    ADD CONSTRAINT oauth_codes_client_id_fkey FOREIGN KEY (client_id) REFERENCES public.oauth_clients(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.oauth_codes
    ADD CONSTRAINT oauth_codes_user_id_fkey FOREIGN KEY (user_id) REFERENCES public.users(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.oauth_tokens
    ADD CONSTRAINT oauth_tokens_client_id_fkey FOREIGN KEY (client_id) REFERENCES public.oauth_clients(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.oauth_tokens
    ADD CONSTRAINT oauth_tokens_user_id_fkey FOREIGN KEY (user_id) REFERENCES public.users(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.profile_servers
    ADD CONSTRAINT profile_servers_oauth_token_id_fkey FOREIGN KEY (oauth_token_id) REFERENCES public.mcp_oauth_tokens(id) ON DELETE SET NULL;

ALTER TABLE ONLY public.profile_servers
    ADD CONSTRAINT profile_servers_profile_id_fkey FOREIGN KEY (profile_id) REFERENCES public.profiles(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.profile_servers
    ADD CONSTRAINT profile_servers_server_id_fkey FOREIGN KEY (server_id) REFERENCES public.mcp_servers(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.profiles
    ADD CONSTRAINT profiles_user_id_fkey FOREIGN KEY (user_id) REFERENCES public.users(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.role_assignment_permissions
    ADD CONSTRAINT role_assignment_permissions_grantable_role_id_fkey FOREIGN KEY (grantable_role_id) REFERENCES public.roles(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.role_assignment_permissions
    ADD CONSTRAINT role_assignment_permissions_grantor_role_id_fkey FOREIGN KEY (grantor_role_id) REFERENCES public.roles(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.role_capabilities
    ADD CONSTRAINT role_capabilities_capability_id_fkey FOREIGN KEY (capability_id) REFERENCES public.capabilities(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.role_capabilities
    ADD CONSTRAINT role_capabilities_role_id_fkey FOREIGN KEY (role_id) REFERENCES public.roles(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.runs
    ADD CONSTRAINT runs_model_provider_id_fkey FOREIGN KEY (model_provider_id) REFERENCES public.model_providers(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.runs
    ADD CONSTRAINT runs_profile_id_fkey FOREIGN KEY (profile_id) REFERENCES public.profiles(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.runs
    ADD CONSTRAINT runs_task_id_fkey FOREIGN KEY (task_id) REFERENCES public.tasks(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.tasks
    ADD CONSTRAINT tasks_default_model_provider_id_fkey FOREIGN KEY (default_model_provider_id) REFERENCES public.model_providers(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.tasks
    ADD CONSTRAINT tasks_default_profile_id_fkey FOREIGN KEY (default_profile_id) REFERENCES public.profiles(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.tasks
    ADD CONSTRAINT tasks_owner_id_fkey FOREIGN KEY (owner_id) REFERENCES public.users(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.user_roles
    ADD CONSTRAINT user_roles_assigned_by_fkey FOREIGN KEY (assigned_by) REFERENCES public.users(id);

ALTER TABLE ONLY public.user_roles
    ADD CONSTRAINT user_roles_role_id_fkey FOREIGN KEY (role_id) REFERENCES public.roles(id) ON DELETE CASCADE;

ALTER TABLE ONLY public.user_roles
    ADD CONSTRAINT user_roles_user_id_fkey FOREIGN KEY (user_id) REFERENCES public.users(id) ON DELETE CASCADE;
