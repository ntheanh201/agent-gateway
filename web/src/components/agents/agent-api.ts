import { api, ApiError } from "@/lib/api";
import { parseError } from "@/lib/utils";
import type { Agent } from "@/lib/types";

export const agentPath = (id: string) => `/api/agents/${encodeURIComponent(id)}`;

export type AgentAction = "approve" | "suspend" | "resume" | "revoke";

export function runAgentAction(id: string, action: AgentAction): Promise<Agent> {
  return api.post<Agent>(`${agentPath(id)}/${action}`);
}

const ERROR_MESSAGES: Record<string, string> = {
  requires_human_session:
    "This change requires a signed-in browser session. Sign in and try again.",
  agent_name_taken: "Another agent already uses this name.",
  agent_revoked: "This agent is revoked and cannot be changed.",
  invalid_status: "The agent's status changed and no longer allows this action.",
  only_the_owner: "Only the agent's owner can do this.",
  too_many_active_keys: "Two keys are already active. Revoke one first.",
  oauth_client_already_bound: "This client is already bound to another of your agents.",
  oauth_client_not_authorized: "You have not authorized this OAuth client.",
};

export function agentError(error: unknown): string {
  if (error instanceof ApiError) return ERROR_MESSAGES[error.message] ?? error.message;
  return parseError(error);
}

/** Pending agents, and suspended ones that were never approved, wait for an admin. */
export function needsApproval(agent: Agent): boolean {
  return agent.status === "pending" || (agent.status === "suspended" && !agent.approved_at);
}

/** Keys that still authenticate: not revoked and not past their expiry. */
export function isKeyActive(key: { revoked_at?: string | null; expires_at?: string | null }) {
  if (key.revoked_at) return false;
  return !key.expires_at || new Date(key.expires_at).getTime() > Date.now();
}
