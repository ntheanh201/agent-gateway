import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { afterEach, describe, expect, it, vi } from "vitest";
import AgentsPage from "@/pages/agents/agents";
import AgentDetailPage from "@/pages/agents/detail";
import AgentNewPage from "@/pages/agents/new";
import type { Agent } from "@/lib/types";

const rbac = vi.hoisted(() => ({ admin: true }));

vi.mock("@/contexts/rbac", () => ({
  CAPABILITIES: { MANAGE_REGISTRY: "manage-registry" },
  useRBAC: () => ({ hasCapability: () => rbac.admin }),
}));
vi.mock("@/contexts/auth", () => ({
  useAuth: () => ({ user: { id: "user-1", email: "owner@example.com" } }),
}));

function jsonResponse(data: unknown, status = 200): Response {
  return {
    ok: status >= 200 && status < 300,
    status,
    json: async () => data,
    headers: new Headers(),
  } as unknown as Response;
}

const agent: Agent = {
  id: "agent-1",
  name: "Night Triage",
  purpose: "Triage incidents",
  owner: { id: "user-1", email: "owner@example.com" },
  profile: { id: "profile-1", name: "Ops" },
  status: "pending",
  max_risk: "write",
  allowed_tools: [],
  rate_per_minute: 60,
  calls_per_day: 1000,
  proposals_per_day: 50,
  oauth_client_ids: [],
  keys: [],
  usage: { calls_last_minute: 1, calls_today: 250, proposals_today: 5, blocked_today: 0 },
  created_at: new Date().toISOString(),
  updated_at: new Date().toISOString(),
};

type Handler = (method: string, url: string, body: unknown) => unknown;

function stubFetch(handler: Handler) {
  const mock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) =>
    jsonResponse(
      handler(
        init?.method ?? "GET",
        String(input),
        init?.body ? JSON.parse(String(init.body)) : undefined,
      ) ?? {},
    ),
  );
  vi.stubGlobal("fetch", mock);
  return mock;
}

function renderAt(path: string) {
  return render(
    <MemoryRouter initialEntries={[path]}>
      <Routes>
        <Route path="/agents" element={<AgentsPage />} />
        <Route path="/agents/new" element={<AgentNewPage />} />
        <Route path="/agents/:agentId" element={<AgentDetailPage />} />
      </Routes>
    </MemoryRouter>,
  );
}

afterEach(() => {
  rbac.admin = true;
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("Agents list", () => {
  it("shows usage and lets an admin approve a pending agent", async () => {
    const user = userEvent.setup();
    let status: Agent["status"] = "pending";
    const fetchMock = stubFetch((method, url) => {
      if (url === "/api/agents?scope=mine") return { agents: [{ ...agent, status }] };
      if (method === "POST" && url === "/api/agents/agent-1/approve") status = "active";
      if (url === "/api/gateway/settings") {
        return { kill_switch: false, require_registered_agents: false };
      }
      return {};
    });

    renderAt("/agents");

    const row = await screen.findByTestId("agent-agent-1");
    expect(within(row).getByText("Pending")).toBeInTheDocument();
    expect(within(row).getByText("250 / 1000")).toBeInTheDocument();
    expect(within(row).getByText("5 / 50")).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: "All agents" })).toBeInTheDocument();

    await user.click(within(row).getByRole("button", { name: "Approve" }));

    expect(await screen.findByText("Active")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Approve" })).not.toBeInTheDocument();
    expect(fetchMock.mock.calls.filter(([u]) => String(u).endsWith("/approve"))).toHaveLength(1);
  });

  it("turns the kill switch on only after confirmation", async () => {
    const user = userEvent.setup();
    const fetchMock = stubFetch((_method, url) => {
      if (url === "/api/gateway/settings") {
        return { kill_switch: false, require_registered_agents: true };
      }
      return { agents: [] };
    });
    const puts = () => fetchMock.mock.calls.filter(([, init]) => init?.method === "PUT");

    renderAt("/agents");

    const button = await screen.findByRole("button", { name: "Turn kill switch on" });
    await vi.waitFor(() => expect(button).toBeEnabled());
    await user.click(button);
    const dialog = await screen.findByRole("alertdialog");
    expect(within(dialog).getByText(/Every agent is blocked/)).toBeInTheDocument();
    expect(puts()).toHaveLength(0);

    await user.click(within(dialog).getByRole("button", { name: "Block all agents" }));

    expect(await screen.findByRole("button", { name: "Turn kill switch off" })).toBeInTheDocument();
    expect(JSON.parse(String(puts()[0][1]?.body))).toEqual({
      kill_switch: true,
      require_registered_agents: true,
    });
  });

  it("hides admin controls from other users", async () => {
    rbac.admin = false;
    const fetchMock = stubFetch(() => ({ agents: [agent] }));

    renderAt("/agents?scope=all");

    await screen.findByTestId("agent-agent-1");
    expect(screen.queryByText("Gateway controls")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Approve" })).not.toBeInTheDocument();
    expect(fetchMock.mock.calls.every(([u]) => String(u) === "/api/agents?scope=mine")).toBe(true);
  });
});

describe("Agent keys", () => {
  it("reveals a new key once with the Claude Code command", async () => {
    const user = userEvent.setup();
    const secret = "agt_full-secret-value";
    let keys: Agent["keys"] = [];
    stubFetch((method, url) => {
      if (method === "POST" && url === "/api/agents/agent-1/keys") {
        const created_at = new Date().toISOString();
        keys = [{ id: "key-1", prefix: "agt_full", created_at }];
        return { id: "key-1", prefix: "agt_full", key: secret, created_at };
      }
      if (url === "/api/agents/agent-1") return { ...agent, status: "active", keys };
      // Round-3 endpoints this page now fetches.
      if (url === "/api/agents/agent-1/llm") {
        return {
          enabled: false,
          models: [],
          budget_usd: null,
          budget_duration: "30d",
          rpm: null,
          tpm: null,
          key: null,
          usage: { requests_today: 0, tokens_today: 0, spend_today_usd: 0, spend_period_usd: 0 },
          recent_calls: [],
          public_base_url: null,
        };
      }
      if (url === "/api/aigw/status") {
        return { enabled: false, provider: "litellm", reachable: false, models: [], error: null };
      }
      return {};
    });

    renderAt("/agents/agent-1");

    await user.click(await screen.findByRole("button", { name: "Create key" }));

    expect(await screen.findByLabelText("Agent key")).toHaveTextContent(secret);
    expect(screen.getByLabelText("Claude Code command").textContent).toBe(
      `claude mcp add --transport http night-triage ${window.location.origin}/api/mcp/profile-1 --header "Authorization: Bearer ${secret}"`,
    );

    await user.click(screen.getByRole("button", { name: "Done, I saved it" }));

    expect(screen.queryByText(new RegExp(secret))).not.toBeInTheDocument();
    expect(screen.getByText("agt_full…")).toBeInTheDocument();
  });
});

describe("New agent", () => {
  it("sends prefixed tool names and refuses an empty selection", async () => {
    const user = userEvent.setup();
    const fetchMock = stubFetch((method, url, body) => {
      if (url === "/api/profiles") return { profiles: [{ id: "profile-1", name: "Ops" }] };
      if (url === "/api/profiles/profile-1") {
        return {
          profile: {
            id: "profile-1",
            name: "Ops",
            servers: [
              {
                id: "inst-1",
                name: "ops",
                server_name: "Network Ops",
                status: "active",
                allowed_tools: [
                  { name: "network_ops_get_metrics", enabled: true },
                  { name: "restart_service", enabled: false },
                ],
              },
            ],
          },
        };
      }
      if (method === "POST") return { ...agent, ...(body as object) };
      return {};
    });
    const posts = () => fetchMock.mock.calls.filter(([, init]) => init?.method === "POST");

    renderAt("/agents/new");

    await user.type(screen.getByLabelText("Name"), "Night Triage");
    await screen.findByRole("option", { name: "Ops" });
    await user.selectOptions(screen.getByLabelText("Profile"), "profile-1");
    await user.click(screen.getByLabelText("Only selected tools"));
    const tool = await screen.findByRole("checkbox", { name: "ops_get_metrics" });
    expect(screen.queryByRole("checkbox", { name: /restart_service/ })).not.toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Register agent" }));
    expect(screen.getByText(/Select at least one tool/)).toBeInTheDocument();
    expect(posts()).toHaveLength(0);

    await user.click(tool);
    await user.click(screen.getByRole("button", { name: "Register agent" }));

    expect(await screen.findByText("Waiting for admin approval")).toBeInTheDocument();
    expect(JSON.parse(String(posts()[0][1]?.body))).toMatchObject({
      profile_id: "profile-1",
      max_risk: "write",
      allowed_tools: ["ops_get_metrics"],
      rate_per_minute: 60,
      calls_per_day: 1000,
      proposals_per_day: 50,
    });
  });
});
