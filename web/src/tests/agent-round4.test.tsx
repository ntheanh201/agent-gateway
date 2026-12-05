import type { ReactNode } from "react";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { afterEach, describe, expect, it, vi } from "vitest";
import AgentsPage from "@/pages/agents/agents";
import AgentDetailPage from "@/pages/agents/detail";
import AgentNewPage from "@/pages/agents/new";
import { DiscoverPage } from "@/pages/discover/discover";
import { ProposalCard } from "@/components/gateway/proposal-card";
import type { Agent, Proposal } from "@/lib/types";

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
  } as unknown as Response;
}

type Handler = (method: string, url: string, body: unknown) => unknown;

function stubFetch(handler: Handler) {
  const mock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const raw = handler(
      (init?.method ?? "GET").toUpperCase(),
      String(input),
      init?.body ? JSON.parse(String(init.body)) : undefined,
    );
    // Handlers may return a payload object or an already-built Response.
    const data =
      raw && typeof (raw as Response).json === "function"
        ? await (raw as Response).json()
        : ((raw as object) ?? {});
    return jsonResponse(data);
  });
  vi.stubGlobal("fetch", mock);
  return mock;
}

function renderAt(path: string, routes: Record<string, ReactNode>) {
  return render(
    <MemoryRouter initialEntries={[path]}>
      <Routes>
        {Object.entries(routes).map(([route, element]) => (
          <Route key={route} path={route} element={element} />
        ))}
      </Routes>
    </MemoryRouter>,
  );
}

const agent: Agent = {
  id: "agent-1",
  name: "Night Triage",
  purpose: "Triage incidents",
  owner: { id: "user-1", email: "owner@example.com" },
  profile: { id: "profile-1", name: "Ops" },
  status: "active",
  max_risk: "write",
  allowed_tools: [],
  rate_per_minute: 60,
  calls_per_day: 1000,
  proposals_per_day: 50,
  oauth_client_ids: [],
  keys: [],
  usage: { calls_last_minute: 0, calls_today: 0, proposals_today: 0, blocked_today: 0 },
  audience: "users",
  discoverable: true,
  grants_count: 1,
  created_at: new Date().toISOString(),
  updated_at: new Date().toISOString(),
};

const llmStub = {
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

afterEach(() => {
  rbac.admin = true;
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("Agent form audience", () => {
  it("sends audience and discoverable and explains the choice", async () => {
    const user = userEvent.setup();
    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      const method = init?.method ?? "GET";
      if (url === "/api/profiles")
        return jsonResponse({ profiles: [{ id: "profile-1", name: "Ops" }] });
      if (url === "/api/profiles/profile-1") {
        return jsonResponse({
          profile: {
            id: "profile-1",
            name: "Ops",
            servers: [
              {
                id: "inst-1",
                name: "ops",
                status: "active",
                allowed_tools: [{ name: "ops_get_metrics", enabled: true }],
              },
            ],
          },
        });
      }
      if (method === "POST") return jsonResponse({ ...agent, ...JSON.parse(String(init?.body)) });
      if (url === "/api/aigw/status" || url === "/api/aigw/connections") {
        return jsonResponse({ enabled: false, reachable: false, models: [], connections: [] });
      }
      return jsonResponse({});
    });
    vi.stubGlobal("fetch", fetchMock);

    renderAt("/agents/new", { "/agents/new": <AgentNewPage /> });

    await user.type(screen.getByLabelText("Name"), "Field Reporter");
    await user.selectOptions(screen.getByLabelText("Profile"), "profile-1");
    await user.selectOptions(screen.getByLabelText("Audience"), "users");

    expect(
      screen.getByText(/Any user can connect the agent from the Connected agents page/),
    ).toBeInTheDocument();

    await user.click(screen.getByLabelText("Discoverable in the catalog"));
    await user.click(screen.getByRole("button", { name: "Register agent" }));

    expect(await screen.findByText("Waiting for admin approval")).toBeInTheDocument();
    const post = fetchMock.mock.calls.find(([, init]) => init?.method === "POST");
    expect(JSON.parse(String(post?.[1]?.body))).toMatchObject({
      audience: "users",
      discoverable: true,
    });
  });

  it("defaults to Only me with its explanation and disables discoverable", async () => {
    const user = userEvent.setup();
    stubFetch((_method, url) => {
      if (url === "/api/profiles")
        return jsonResponse({ profiles: [{ id: "profile-1", name: "Ops" }] });
      return jsonResponse({});
    });

    renderAt("/agents/new", { "/agents/new": <AgentNewPage /> });

    await user.type(screen.getByLabelText("Name"), "Solo Bot");
    await screen.findByRole("option", { name: "Ops" });
    expect(screen.getByLabelText("Discoverable in the catalog")).toBeDisabled();
    expect(screen.getByText(/The agent acts only for you/)).toBeInTheDocument();
  });
});

describe("Agent detail round 4", () => {
  it("shows presence chip, grants table and AAP endpoints for a users agent", async () => {
    stubFetch((_method, url) => {
      if (url === "/api/agents/agent-1") return jsonResponse(agent);
      if (url === "/api/agents/agent-1/presence") {
        return jsonResponse({ online: true, missed_acks: 2, open_streams: 1, last_seen: null });
      }
      if (url === "/api/agents/agent-1/grants") {
        return jsonResponse({
          grants: [
            {
              id: "grant-1",
              agent_id: "agent-1",
              user_id: "user-2",
              user_email: "shift.lead@example.com",
              profile_id: "profile-2",
              profile_name: "Shift Ops",
              max_risk: "read",
              allowed_tools: [],
              created_at: new Date().toISOString(),
              last_used_at: null,
              revoked_at: null,
            },
          ],
        });
      }
      if (url === "/.well-known/agent-app.json") {
        return jsonResponse({
          aap_version: "0.1",
          openapi_url: "/agent/v1/openapi.json",
          events_url: "/agent/v1/events/stream",
          mcp_url: "/agent/v1/mcp",
        });
      }
      if (url === "/api/agents/agent-1/llm") return jsonResponse(llmStub);
      if (url === "/api/aigw/status" || url === "/api/aigw/connections") {
        return jsonResponse({ enabled: false, reachable: false, models: [], connections: [] });
      }
      // Agent detail also polls the activity tables and the oauth client list.
      if (url.startsWith("/api/gateway/events")) return jsonResponse({ events: [] });
      if (url.startsWith("/api/gateway/proposals")) return jsonResponse({ proposals: [] });
      if (url === "/api/oauth/clients") return jsonResponse({ clients: [] });
      return jsonResponse({});
    });

    renderAt("/agents/agent-1", { "/agents/:agentId": <AgentDetailPage /> });

    expect(await screen.findByTestId("presence-label")).toHaveTextContent("Online");
    expect(screen.getByText("2 missed")).toBeInTheDocument();
    expect(await screen.findByText("shift.lead@example.com")).toBeInTheDocument();
    expect(screen.getByText("Shift Ops")).toBeInTheDocument();
    expect(screen.getByLabelText("MCP endpoint")).toHaveTextContent(
      `${window.location.origin}/agent/v1/mcp`,
    );
    expect(screen.getByLabelText("Event stream")).toHaveTextContent(
      `${window.location.origin}/agent/v1/events/stream`,
    );
  });

  it("shows offline presence and the audience in the identity card", async () => {
    stubFetch((_method, url) => {
      if (url === "/api/agents/agent-1") return jsonResponse(agent);
      if (url === "/api/agents/agent-1/presence") {
        return jsonResponse({ online: false, missed_acks: 0, open_streams: 0, last_seen: null });
      }
      if (url === "/api/agents/agent-1/grants") return jsonResponse({ grants: [] });
      if (url === "/.well-known/agent-app.json") return jsonResponse({});
      if (url === "/api/agents/agent-1/llm") return jsonResponse(llmStub);
      if (url === "/api/aigw/status" || url === "/api/aigw/connections") {
        return jsonResponse({ enabled: false, reachable: false, models: [], connections: [] });
      }
      if (url.startsWith("/api/gateway/events")) return jsonResponse({ events: [] });
      if (url.startsWith("/api/gateway/proposals")) return jsonResponse({ proposals: [] });
      if (url === "/api/oauth/clients") return jsonResponse({ clients: [] });
      return jsonResponse({});
    });

    renderAt("/agents/agent-1", { "/agents/:agentId": <AgentDetailPage /> });

    expect(await screen.findByTestId("presence-label")).toHaveTextContent("Offline");
    expect(await screen.findByText("Users who grant it")).toBeInTheDocument();
    expect(screen.getByText(/listed in the catalog/)).toBeInTheDocument();
    // Empty grants table for a users agent with no grants yet.
    expect(screen.getByText("No user has granted this agent yet.")).toBeInTheDocument();
  });
});

describe("Approvals acting user", () => {
  const proposal: Proposal = {
    id: "prop-1",
    profile_id: "profile-2",
    agent_id: "agent-1",
    agent_name: "Night Triage",
    tool_name: "ops_restart_service",
    upstream_tool: "restart_service",
    arguments: { service: "B7" },
    risk: "write",
    effect: "Restart service B7.",
    effect_generic: false,
    state: "pending",
    created_at: new Date().toISOString(),
    expires_at: new Date(Date.now() + 600_000).toISOString(),
    approval_url: "/approvals/prop-1",
    acting_user: { id: "user-2", email: "shift.lead@example.com" },
  };

  it('shows "for <acting user>" when it differs from the agent owner', async () => {
    render(
      <MemoryRouter>
        <ProposalCard proposal={proposal} onDecided={() => {}} />
      </MemoryRouter>,
    );
    const line = await screen.findByTestId("acting-user");
    expect(line).toHaveTextContent("for acting user");
    expect(line).toHaveTextContent("shift.lead@example.com");
  });

  it("hides the line for owner proposals", () => {
    render(
      <MemoryRouter>
        <ProposalCard proposal={{ ...proposal, acting_user: null }} onDecided={() => {}} />
      </MemoryRouter>,
    );
    expect(screen.queryByTestId("acting-user")).not.toBeInTheDocument();
  });
});

describe("Discover agent cards", () => {
  it("renders agent-card entries with an Agent badge and a connect link", async () => {
    stubFetch((_method, url) => {
      if (url === "/api/ard/search") {
        return jsonResponse({
          results: [
            {
              identifier: "urn:air:relay.example:agent:field-reporter",
              displayName: "Field Reporter",
              type: "application/agent-card+json",
              url: `${window.location.origin}/api/ard/agents/agent-1/card`,
              score: 80,
              source: "local",
              description: "Summarises field reports",
              capabilities: ["read", "write"],
            },
            {
              identifier: "urn:air:relay.example:server:ops",
              displayName: "Ops server",
              type: "application/mcp-server-card+json",
              url: `${window.location.origin}/api/ard/servers/srv-1/card`,
              score: 70,
              source: "local",
            },
          ],
          referrals: [],
          pageToken: "",
        });
      }
      if (url === "/api/ard/servers/srv-1/card") {
        return jsonResponse({
          name: "Ops server",
          description: "Ops tools",
          transport: "http",
          capabilities: ["tools"],
          representative_queries: [],
        });
      }
      return jsonResponse({});
    });

    renderAt("/discover", { "/discover": <DiscoverPage /> });

    const user = userEvent.setup();
    await user.type(screen.getByLabelText("What do you need to do?"), "field reports");
    await user.click(screen.getByRole("button", { name: "Search" }));

    expect(await screen.findByText("Field Reporter")).toBeInTheDocument();
    expect(await screen.findByText("Agent")).toBeInTheDocument();
    expect(await screen.findByText("Ops tools")).toBeInTheDocument();
    const connect = await screen.findByRole("link", { name: "Connect agent" });
    expect(connect.getAttribute("href")).toBe("/grants?agent=agent-1");
  });
});

describe("Agents list audience column", () => {
  it("keeps the round-3 list working with audience agents", async () => {
    stubFetch((_method, url) => {
      if (url === "/api/agents?scope=mine") return jsonResponse({ agents: [agent] });
      if (url === "/api/gateway/settings") {
        return jsonResponse({ kill_switch: false, require_registered_agents: false });
      }
      return jsonResponse({});
    });

    renderAt("/agents", { "/agents": <AgentsPage /> });

    const row = await screen.findByTestId("agent-agent-1");
    expect(within(row).getByText("Night Triage")).toBeInTheDocument();
    expect(within(row).getByText("Active")).toBeInTheDocument();
  });
});
