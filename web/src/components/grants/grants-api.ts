import { api, ApiError } from "@/lib/api";
import { parseError } from "@/lib/utils";
import type { AgentAppDescriptor, Grant, GrantableAgent, UserLink } from "@/lib/types";

export const grantsPath = (id: string) => `/api/grants/${encodeURIComponent(id)}`;

export async function fetchMyGrants(): Promise<Grant[]> {
  const data = await api.get<{ grants?: Grant[] }>("/api/grants");
  return data.grants ?? [];
}

export async function fetchGrantableAgents(): Promise<GrantableAgent[]> {
  const data = await api.get<{ agents?: GrantableAgent[] }>("/api/grants/agents");
  return data.agents ?? [];
}

/** Revoke one of my grants. */
export function revokeGrant(id: string): Promise<void> {
  return api.del<void>(grantsPath(id));
}

export async function fetchMyLinks(): Promise<UserLink[]> {
  const data = await api.get<{ links?: UserLink[] }>("/api/links");
  return data.links ?? [];
}

/** One-time code the user sends to the agent in chat (AAP §7.7.2). */
export function createLinkCode(): Promise<{ code: string; expires_at: string }> {
  return api.post<{ code: string; expires_at: string }>("/api/links/code");
}

export function unlink(id: string): Promise<void> {
  return api.del<void>(`/api/links/${encodeURIComponent(id)}`);
}

/** Best effort; the endpoints card hides itself when the document is missing. */
export async function fetchAgentApp(): Promise<AgentAppDescriptor> {
  return api.get<AgentAppDescriptor>("/.well-known/agent-app.json");
}

const ERROR_MESSAGES: Record<string, string> = {
  grant_not_found: "This grant no longer exists.",
  agent_not_grantable: "This agent no longer accepts grants.",
  profile_not_owned: "Choose one of your own profiles.",
  risk_above_agent_max: "The risk ceiling is above the agent's maximum.",
  tool_not_allowed: "One of the selected tools is not offered by this agent.",
};

export function grantsError(error: unknown): string {
  if (error instanceof ApiError) return ERROR_MESSAGES[error.message] ?? error.message;
  return parseError(error);
}
