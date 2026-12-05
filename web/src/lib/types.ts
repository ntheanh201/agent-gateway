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
  representative_queries?: string[];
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

export type RiskClass = "read" | "write" | "destructive" | "blocked";

export type ProposalState = "pending" | "approved" | "rejected" | "expired" | "executed" | "failed";

export interface Proposal {
  id: string;
  profile_id: string;
  agent_id?: string | null;
  agent_name?: string | null;
  tool_name: string;
  upstream_tool: string;
  arguments: unknown;
  risk: RiskClass;
  effect: string;
  effect_generic: boolean;
  state: ProposalState;
  result?: unknown;
  error?: string | null;
  created_at: string;
  expires_at: string;
  decided_at?: string | null;
  executed_at?: string | null;
  approval_url: string;
  /** Round 4: the user the proposal acts for, when it differs from the agent owner. */
  acting_user?: { id: string; email: string } | null;
}

export interface ToolPolicy {
  tool_name: string;
  risk: RiskClass;
  effect_template?: string | null;
  source: "policy" | "annotation" | "default";
}

export type AgentStatus = "pending" | "active" | "suspended" | "revoked";

export type AgentMaxRisk = Exclude<RiskClass, "blocked">;

export interface AgentKey {
  id: string;
  prefix: string;
  created_at: string;
  expires_at?: string | null;
  revoked_at?: string | null;
}

/** Response of POST /api/agents/{id}/keys: the only time `key` is returned. */
export interface CreatedAgentKey {
  id: string;
  prefix: string;
  key: string;
  created_at: string;
}

export interface AgentUsage {
  calls_last_minute: number;
  calls_today: number;
  proposals_today: number;
  blocked_today: number;
  last_used_at?: string | null;
}

export interface Agent {
  id: string;
  name: string;
  description?: string | null;
  purpose?: string | null;
  owner: { id: string; email: string };
  /** Null for an external agent without a profile (it has no MCP access here). */
  profile: { id: string; name: string } | null;
  status: AgentStatus;
  max_risk: AgentMaxRisk;
  /** Prefixed tool names as the agent sees them; empty means every tool of the profile. */
  allowed_tools: string[] | null;
  /** Round 4: who the agent may act for. Absent in old payloads → owner. */
  audience?: AgentAudience;
  /** Round 4: listed in the public ARD catalog (users-audience agents). */
  discoverable?: boolean;
  /** Round 4: number of live grants by other users. */
  grants_count?: number;
  /** Round 5: hosted (built here) or external (declared, runs elsewhere). */
  kind?: "hosted" | "external";
  team?: string | null;
  framework?: string | null;
  /** A2A base URL the gateway forwards to (external agents). */
  endpoint_url?: string | null;
  card_url?: string | null;
  /** Last fetched card, as served by the agent itself. */
  agent_card?: AgentCard | null;
  card_fetched_at?: string | null;
  card_error?: string | null;
  /** Owner-written summary of the system prompt; never the prompt itself. */
  prompt_summary?: string | null;
  /** Declared LLM and MCP dependencies, including ones not routed through us. */
  declared?: AgentDeclared;
  /** Write-only upstream bearer token; the UI only sees whether one is stored. */
  upstream_auth?: { type: "bearer" | "none" };
  a2a_callers?: AgentCallers;
  /** Where callers send A2A requests for this agent (external agents only). */
  gateway_url?: string | null;
  rate_per_minute: number;
  calls_per_day: number;
  proposals_per_day: number;
  oauth_client_ids: string[] | null;
  keys: AgentKey[] | null;
  usage?: AgentUsage | null;
  /** LLM access through AIGW; present from round 3. */
  llm?: AgentLlmSummary | null;
  approved_by?: string | null;
  approved_at?: string | null;
  created_at: string;
  updated_at: string;
}

/** Body of POST /api/agents and PUT /api/agents/{id}. */
export interface AgentInput {
  name: string;
  description: string;
  purpose: string;
  /** External agents may omit it: they have no profile-based MCP access. */
  profile_id?: string;
  max_risk: AgentMaxRisk;
  allowed_tools: string[];
  rate_per_minute: number;
  calls_per_day: number;
  proposals_per_day: number;
  /** Round 4: who the agent may act for. */
  audience?: AgentAudience;
  /** Round 4: list in the public ARD catalog (users-audience agents only). */
  discoverable?: boolean;
  /** LLM access through AIGW; present when the form's LLM section was filled in. */
  llm?: {
    enabled: boolean;
    connection_id?: string | null;
    models: string[];
    budget_usd: number | null;
    budget_duration: string;
    rpm: number | null;
    tpm: number | null;
  };
  /** Round 5: hosted (default) or external. */
  kind?: "hosted" | "external";
  team?: string;
  framework?: string;
  endpoint_url?: string;
  card_url?: string;
  prompt_summary?: string;
  /** Declared LLM/MCP dependencies, including routes not through the gateway. */
  declared?: AgentDeclared;
  /** Write-only: the token is stored but never returned. */
  upstream_auth?: { type: "bearer" | "none"; token?: string };
  a2a_callers?: AgentCallers;
}

export interface GatewaySettings {
  kill_switch: boolean;
  require_registered_agents: boolean;
}

/** State of the agent's key in the AI Gateway (AIGW). */
export type AgentLlmKeyState = "active" | "blocked" | "deleted" | "error";

export interface AgentLlmSummary {
  enabled: boolean;
  key_state: AgentLlmKeyState | null;
  spend_today_usd: number;
  requests_today: number;
}

/** The agent's key in AIGW; the secret itself is never stored or returned again. */
export interface AgentLlmKey {
  prefix: string;
  state: AgentLlmKeyState;
  last_error?: string | null;
  spend_usd: number;
  budget_reset_at?: string | null;
  synced_at?: string | null;
  created_at: string;
}

/** One LLM call pulled from AIGW spend logs. */
export interface LlmCall {
  request_id: string;
  model?: string | null;
  status: "success" | "failure";
  prompt_tokens: number;
  completion_tokens: number;
  spend_usd: number;
  started_at: string;
  duration_ms?: number | null;
}

export interface LlmUsage {
  requests_today: number;
  tokens_today: number;
  spend_today_usd: number;
  spend_period_usd: number;
}

/** Response of GET /api/agents/{id}/llm and PUT /api/agents/{id}/llm. */
export interface AgentLlm {
  enabled: boolean;
  /** Declared AIGW connection this agent uses (addendum 1). */
  connection_id?: string | null;
  connection?: { id: string; name: string; public_base_url?: string | null } | null;
  models: string[];
  budget_usd?: number | null;
  budget_duration: string;
  rpm?: number | null;
  tpm?: number | null;
  key: AgentLlmKey | null;
  usage: LlmUsage;
  recent_calls: LlmCall[];
  public_base_url?: string | null;
}

/** Body of PUT /api/agents/{id}/llm. */
export interface AgentLlmInput {
  enabled: boolean;
  /** Required when enabled: which declared AIGW connection to use. */
  connection_id?: string | null;
  models: string[];
  budget_usd: number | null;
  budget_duration: string;
  rpm: number | null;
  tpm: number | null;
}

/** Response of POST /api/agents/{id}/llm/key: the only time the key is returned. */
export interface IssuedLlmKey {
  key: string;
  prefix: string;
  public_base_url?: string | null;
}

/** Response of GET /api/aigw/status (per-connection summaries as B2 built it). */
export interface AigwStatus {
  enabled: boolean;
  connections?:
    | {
        id: string;
        name: string;
        provider: string;
        public_base_url?: string | null;
        reachable: boolean;
        version?: string | null;
        /** Count of models, matching the backend. */
        models: number;
        error?: string | null;
      }[]
    | null;
}

/** A declared AIGW connection; secrets never come back. */
export interface AigwConnection {
  id: string;
  name: string;
  provider: string;
  base_url: string;
  public_base_url?: string | null;
  default_team?: string | null;
  enabled: boolean;
  source: "ui" | "env";
  has_introspect_token: boolean;
  agents_count: number;
  created_at: string;
  updated_at: string;
}

/** Body of POST /api/aigw/connections and PUT /api/aigw/connections/{id}. */
export interface AigwConnectionInput {
  name: string;
  provider: string;
  base_url: string;
  public_base_url: string;
  master_key?: string;
  default_team: string;
}

/** Who an agent may act for (round 4 grants). */
export type AgentAudience = "owner" | "users";

/** A user's grant letting an agent act for them. */
export interface Grant {
  id: string;
  agent_id: string;
  agent_name?: string | null;
  user_id: string;
  user_email?: string | null;
  profile_id: string;
  profile_name?: string | null;
  max_risk: AgentMaxRisk;
  allowed_tools: string[] | null;
  expires_at?: string | null;
  created_at: string;
  last_used_at?: string | null;
  revoked_at?: string | null;
}

/** Body of POST /api/grants. */
export interface GrantInput {
  agent_id: string;
  profile_id: string;
  max_risk: AgentMaxRisk;
  allowed_tools: string[];
  expires_at?: string | null;
}

/** A `users`-audience agent the current user may grant. */
export interface GrantableAgent {
  id: string;
  name: string;
  purpose?: string | null;
  description?: string | null;
  owner: { id: string; email: string };
  profile: { id: string; name: string };
  status: AgentStatus;
  max_risk: AgentMaxRisk;
  allowed_tools: string[] | null;
}

/** A chat identity linked to the current user (AAP §7.7); honoured only for the agent that redeemed the code. */
export interface UserLink {
  id: string;
  user_id: string;
  system: string;
  external_id: string;
  /** The agent that redeemed the link code; the link works only with it. */
  agent_id?: string | null;
  agent_name?: string | null;
  created_at: string;
}

/** Response of POST /api/links/code: the only time the code is returned. */
export interface LinkCode {
  code: string;
  expires_at: string;
}

/** Agent presence from GET /api/agents/{id}/presence (C2). */
export interface AgentPresence {
  online: boolean;
  last_seen?: string | null;
  missed_acks: number;
  open_streams: number;
}

/** AAP discovery document served at /.well-known/agent-app.json. */
export interface AgentAppDescriptor {
  aap_version?: string;
  openapi_url?: string | null;
  events_url?: string | null;
  portal_url?: string | null;
  mcp_url?: string | null;
  mcp_url_template?: string | null;
  proposals_url?: string | null;
  docs_url?: string | null;
  parameters?: Record<string, unknown>;
}

/** Reachability + models of one connection. */
export interface AigwConnectionStatus {
  reachable: boolean;
  version?: string | null;
  models: string[];
  error?: string | null;
}

// ---------------------------------------------------------------------------
// Round 5: external agents, the agent map and traces.
// ---------------------------------------------------------------------------

/** A declared LLM dependency of an agent. */
export interface DeclaredLlm {
  name: string;
  model: string;
  endpoint: string;
  /** aigw: through our gateway; direct: straight to the endpoint. */
  via: "aigw" | "direct";
}

/** A declared MCP dependency of an agent. */
export interface DeclaredMcp {
  name: string;
  url: string;
  /** gateway: through a profile; direct: straight to the server. */
  via: "gateway" | "direct";
}

export interface AgentDeclared {
  llm: DeclaredLlm[];
  mcp: DeclaredMcp[];
  notes?: string;
}

/** Who may call an external agent through the gateway. */
export type AgentCallers = "allowlist" | "registered";

/** A2A v1.0 agent card, as the agent serves it (only the fields the UI shows). */
export interface AgentCard {
  name?: string;
  description?: string;
  version?: string;
  preferredTransport?: string;
  supportedInterfaces?: {
    url: string;
    protocolBinding: string;
    protocolVersion?: string;
  }[];
  capabilities?: {
    streaming?: boolean;
    pushNotifications?: boolean;
    extensions?: boolean;
    extendedAgentCard?: boolean;
  };
  defaultInputModes?: string[];
  defaultOutputModes?: string[];
  skills?: { id: string; name: string; description?: string; tags?: string[] }[];
  provider?: { organization?: string; url?: string } | null;
  documentationUrl?: string;
  /** A2A 0.3 shape: single top-level URL. */
  url?: string;
}

/** Response of GET /api/agents/{id}/a2a. */
export interface AgentA2a {
  callers: AgentCallers;
  allow: { id: string; name: string; team?: string | null; status: string }[];
  candidates: { id: string; name: string; team?: string | null; status: string }[];
  gateway_url: string;
  card: AgentCard | null;
}

/** Body of PUT /api/agents/{id}/a2a. */
export interface AgentA2aInput {
  callers?: AgentCallers;
  /** Replaces the allowlist; ids only. */
  allow?: string[];
}

/** One node of the gateway map. */
export type GraphNodeKind =
  | "agent"
  | "external_agent"
  | "mcp_server"
  | "tool"
  | "model"
  | "aigw"
  | "llm_endpoint";

export interface GraphNode {
  id: string;
  kind: GraphNodeKind;
  label: string;
  status?: string | null;
  team?: string | null;
  governed: boolean;
  meta: {
    agent_id?: string;
    mine?: boolean;
    framework?: string | null;
    description?: string | null;
    owner_email?: string;
    audience?: string;
    max_risk?: string;
    endpoint_url?: string;
    server_id?: string;
    server?: string;
    connection_id?: string;
    base_url?: string;
    endpoint?: string;
    [key: string]: unknown;
  };
}

/** Worst-decision colouring of an edge. */
export type EdgeDecision = "blocked" | "rate_limited" | "proposal" | "error" | "allowed";

export interface GraphEdgeCounts {
  calls: number;
  allowed: number;
  proposals: number;
  blocked: number;
  rate_limited: number;
  errors: number;
  tokens: number;
  spend_usd: number;
  p50_ms: number | null;
}

export type GraphEdgeKind = "a2a" | "mcp" | "llm" | "declared";

export interface GraphEdge extends GraphEdgeCounts {
  id: string;
  source: string;
  target: string;
  kind: GraphEdgeKind;
  governed: boolean;
  meta?: {
    type?: string;
    via?: string;
    url?: string;
    name?: string;
    model?: string;
    models?: string[];
    [key: string]: unknown;
  };
}

/** Response of GET /api/gateway/graph. */
export interface GatewayGraph {
  window: string;
  nodes: GraphNode[];
  edges: GraphEdge[];
}

/** One span of a trace. */
export type TraceSpanKind =
  | "a2a"
  | "tool"
  | "proposal"
  | "approval"
  | "execution"
  | "llm"
  /** Written by the agent itself over OTLP (round 6). */
  | "agent";

export interface TraceSpan {
  span_id: string;
  parent_span_id?: string | null;
  kind: TraceSpanKind;
  name: string;
  caller: string;
  target: string;
  started_at: string;
  duration_ms: number;
  status: string;
  decision?: string | null;
  risk?: string | null;
  tokens?: number | null;
  spend_usd?: number | null;
  findings: { kind?: string; detail?: string; count?: number }[];
  ref: { type: string; id: string };
  /** service.name the agent reported (kind "agent"); informational. */
  service_name?: string | null;
}

/** Response of GET /api/gateway/traces/{traceId}. */
export interface GatewayTrace {
  trace_id: string;
  spans: TraceSpan[];
}

/** Summary of one trace in the list. */
export interface TraceSummary {
  trace_id: string;
  started_at: string;
  duration_ms: number;
  root: { kind: string; name: string };
  agents: string[];
  spans: number;
  a2a_calls: number;
  tool_calls: number;
  llm_calls: number;
  proposals: number;
  blocked: number;
  errors: number;
}

/** Response of GET /api/gateway/traces. */
export interface TraceList {
  traces: TraceSummary[];
}

/** True when the agent JSON is an external declaration (round 5). */
export const isExternalAgent = (agent: Pick<Agent, "kind">) => agent.kind === "external";

/** Profile display name that tolerates external agents without one. */
export const agentProfileName = (agent: Pick<Agent, "profile">) =>
  agent.profile?.name || "No profile";

// ---------------------------------------------------------------------------
// Round 6: access policies, guardrails, OpenAPI tools, tool pins, agent spans
// ---------------------------------------------------------------------------

/** One access policy of the CEL policy engine. */
export interface AccessPolicy {
  id: string;
  name: string;
  description: string;
  scope: "global" | "agent" | "profile" | "server";
  scope_id: string | null;
  scope_name: string | null;
  applies_to: "tool" | "a2a" | "all";
  condition: string;
  effect: "allow" | "deny" | "require_approval";
  mode: "enforce" | "audit";
  priority: number;
  enabled: boolean;
  can_edit: boolean;
  created_at: string;
  updated_at: string;
}

/** Body of POST /api/policies and PUT /api/policies/{id}. */
export interface AccessPolicyInput {
  name: string;
  description?: string;
  scope: AccessPolicy["scope"];
  scope_id?: string | null;
  applies_to: AccessPolicy["applies_to"];
  condition: string;
  effect: AccessPolicy["effect"];
  mode: AccessPolicy["mode"];
  priority: number;
  enabled?: boolean;
}

/** Response of GET /api/policies. */
export interface PolicyList {
  policies: AccessPolicy[];
  /** Gateway setting policy_default: "legacy" (risk rules) or "deny". */
  default: string;
}

/** A CEL compile error of a condition, with its 1-based position. */
export interface PolicyCompileError {
  error: "invalid_condition";
  message: string;
  line: number;
  column: number;
}

/** One matched policy on POST /api/policies/test or a recorded call. */
export interface PolicyHit {
  policy_id: string;
  policy_name: string;
  effect: AccessPolicy["effect"];
  scope: AccessPolicy["scope"];
  error?: string;
}

/** Body of POST /api/policies/test (ids form: the gateway resolves the rest). */
export interface PolicyTestInput {
  kind?: "tool" | "a2a";
  agent_id?: string;
  user_id?: string;
  target_agent_id?: string;
  tool?: string;
  server_id?: string;
  method?: string;
  args?: Record<string, unknown>;
  draft?: AccessPolicyInput;
}

/** Result of POST /api/policies/test. */
export interface PolicyTestResult {
  decision: {
    effect: AccessPolicy["effect"];
    policy_id: string;
    policy_name: string;
    reason: string;
    matched: PolicyHit[];
    audit_only: PolicyHit[];
  };
  default: string;
  input: Record<string, unknown>;
}

/** A recorded call a policy matched: GET /api/policies/{id}/hits. */
export interface PolicyHitRecord {
  source: "gateway" | "a2a";
  id: string;
  ts: string;
  agent_id: string | null;
  agent_name: string | null;
  tool_name: string;
  decision: string;
  mode: "enforce" | "audit";
  effect: string;
  trace_id: string | null;
}

/** Phases a guardrail provider inspects. */
export type GuardrailPhase = "tool_request" | "tool_response" | "a2a_request" | "a2a_response";

/** One configured external guardrail provider. */
export interface GuardrailProvider {
  id: string;
  name: string;
  kind: "webhook" | "openai_moderation";
  url: string;
  /** Only the shape comes back; secrets are write-only. */
  auth?: { type: string; header?: string; username?: string } | null;
  phases: GuardrailPhase[];
  action: "block" | "redact" | "flag";
  timeout_ms: number;
  fail_mode: "open" | "closed";
  enabled: boolean;
  order: number;
  created_at?: string;
  updated_at?: string;
}

/** Body of POST /api/guardrails/providers and PUT …/{id}. */
export interface GuardrailProviderInput {
  name: string;
  kind: GuardrailProvider["kind"];
  url: string;
  /** Bearer token / header value / basic password; stored sealed, never returned. */
  token?: string;
  header?: string;
  username?: string;
  phases: GuardrailPhase[];
  action: GuardrailProvider["action"];
  timeout_ms: number;
  fail_mode: GuardrailProvider["fail_mode"];
  enabled: boolean;
  order?: number;
}

/** One finding of the guardrail test box. */
export interface GuardrailTestFinding {
  kind: string;
  detail: string;
  count?: number;
  provider?: string;
}

/** Result of POST /api/guardrails/test. */
export interface GuardrailTestResult {
  action: "allow" | "redact" | "block" | "flag";
  text?: string;
  findings: GuardrailTestFinding[];
}

/** One tool an OpenAPI server serves. */
export interface OpenApiTool {
  name: string;
  description: string;
  method: string;
  path: string;
  risk: RiskClass;
  input_schema: Record<string, unknown>;
}

/** One OpenAPI-backed server: GET /api/openapi-servers[/{id}]. */
export interface OpenApiServer {
  id: string;
  name: string;
  description: string | null;
  status: string;
  kind: "openapi";
  base_url: string | null;
  spec_url: string | null;
  auth: { type: string; header?: string; username?: string };
  title: string;
  version: string;
  tools: OpenApiTool[];
  /** Only in list responses: number of generated tools. */
  tool_count?: number;
  tool_changes: number;
  submitter_id: string;
  created_at?: string;
  modified_at?: string;
}

/** Result of POST /api/openapi-servers/preview. */
export interface OpenApiPreview {
  title: string;
  version: string;
  base_url: string;
  spec_url: string | null;
  tools: OpenApiTool[];
}

/** Body of POST /api/openapi-servers. */
export interface OpenApiServerInput {
  name: string;
  description?: string;
  spec?: string;
  spec_url?: string;
  base_url?: string;
  auth?: {
    type: "none" | "bearer" | "header" | "basic";
    token?: string;
    header?: string;
    username?: string;
    password?: string;
  };
}

/** One pinned tool whose definition changed: GET /api/tool-changes. */
export interface ToolChange {
  id: string;
  server_id: string;
  server_name: string;
  tool_name: string;
  state: "ok" | "changed";
  hash: string;
  approved_hash: string;
  previous: { name: string; description: string; input_schema: unknown } | null;
  current: { name: string; description: string; input_schema: unknown } | null;
  approved_by: string | null;
  approved_at: string | null;
  first_seen_at: string;
  changed_at: string | null;
  rejected_by: string | null;
  rejected_at: string | null;
}

/** Gateway settings, extended in round 6. */
export interface GatewaySettings {
  kill_switch: boolean;
  require_registered_agents: boolean;
  /** What a call no policy decides: "legacy" (risk rules) or "deny". */
  policy_default?: "legacy" | "deny";
}
