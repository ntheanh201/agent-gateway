export interface User {
  id: string;
  email: string;
  username: string;
  name?: string | null;
  picture?: string | null;
  created_at?: string;
  updated_at?: string;
}

export interface SessionResponse {
  authenticated: boolean;
  user?: User;
  expires_at?: number;
}

export interface Capability {
  id: string;
  name: string;
  description?: string | null;
  is_sensitive: boolean;
}

export interface Role {
  id: string;
  name: string;
  description?: string | null;
  is_system_role: boolean;
  capabilities: Capability[];
}

export interface RbacMe {
  user_id: string;
  capabilities: Capability[];
  roles: Role[];
  timestamp: string;
}

export interface Profile {
  id: string;
  name: string;
  description?: string | null;
  is_public: boolean;
  created_at: string;
  modified_at: string;
  server_count?: number;
  enabled_server_count?: number;
  servers?: ProfileServer[];
}

export interface ProfileServer {
  id: string;
  name: string;
  server_name?: string;
  description?: string | null;
  status: "draft" | "installed" | "active";
  endpoint?: string;
  transport?: string;
  auth_type?: string;
  allowed_tools?: ToolMetadata[];
  config?: Record<string, unknown>;
  created_at: string;
}

export interface ToolMetadata {
  name: string;
  description?: string;
  inputSchema?: Record<string, unknown>;
  enabled?: boolean;
}

export interface McpServer {
  id: string;
  name: string;
  description?: string | null;
  endpoint: string;
  transport: string;
  auth_type: "none" | "oauth" | "apikey";
  auth_config?: Record<string, unknown>;
  headers?: Record<string, string>;
  logo_url?: string | null;
  logo_key?: string | null;
  status: "pending" | "published" | "rejected" | "draft";
  submitter_id?: string;
  submitter?: { id: string; username: string; email: string };
  allowed_tools?: ToolMetadata[];
  tools_metadata?: Record<string, ToolMetadata>;
  proposed_config?:
    | (Record<string, unknown> & {
        logo_url?: string | null;
        description?: string | null;
      })
    | null;
  created_at: string;
  modified_at: string;
}

export interface ApiKey {
  id: string;
  name: string;
  scopes: string[];
  last_used_at?: string | null;
  expires_at?: string | null;
  created_at: string;
  modified_at: string;
  is_expired: boolean;
  key?: string;
}

export interface ModelProvider {
  id: string;
  name: string;
  provider_type: "anthropic" | "openai" | "bedrock" | "openai-compatible";
  base_url?: string | null;
  settings: {
    model: string;
    max_tokens?: number;
    temperature?: number;
    region?: string;
  };
  created_at: string;
  modified_at: string;
}

export interface TaskOutputConfig {
  action: "log" | "structured" | "email" | "webhook" | "task";
  config: {
    email?: string;
    schema?: string;
    url?: string;
    headers?: Record<string, string>;
    task?: string;
  };
}

export interface Task {
  id: string;
  slug: string;
  name: string;
  description?: string | null;
  prompt_template: string;
  default_profile_id?: string | null;
  default_model_provider_id?: string | null;
  settings?: Record<string, unknown>;
  output_config?: TaskOutputConfig | null;
  owner_id: string;
  is_active: boolean;
  created_at: string;
  modified_at: string;
  run_count?: number;
  last_run?: Run | null;
}

export interface Run {
  id: string;
  task_id: string;
  name: string;
  slug?: string;
  status: "pending" | "running" | "completed" | "failed" | "stopped" | "input_wait";
  payload?: Record<string, unknown>;
  checkpoint?: Record<string, unknown>;
  inference_turns?: InferenceTurn[];
  tool_calls_count?: number;
  output?: string | null;
  started_at?: string | null;
  completed_at?: string | null;
  created_at: string;
  modified_at: string;
}

export interface InferenceTurn {
  id: string;
  type: "user" | "assistant" | "tool_call" | "tool_response";
  content: string;
  timestamp: string;
  tool_call?: {
    id: string;
    name: string;
    input: string;
    output: string;
    timestamp: string;
  };
}

export interface AuditLog {
  id: string;
  event: string;
  user_id: string;
  user_email?: string;
  timestamp: string;
  details: Record<string, unknown>;
  created_at: string;
}

export interface OAuthClient {
  id: string;
  client_id: string;
  client_name?: string;
  redirect_uris?: string[];
  grant_types?: string[];
  response_types?: string[];
  token_endpoint_auth_method?: string;
  scope?: string;
  software_id?: string;
  software_version?: string;
  contacts?: string[];
  logo_uri?: string;
  client_uri?: string;
  created_at?: string;
}

export interface Pagination {
  limit: number;
  offset: number;
  total: number;
}
