import type { ReactNode } from "react";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { describe, expect, it, vi, beforeEach, afterEach } from "vitest";
import GatewayMapPage from "@/pages/gateway/map";
import TraceListPage from "@/pages/gateway/traces";
import TraceDetailPage from "@/pages/gateway/trace-detail";
import AgentNewPage from "@/pages/agents/new";
import AgentDetailPage from "@/pages/agents/detail";
import { layoutMap, edgeWidth, worstDecision } from "@/components/map/layout";
import { buildSpanTree, flattenSpanTree } from "@/components/traces/span-tree";
import type { Agent, GatewayGraph, GatewayTrace, TraceList, AgentA2a } from "@/lib/types";

vi.mock("@/contexts/rbac", () => ({
  CAPABILITIES: { MANAGE_REGISTRY: "manage-registry" },
  useRBAC: () => ({ hasCapability: () => true }),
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

/** One recorded fetch: method, URL, parsed JSON body (or undefined). */
export type RecordedCall = [method: string, url: string, body: unknown];

function stubFetch(handler: Handler) {
  const calls: RecordedCall[] = [];
  const mock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    let body: unknown;
    if (typeof init?.body === "string") {
      try {
        body = JSON.parse(init.body);
      } catch {
        body = init.body;
      }
    }
    calls.push([(init?.method ?? "GET").toUpperCase(), String(input), body]);
    const raw = handler((init?.method ?? "GET").toUpperCase(), String(input), body);
    const data =
      raw && typeof (raw as Response).json === "function"
        ? await (raw as Response).json()
        : ((raw as object) ?? {});
    return jsonResponse(data);
  });
  vi.stubGlobal("fetch", mock);
  return { mock, calls };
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

// ---------------------------------------------------------------------------
// Fixtures
// ---------------------------------------------------------------------------

const graph: GatewayGraph = {
  window: "24h",
  nodes: [
    {
      id: "agent:11111111-1111-1111-1111-111111111111",
      kind: "agent",
      label: "Night Triage",
      status: "active",
      team: "Ops",
      governed: true,
      meta: { agent_id: "11111111-1111-1111-1111-111111111111", mine: true },
    },
    {
      id: "agent:22222222-2222-2222-2222-222222222222",
      kind: "external_agent",
      label: "Capacity Planner",
      status: "active",
      team: "Capacity",
      governed: true,
      meta: { agent_id: "22222222-2222-2222-2222-222222222222", mine: true },
    },
    {
      id: "server:ops",
      kind: "mcp_server",
      label: "ops",
      governed: true,
      meta: {},
    },
    {
      id: "tool:ops/list_incidents",
      kind: "tool",
      label: "list_incidents",
      governed: true,
      meta: { server: "ops" },
    },
    {
      id: "aigw:conn-1",
      kind: "aigw",
      label: "Company AIGW",
      governed: true,
      meta: { connection_id: "conn-1" },
    },
    {
      id: "model:conn-1/gpt-4o-mini",
      kind: "model",
      label: "gpt-4o-mini",
      governed: true,
      meta: { connection_id: "conn-1" },
    },
    {
      id: "llm:https://mock-llm:8824",
      kind: "llm_endpoint",
      label: "mock-llm",
      governed: false,
      meta: { endpoint: "https://mock-llm:8824" },
    },
  ],
  edges: [
    {
      id: "a2a:agent:1111>agent:2222",
      source: "agent:11111111-1111-1111-1111-111111111111",
      target: "agent:22222222-2222-2222-2222-222222222222",
      kind: "a2a",
      calls: 12,
      allowed: 10,
      proposals: 0,
      blocked: 2,
      rate_limited: 0,
      errors: 0,
      tokens: 0,
      spend_usd: 0,
      p50_ms: 120,
      governed: true,
    },
    {
      id: "mcp:agent:1111>server:ops",
      source: "agent:11111111-1111-1111-1111-111111111111",
      target: "server:ops",
      kind: "mcp",
      calls: 40,
      allowed: 38,
      proposals: 2,
      blocked: 0,
      rate_limited: 0,
      errors: 0,
      tokens: 0,
      spend_usd: 0,
      p50_ms: 30,
      governed: true,
    },
    {
      id: "mcp:server:ops>tool:ops/list_incidents",
      source: "server:ops",
      target: "tool:ops/list_incidents",
      kind: "mcp",
      calls: 40,
      allowed: 40,
      proposals: 0,
      blocked: 0,
      rate_limited: 0,
      errors: 0,
      tokens: 0,
      spend_usd: 0,
      p50_ms: 20,
      governed: true,
    },
    {
      id: "llm:agent:1111>aigw:conn-1",
      source: "agent:11111111-1111-1111-1111-111111111111",
      target: "aigw:conn-1",
      kind: "llm",
      calls: 8,
      allowed: 8,
      proposals: 0,
      blocked: 0,
      rate_limited: 0,
      errors: 0,
      tokens: 900,
      spend_usd: 0.02,
      p50_ms: 400,
      governed: true,
    },
    {
      id: "llm:aigw:conn-1>model:conn-1/gpt-4o-mini",
      source: "aigw:conn-1",
      target: "model:conn-1/gpt-4o-mini",
      kind: "llm",
      calls: 8,
      allowed: 8,
      proposals: 0,
      blocked: 0,
      rate_limited: 0,
      errors: 0,
      tokens: 900,
      spend_usd: 0.02,
      p50_ms: 380,
      governed: true,
    },
    {
      id: "declared:agent:2222>llm:https://mock-llm:8824",
      source: "agent:22222222-2222-2222-2222-222222222222",
      target: "llm:https://mock-llm:8824",
      kind: "declared",
      calls: 0,
      allowed: 0,
      proposals: 0,
      blocked: 0,
      rate_limited: 0,
      errors: 0,
      tokens: 0,
      spend_usd: 0,
      p50_ms: null,
      governed: false,
      meta: { type: "llm", via: "direct" },
    },
  ],
};

const traceSummary = {
  trace_id: "t".repeat(32),
  started_at: new Date(Date.now() - 60_000).toISOString(),
  duration_ms: 900,
  root: { kind: "a2a", name: "Night Triage → Capacity Planner" },
  agents: ["Night Triage", "Capacity Planner"],
  spans: 5,
  a2a_calls: 1,
  tool_calls: 2,
  llm_calls: 1,
  proposals: 1,
  blocked: 1,
  errors: 0,
};

const traces: TraceList = { traces: [traceSummary] };

const spans: GatewayTrace["spans"] = [
  {
    span_id: "aaaa",
    parent_span_id: null,
    kind: "a2a",
    name: "SendMessage",
    caller: "Night Triage",
    target: "Capacity Planner",
    started_at: new Date(Date.now() - 900).toISOString(),
    duration_ms: 900,
    status: "completed",
    decision: "allowed",
    risk: null,
    tokens: null,
    spend_usd: null,
    findings: [],
    ref: { type: "a2a_call", id: "c1" },
  },
  {
    span_id: "bbbb",
    parent_span_id: "aaaa",
    kind: "tool",
    name: "ops_list_incidents",
    caller: "Capacity Planner",
    target: "ops",
    started_at: new Date(Date.now() - 700).toISOString(),
    duration_ms: 300,
    status: "allowed",
    decision: "allowed",
    risk: "read",
    tokens: null,
    spend_usd: null,
    findings: [],
    ref: { type: "gateway_event", id: "e1" },
  },
  {
    span_id: "cccc",
    parent_span_id: "aaaa",
    kind: "llm",
    name: "gpt-4o-mini",
    caller: "Capacity Planner",
    target: "AIGW",
    started_at: new Date(Date.now() - 650).toISOString(),
    duration_ms: 250,
    status: "success",
    decision: "allowed",
    risk: null,
    tokens: 150,
    spend_usd: 0.003,
    findings: [],
    ref: { type: "llm_call", id: "r1" },
  },
  {
    span_id: "dddd",
    parent_span_id: "aaaa",
    kind: "proposal",
    name: "ops_restart_service",
    caller: "Night Triage",
    target: "ops",
    started_at: new Date(Date.now() - 500).toISOString(),
    duration_ms: 400,
    status: "blocked",
    decision: "blocked",
    risk: "destructive",
    tokens: null,
    spend_usd: null,
    findings: [{ kind: "secret", detail: "bearer token in arguments" }],
    ref: { type: "proposal", id: "p1" },
  },
  {
    span_id: "eeee",
    parent_span_id: "dddd",
    kind: "execution",
    name: "ops_restart_service",
    caller: "Night Triage",
    target: "ops",
    started_at: new Date(Date.now() - 300).toISOString(),
    duration_ms: 150,
    status: "executed",
    decision: "executed",
    risk: "destructive",
    tokens: null,
    spend_usd: null,
    findings: [],
    ref: { type: "gateway_event", id: "e2" },
  },
];

const externalAgent: Agent = {
  id: "22222222-2222-2222-2222-222222222222",
  name: "Capacity Planner",
  purpose: "Plan capacity",
  owner: { id: "user-1", email: "owner@example.com" },
  profile: null,
  status: "active",
  max_risk: "read",
  allowed_tools: [],
  kind: "external",
  team: "Capacity",
  framework: "a2a-sdk",
  endpoint_url: "http://127.0.0.1:8831",
  card_url: null,
  agent_card: {
    name: "Capacity Planner",
    description: "Answers capacity questions",
    version: "1.0.0",
    supportedInterfaces: [
      { url: "http://127.0.0.1:8831", protocolBinding: "JSONRPC", protocolVersion: "1.0" },
    ],
    capabilities: { streaming: true },
    skills: [
      { id: "capacity", name: "Capacity questions", description: "Answers metric capacity" },
    ],
  },
  card_fetched_at: new Date().toISOString(),
  card_error: null,
  prompt_summary: "Answers capacity questions from metrics.",
  declared: {
    llm: [{ name: "mock", model: "gpt-4o-mini", endpoint: "https://mock-llm:8824", via: "direct" }],
    mcp: [],
  },
  upstream_auth: { type: "bearer" },
  a2a_callers: "allowlist",
  gateway_url: "http://console.local/a2a/planner-agent",
  rate_per_minute: 60,
  calls_per_day: 1000,
  proposals_per_day: 50,
  oauth_client_ids: [],
  keys: [],
  audience: "owner",
  usage: { calls_last_minute: 0, calls_today: 0, proposals_today: 0, blocked_today: 0 },
  created_at: new Date().toISOString(),
  updated_at: new Date().toISOString(),
};

const a2aSettings: AgentA2a = {
  callers: "allowlist",
  allow: [
    {
      id: "11111111-1111-1111-1111-111111111111",
      name: "Night Triage",
      team: "Ops",
      status: "active",
    },
  ],
  candidates: [
    {
      id: "33333333-3333-3333-3333-333333333333",
      name: "Other Agent",
      team: null,
      status: "active",
    },
  ],
  gateway_url: "http://console.local/a2a/planner-agent",
  card: { name: "Capacity Planner" },
};

beforeEach(() => {
  stubFetch(() => ({}));
});

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

// ---------------------------------------------------------------------------
// Layout unit tests
// ---------------------------------------------------------------------------

describe("map layout", () => {
  it("places agents, servers, aigw and models in the expected columns", () => {
    const layout = layoutMap(graph.nodes, graph.edges);
    const byId = new Map(layout.nodes.map((n) => [n.id, n]));
    expect(byId.get("server:ops")?.column).toBe(1);
    expect(byId.get("aigw:conn-1")?.column).toBe(2);
    expect(byId.get("model:conn-1/gpt-4o-mini")?.column).toBe(3);
    expect(byId.get("agent:11111111-1111-1111-1111-111111111111")?.column).toBe(0);
  });

  it("draws a2a edges as curves inside the agent column", () => {
    const layout = layoutMap(graph.nodes, graph.edges);
    const a2a = layout.edges.find((e) => e.kind === "a2a");
    expect(a2a?.a2a).toBe(true);
    const cross = layout.edges.find((e) => e.kind === "mcp");
    expect(cross?.a2a).toBe(false);
  });

  it("widens edges by calls on a log scale and colours by worst decision", () => {
    expect(edgeWidth(0)).toBeLessThan(edgeWidth(10));
    expect(edgeWidth(1000)).toBeGreaterThan(edgeWidth(10));
    expect(worstDecision(graph.edges[0])).toBe("blocked");
    const proposalEdge = {
      ...graph.edges[0],
      blocked: 0,
      rate_limited: 0,
      proposals: 3,
      allowed: 4,
    };
    expect(worstDecision(proposalEdge)).toBe("proposal");
  });

  it("keeps positions unique and inside the canvas with ~30 nodes", () => {
    const nodes = [...graph.nodes];
    for (let i = 0; i < 24; i++) {
      nodes.push({
        id: `agent:${String(i).padStart(8, "0")}`,
        kind: i % 2 ? "agent" : "external_agent",
        label: `Agent ${i}`,
        governed: true,
        meta: {},
      });
    }
    const layout = layoutMap(nodes, graph.edges);
    const positions = new Set(layout.nodes.map((n) => `${n.x},${n.y}`));
    expect(positions.size).toBe(layout.nodes.length);
    for (const node of layout.nodes) {
      expect(node.x).toBeGreaterThanOrEqual(0);
      expect(node.y).toBeGreaterThanOrEqual(0);
      expect(node.x).toBeLessThan(layout.width);
      expect(node.y).toBeLessThan(layout.height);
    }
  });
});

// ---------------------------------------------------------------------------
// Map page
// ---------------------------------------------------------------------------

describe("gateway map page", () => {
  it("renders nodes and the legend, and opens the edge side panel on click", async () => {
    const user = userEvent.setup();
    stubFetch((method, url) => {
      if (method === "GET" && url.startsWith("/api/gateway/graph")) return graph;
      return {};
    });
    renderAt("/gateway/map", { "/gateway/map": <GatewayMapPage /> });

    await waitFor(() => expect(screen.getByTestId("agent-map-svg")).toBeInTheDocument());
    expect(screen.getByTestId("map-node-server:ops")).toBeInTheDocument();
    expect(screen.getByText("declared, not governed")).toBeInTheDocument();

    await user.click(screen.getByTestId(`map-edge-${graph.edges[0].id}`));
    const panel = await screen.findByTestId("map-side-panel");
    expect(
      within(panel).getByText(
        (_, element) => element?.textContent === "Night Triage → Capacity Planner",
      ),
    ).toBeInTheDocument();
    expect(within(panel).getByText("blocked")).toBeInTheDocument();
    expect(within(panel).getByRole("link", { name: "View traces" })).toHaveAttribute(
      "href",
      expect.stringContaining("/gateway/traces"),
    );
  });

  it("hides declared edges when only governed routes are requested", async () => {
    const user = userEvent.setup();
    stubFetch((method, url) => {
      if (method === "GET" && url.startsWith("/api/gateway/graph")) return graph;
      return {};
    });
    renderAt("/gateway/map", { "/gateway/map": <GatewayMapPage /> });
    await waitFor(() => expect(screen.getByTestId("agent-map-svg")).toBeInTheDocument());

    await user.click(screen.getByLabelText("Only governed"));
    await waitFor(() =>
      expect(screen.queryByTestId("map-node-llm:https://mock-llm:8824")).not.toBeInTheDocument(),
    );
    // The measured edges remain.
    expect(screen.getByTestId("map-node-server:ops")).toBeInTheDocument();
  });
});

// ---------------------------------------------------------------------------
// Traces
// ---------------------------------------------------------------------------

describe("span tree", () => {
  it("nests children under parents and shows orphan spans as roots", () => {
    const tree = buildSpanTree(spans);
    expect(tree).toHaveLength(1);
    expect(tree[0].span.span_id).toBe("aaaa");
    expect(tree[0].children.map((c) => c.span.span_id)).toEqual(["bbbb", "cccc", "dddd"]);
    const rows = flattenSpanTree(tree);
    expect(rows.map((r) => r.node.span.span_id)).toEqual(["aaaa", "bbbb", "cccc", "dddd", "eeee"]);
    expect(rows[4].depth).toBe(2); // execution under proposal
  });
});

describe("traces list page", () => {
  it("lists traces with counts and applies the has-proposal filter", async () => {
    const user = userEvent.setup();
    stubFetch((method, url) => {
      if (method === "GET" && url.startsWith("/api/gateway/traces")) return traces;
      if (method === "GET" && url.startsWith("/api/agents")) return { agents: [] };
      return {};
    });
    renderAt("/gateway/traces", { "/gateway/traces": <TraceListPage /> });

    await waitFor(() =>
      expect(screen.getByText("Night Triage → Capacity Planner")).toBeInTheDocument(),
    );
    expect(screen.getByText("1 blocked")).toBeInTheDocument();

    await user.selectOptions(screen.getByLabelText("Only traces with"), "proposal");
    await waitFor(() =>
      expect(screen.getByText("Night Triage → Capacity Planner")).toBeInTheDocument(),
    );

    await user.selectOptions(screen.getByLabelText("Only traces with"), "blocked");
    await waitFor(() =>
      expect(screen.getByText("Night Triage → Capacity Planner")).toBeInTheDocument(),
    );
  });

  it("shows the empty state when the window has no traces", async () => {
    stubFetch((method, url) => {
      if (method === "GET" && url.startsWith("/api/gateway/traces")) return { traces: [] };
      if (method === "GET" && url.startsWith("/api/agents")) return { agents: [] };
      return {};
    });
    renderAt("/gateway/traces", { "/gateway/traces": <TraceListPage /> });
    await waitFor(() => expect(screen.getByText("No traces in this window")).toBeInTheDocument());
  });
});

describe("trace detail page", () => {
  it("renders the waterfall with indented spans and opens span details", async () => {
    const user = userEvent.setup();
    const trace: GatewayTrace = { trace_id: "t".repeat(32), spans };
    stubFetch((method, url) => {
      if (method === "GET" && url.includes("/api/gateway/traces/")) return trace;
      return {};
    });
    renderAt("/gateway/traces/tttt", { "/gateway/traces/:traceId": <TraceDetailPage /> });

    await waitFor(() => expect(screen.getByTestId("trace-waterfall")).toBeInTheDocument());
    expect(screen.getByTestId("trace-span-eeee")).toBeInTheDocument(); // nested execution row
    expect(screen.getAllByText("ops_restart_service").length).toBeGreaterThanOrEqual(2);
    expect(screen.getByText("secret")).toBeInTheDocument(); // findings chip

    await user.click(screen.getByTestId("trace-span-dddd"));
    const details = screen.getByTestId("span-details");
    expect(within(details).getByText(/bearer token in arguments/i)).toBeInTheDocument();
    expect(within(details).getByRole("link", { name: "Open approval" })).toHaveAttribute(
      "href",
      "/approvals/p1",
    );
  });
});

// ---------------------------------------------------------------------------
// External agents
// ---------------------------------------------------------------------------

describe("external agent registration", () => {
  it("creates an external agent with endpoint, team, declared deps and token", async () => {
    const user = userEvent.setup();
    const fetchMock = stubFetch((method, url, body) => {
      if (method === "POST" && url === "/api/agents") {
        return {
          ...externalAgent,
          id: "22222222-2222-2222-2222-222222222222",
          name: (body as { name: string }).name,
          status: "pending",
          agent_card: null,
          card_fetched_at: null,
        };
      }
      return {};
    });
    renderAt("/agents/new", { "/agents/new": <AgentNewPage /> });

    await user.type(screen.getByLabelText("Name"), "Capacity Planner");
    await user.click(screen.getByLabelText("External"));
    await user.type(screen.getByLabelText("Team"), "Capacity");
    await user.type(screen.getByLabelText("A2A endpoint URL"), "http://127.0.0.1:8831");
    await user.type(screen.getByLabelText("Upstream bearer token (write-only)"), "sekrit-token");
    await user.click(screen.getByRole("button", { name: "Register agent" }));

    await waitFor(() =>
      expect(fetchMock.calls.some(([, url]) => url === "/api/agents")).toBe(true),
    );
    const create = fetchMock.calls.find(([, url]) => url === "/api/agents");
    expect(create).toBeTruthy();
    const [method, , rawBody] = create as [string, string, unknown]; // the test built this body
    expect(method).toBe("POST");
    const body = rawBody as Record<string, unknown>;
    expect(body).toMatchObject({
      name: "Capacity Planner",
      kind: "external",
      team: "Capacity",
      endpoint_url: "http://127.0.0.1:8831",
      upstream_auth: { type: "bearer", token: "sekrit-token" },
    });
    // External agents send no profile.
    expect(body.profile_id).toBeUndefined();
  });

  it("requires the A2A endpoint for external agents", async () => {
    const user = userEvent.setup();
    const fetchMock = stubFetch(() => externalAgent);
    renderAt("/agents/new", { "/agents/new": <AgentNewPage /> });

    await user.type(screen.getByLabelText("Name"), "No endpoint");
    await user.click(screen.getByLabelText("External"));
    await user.click(screen.getByRole("button", { name: "Register agent" }));

    expect(
      await screen.findByText("Give the external agent's A2A endpoint URL."),
    ).toBeInTheDocument();
    expect(fetchMock.calls.some(([, url]) => url === "/api/agents")).toBe(false);
  });
});

describe("external agent detail", () => {
  it("shows the gateway URL, callers editor, card and ungoverned deps", async () => {
    stubFetch((method, url) => {
      if (method === "GET" && url.endsWith("/a2a")) return a2aSettings;
      if (method === "GET" && url.includes("/api/gateway/traces")) return { traces: [] };
      if (method === "GET" && url.includes("/api/agents/")) return externalAgent;
      if (method === "GET" && url.includes("/presence")) return { online: false };
      if (method === "GET" && url.includes("/activity")) return { events: [] };
      if (method === "GET" && url.startsWith("/.well-known/agent-app.json")) {
        return { mcp_url: "/agent/v1/mcp", events_url: "/agent/v1/events/stream" };
      }
      return {};
    });
    renderAt(`/agents/${externalAgent.id}`, {
      "/agents/:agentId": <AgentDetailPage />,
    });

    // Gateway URL to give to callers.
    await waitFor(() =>
      expect(screen.getByText("http://console.local/a2a/planner-agent")).toBeInTheDocument(),
    );
    // Callers editor with the allowlisted caller.
    expect(screen.getByText("Night Triage")).toBeInTheDocument();
    // Card preview from the fetched card.
    expect(screen.getByText("Capacity questions")).toBeInTheDocument();
    // Declared, not governed section.
    expect(screen.getByText("Declared, not governed")).toBeInTheDocument();
    expect(screen.getByText("https://mock-llm:8824")).toBeInTheDocument();
  });

  it("adds a caller to the allowlist through the A2A settings", async () => {
    const user = userEvent.setup();
    const fetchMock = stubFetch((method, url, body) => {
      if (method === "GET" && url.endsWith("/a2a")) return a2aSettings;
      if (method === "PUT" && url.endsWith("/a2a")) {
        const sent = body as { allow?: string[] } | undefined; // the test built this body
        const added = sent?.allow?.[1] ?? "33333333-3333-3333-3333-333333333333";
        return {
          ...a2aSettings,
          allow: [
            ...a2aSettings.allow,
            { id: added, name: "Other Agent", team: null, status: "active" },
          ],
        };
      }
      if (method === "GET" && url.includes("/api/gateway/traces")) return { traces: [] };
      if (method === "GET" && url.includes("/api/agents/")) return externalAgent;
      if (method === "GET" && url.includes("/presence")) return { online: false };
      if (method === "GET" && url.includes("/activity")) return { events: [] };
      if (method === "GET" && url.startsWith("/.well-known/agent-app.json")) {
        return { mcp_url: "/agent/v1/mcp", events_url: "/agent/v1/events/stream" };
      }
      return {};
    });
    renderAt(`/agents/${externalAgent.id}`, {
      "/agents/:agentId": <AgentDetailPage />,
    });

    const picker = await screen.findByLabelText("Add a caller");
    await user.selectOptions(picker, "33333333-3333-3333-3333-333333333333");

    const put = fetchMock.calls.find(([method, url]) => method === "PUT" && url.endsWith("/a2a"));
    expect(put).toBeTruthy();
    const putBody = put?.[2] as { allow?: string[] } | undefined; // the form built this body
    expect(putBody?.allow).toContain("33333333-3333-3333-3333-333333333333");
  });
});
