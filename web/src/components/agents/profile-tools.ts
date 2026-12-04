import type { Profile, ProfileServer } from "@/lib/types";

export interface AgentTool {
  /** Name as the agent sees it: `<installation>_<upstream tool>`. */
  name: string;
  installation: string;
  description?: string;
}

function stripOnce(name: string, prefixes: string[]): string {
  const prefix = prefixes.find((p) => name.startsWith(p) && name.length > p.length);
  return prefix ? name.slice(prefix.length) : name;
}

/**
 * Tools an MCP session of this profile exposes. Stored tool names may carry the
 * server-name or installation-name prefix (see enabledToolSet in profilemcp).
 */
export function profileTools(profile: Profile): AgentTool[] {
  const tools = new Map<string, AgentTool>();
  for (const server of (profile.servers ?? []) as ProfileServer[]) {
    if (server.status !== "active") continue;
    const serverPrefix = `${(server.server_name ?? "").toLowerCase().trim().split(/\s+/).join("_")}_`;
    for (const tool of server.allowed_tools ?? []) {
      if (!tool.enabled || !tool.name) continue;
      const upstream = stripOnce(tool.name, [serverPrefix, `${server.name}_`]);
      const name = `${server.name}_${upstream}`;
      tools.set(name, { name, installation: server.name, description: tool.description });
    }
  }
  return [...tools.values()].sort((a, b) => a.name.localeCompare(b.name));
}
