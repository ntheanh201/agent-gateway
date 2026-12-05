import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { afterEach, describe, expect, it, vi } from "vitest";
import AgentDetailPage from "@/pages/agents/detail";
import AgentNewPage from "@/pages/agents/new";
import AigwConnectionsPage from "@/pages/gateway/connections";
import type { AigwConnection, Agent, AgentLlm } from "@/lib/types";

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

const connection: AigwConnection = {
  id: "conn-1",
  name: "AIGW primary",
  provider: "litellm",
  base_url: "http://127.0.0.1:8823",
  public_base_url: "http://127.0.0.1:8823",
  default_team: null,
  enabled: true,
  source: "ui",
  has_introspect_token: true,
  agents_count: 1,
  created_at: new Date().toISOString(),
  updated_at: new Date().toISOString(),
};

const envConnection: AigwConnection = {
  ...connection,
  id: "conn-2",
  name: "default",
  source: "env",
  agents_count: 0,
};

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
  llm: { enabled: true, key_state: "active", spend_today_usd: 0.42, requests_today: 12 },
  created_at: new Date().toISOString(),
  updated_at: new Date().toISOString(),
};

const llm: AgentLlm = {
  enabled: true,
  connection_id: "conn-1",
  connection: { id: "conn-1", name: "AIGW primary", public_base_url: "http://127.0.0.1:8823" },
  models: ["gemini-flash"],
  budget_usd: 10,
  budget_duration: "30d",
  rpm: 60,
  tpm: null,
  key: {
    prefix: "sk-agw1",
    state: "active",
    last_error: null,
    spend_usd: 1.5,
    budget_reset_at: new Date(Date.now() + 86400000).toISOString(),
    synced_at: new Date().toISOString(),
    created_at: new Date().toISOString(),
  },
  usage: {
    requests_today: 12,
    tokens_today: 3400,
    spend_today_usd: 0.42,
    spend_period_usd: 1.5,
  },
  recent_calls: [
    {
      request_id: "req-1",
      model: "gemini-flash",
      status: "success",
      prompt_tokens: 120,
      completion_tokens: 80,
      spend_usd: 0.01,
      started_at: new Date().toISOString(),
      duration_ms: 450,
    },
  ],
  public_base_url: "http://127.0.0.1:8823",
};

type Handler = (method: string, url: string, body: unknown) => unknown;

function stubFetch(handler: Handler) {
  const mock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const method = (init?.method ?? "GET").toUpperCase();
    const url = String(input);
    const body = init?.body ? JSON.parse(String(init.body)) : undefined;
    return jsonResponse(handler(method, url, body) ?? {});
  });
  vi.stubGlobal("fetch", mock);
  return mock;
}

function renderAt(path: string) {
  return render(
    <MemoryRouter initialEntries={[path]}>
      <Routes>
        <Route path="/agents/new" element={<AgentNewPage />} />
        <Route path="/agents/:agentId" element={<AgentDetailPage />} />
        <Route path="/gateway/connections" element={<AigwConnectionsPage />} />
      </Routes>
    </MemoryRouter>,
  );
}

/** Default answers for the endpoints the LLM card and connections page hit. */
function withDefaults(handler: Handler): Handler {
  return (method, url, body) => {
    if (url === "/api/aigw/connections") return { connections: [connection] };
    if (url === "/api/aigw/connections/conn-1/status") {
      return { reachable: true, version: "1.0", models: ["gemini-flash", "gpt-mock"], error: null };
    }
    if (url === "/api/gateway/events?agent_id=agent-1&limit=20") return { events: [] };
    if (url === "/api/gateway/proposals?state=all") return { proposals: [] };
    return handler(method, url, body);
  };
}

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("LLM access card", () => {
  it("shows state, connection, budget bar, usage and recent calls", async () => {
    stubFetch(withDefaults((_method, url) => (url === "/api/agents/agent-1/llm" ? llm : agent)));

    renderAt("/agents/agent-1");

    const card = await screen.findByTestId("llm-access-card", undefined, { timeout: 3000 });
    expect(await within(card).findByText("Active")).toBeInTheDocument();
    expect(within(card).getByText("sk-agw1…")).toBeInTheDocument();
    expect(within(card).getAllByText("AIGW primary").length).toBeGreaterThan(0);
    expect(within(card).getByText("$1.5000 of $10.00")).toBeInTheDocument();
    expect(within(card).getByText(/12 requests · 3,400 tokens/)).toBeInTheDocument();
    expect(within(card).getAllByText("gemini-flash").length).toBeGreaterThan(0);
    expect(within(card).getByText("450 ms")).toBeInTheDocument();
  });

  it("formats sub-cent budgets precisely", async () => {
    stubFetch(
      withDefaults((_method, url) =>
        url === "/api/agents/agent-1/llm"
          ? { ...llm, budget_usd: 0.002, usage: { ...llm.usage, spend_period_usd: 0.002 } }
          : agent,
      ),
    );

    renderAt("/agents/agent-1");

    const card = await screen.findByTestId("llm-access-card", undefined, { timeout: 3000 });
    expect(await within(card).findByText("$0.0020 of $0.002")).toBeInTheDocument();
  });

  it("shows the key once with curl and SDK snippets, then hides it", async () => {
    const user = userEvent.setup();
    const secret = "sk-full-secret";
    let keyIssued = false;
    stubFetch(
      withDefaults((method, url) => {
        if (method === "POST" && url === "/api/agents/agent-1/llm/key") {
          keyIssued = true;
          return { key: secret, prefix: "sk-agw1", public_base_url: "http://127.0.0.1:8823" };
        }
        if (url === "/api/agents/agent-1/llm") {
          return keyIssued
            ? { ...llm, key: { ...llm.key, prefix: "sk-agw1" } }
            : { ...llm, key: null };
        }
        return agent;
      }),
    );

    renderAt("/agents/agent-1");

    await user.click(await screen.findByRole("button", { name: "Issue key" }, { timeout: 3000 }));

    expect(await screen.findByLabelText("AIGW key")).toHaveTextContent(secret);
    expect(screen.getByLabelText("Example curl").textContent).toBe(
      `curl http://127.0.0.1:8823/v1/chat/completions -H "Authorization: Bearer ${secret}" -d '{"model":"gemini-flash","messages":[{"role":"user","content":"Hello"}]}'`,
    );
    expect(screen.getByLabelText("OpenAI SDK (Python)").textContent).toContain(
      `base_url="http://127.0.0.1:8823/v1"`,
    );
    expect(screen.getByLabelText("OpenAI SDK (Python)").textContent).toContain(secret);

    await user.click(screen.getByRole("button", { name: "Done, I saved it" }));
    expect(screen.queryByText(new RegExp(secret))).not.toBeInTheDocument();
  });

  it("rotates an existing key only after confirmation", async () => {
    const user = userEvent.setup();
    const secret = "sk-rotated-secret";
    const posts: string[] = [];
    stubFetch(
      withDefaults((method, url) => {
        if (method === "POST" && url === "/api/agents/agent-1/llm/key") {
          posts.push(url);
          return { key: secret, prefix: "sk-agw2", public_base_url: "http://127.0.0.1:8823" };
        }
        if (url === "/api/agents/agent-1/llm") return llm;
        return agent;
      }),
    );

    renderAt("/agents/agent-1");

    await user.click(await screen.findByRole("button", { name: "Rotate key" }, { timeout: 3000 }));
    const dialog = await screen.findByRole("alertdialog");
    expect(within(dialog).getByText(/deleted from the AI Gateway/)).toBeInTheDocument();
    await user.click(within(dialog).getByRole("button", { name: "Rotate key" }));

    expect(await screen.findByLabelText("AIGW key")).toHaveTextContent(secret);
    expect(posts).toHaveLength(1);
  });

  it("disables issuing with a reason for a suspended agent", async () => {
    stubFetch(
      withDefaults((_method, url) =>
        url === "/api/agents/agent-1/llm"
          ? { ...llm, key: null }
          : { ...agent, status: "suspended" },
      ),
    );

    renderAt("/agents/agent-1");

    const button = await screen.findByRole("button", { name: "Issue key" }, { timeout: 3000 });
    expect(button).toBeDisabled();
    expect(screen.getByText(/The agent is suspended. It must be active./)).toBeInTheDocument();
  });

  it("says no connection is enabled when none is", async () => {
    stubFetch((_method, url) => {
      if (url === "/api/aigw/connections")
        return { connections: [{ ...connection, enabled: false }] };
      if (url === "/api/aigw/connections/conn-1/status") {
        return { reachable: false, models: [], error: "down" };
      }
      if (url === "/api/agents/agent-1/llm")
        return { ...llm, key: null, connection_id: null, connection: null };
      if (url === "/api/gateway/events?agent_id=agent-1&limit=20") return { events: [] };
      if (url === "/api/gateway/proposals?state=all") return { proposals: [] };
      return agent;
    });

    renderAt("/agents/agent-1");

    expect(
      await screen.findByText(/no enabled AIGW connection/, undefined, { timeout: 3000 }),
    ).toBeInTheDocument();
    const button = screen.getByRole("button", { name: "Issue key" });
    expect(button).toBeDisabled();
  });

  it("saves edited LLM settings with numbers, nulls for blanks", async () => {
    const user = userEvent.setup();
    let saved: unknown = null;
    stubFetch(
      withDefaults((method, url, body) => {
        if (method === "PUT" && url === "/api/agents/agent-1/llm") {
          saved = body;
          return llm;
        }
        if (url === "/api/agents/agent-1/llm") return llm;
        return agent;
      }),
    );

    renderAt("/agents/agent-1");

    await user.clear(await screen.findByLabelText("Budget (USD)"));
    await user.type(screen.getByLabelText("Budget (USD)"), "25");
    await user.selectOptions(screen.getByLabelText("Budget resets every"), "7d");
    await user.clear(screen.getByLabelText("Requests per minute"));
    await user.type(screen.getByLabelText("Requests per minute"), "30");
    await user.clear(screen.getByLabelText("Tokens per minute"));
    await user.click(screen.getByRole("checkbox", { name: "gpt-mock" }));
    await user.click(screen.getByRole("button", { name: "Save LLM settings" }));

    expect(await vi.waitFor(() => saved)).toEqual({
      enabled: true,
      connection_id: "conn-1",
      models: ["gemini-flash", "gpt-mock"],
      budget_usd: 25,
      budget_duration: "7d",
      rpm: 30,
      tpm: null,
    });
  });
});

describe("Agent form LLM section", () => {
  it("picks a connection first and submits the llm block", async () => {
    const user = userEvent.setup();
    const bodies: unknown[] = [];
    stubFetch(
      withDefaults((method, url, body) => {
        if (url === "/api/profiles") return { profiles: [{ id: "profile-1", name: "Ops" }] };
        if (url === "/api/profiles/profile-1") {
          return { profile: { id: "profile-1", name: "Ops", servers: [] } };
        }
        if (method === "POST" && url === "/api/agents") {
          bodies.push(body);
          return agent;
        }
        return {};
      }),
    );

    renderAt("/agents/new");

    await user.type(screen.getByLabelText("Name"), "Night Triage");
    await screen.findByRole("option", { name: "Ops" });
    await user.selectOptions(screen.getByLabelText("Profile"), "profile-1");
    await user.click(screen.getByLabelText("Enable LLM access"));
    await user.selectOptions(await screen.findByLabelText("AIGW connection"), "conn-1");
    const model = await screen.findByRole("checkbox", { name: "gemini-flash" });
    await user.click(model);
    await user.type(screen.getByLabelText("Budget (USD)"), "5");
    await user.selectOptions(screen.getByLabelText("Budget resets every"), "1d");
    await user.type(screen.getByLabelText("Requests per minute"), "10");
    await user.click(screen.getByRole("button", { name: "Register agent" }));

    expect(bodies[0]).toMatchObject({
      name: "Night Triage",
      profile_id: "profile-1",
      llm: {
        enabled: true,
        connection_id: "conn-1",
        models: ["gemini-flash"],
        budget_usd: 5,
        budget_duration: "1d",
        rpm: 10,
        tpm: null,
      },
    });
  });

  it("refuses LLM enabled without a model", async () => {
    const user = userEvent.setup();
    const posts = vi.fn();
    stubFetch(
      withDefaults((method, url) => {
        if (url === "/api/profiles") return { profiles: [{ id: "profile-1", name: "Ops" }] };
        if (url === "/api/profiles/profile-1") {
          return { profile: { id: "profile-1", name: "Ops", servers: [] } };
        }
        if (method === "POST") {
          posts();
          return agent;
        }
        return {};
      }),
    );

    renderAt("/agents/new");

    await user.type(screen.getByLabelText("Name"), "Night Triage");
    await screen.findByRole("option", { name: "Ops" });
    await user.selectOptions(screen.getByLabelText("Profile"), "profile-1");
    await user.click(screen.getByLabelText("Enable LLM access"));
    await user.selectOptions(await screen.findByLabelText("AIGW connection"), "conn-1");
    await screen.findByRole("checkbox", { name: "gemini-flash" });
    await user.click(screen.getByRole("button", { name: "Register agent" }));

    expect(screen.getByText(/Select at least one model/)).toBeInTheDocument();
    expect(posts).not.toHaveBeenCalled();
  });
});

describe("AIGW connections page", () => {
  it("lists connections with reachability, env badge, and agents count", async () => {
    stubFetch((_method, url) => {
      if (url === "/api/aigw/connections") return { connections: [connection, envConnection] };
      if (url === "/api/aigw/connections/conn-1/status") {
        return {
          reachable: true,
          version: "1.0",
          models: ["gemini-flash", "gpt-mock"],
          error: null,
        };
      }
      if (url === "/api/aigw/connections/conn-2/status") {
        return { reachable: false, models: [], error: "connection refused" };
      }
      return {};
    });

    renderAt("/gateway/connections");

    const row = await screen.findByTestId("aigw-connection-conn-1", undefined, { timeout: 3000 });
    expect(within(row).getByText("AIGW primary")).toBeInTheDocument();
    // status comes from a second request per row, after the list renders
    expect(
      await within(row).findByText("Reachable", undefined, { timeout: 3000 }),
    ).toBeInTheDocument();
    expect(within(row).getByText("2")).toBeInTheDocument(); // models
    const envRow = screen.getByTestId("aigw-connection-conn-2");
    expect(within(envRow).getByText(/from server env/)).toBeInTheDocument();
    expect(
      await within(envRow).findByText("Unreachable", undefined, { timeout: 3000 }),
    ).toBeInTheDocument();
    // env rows have no edit/delete, only enable/disable
    expect(within(envRow).queryByRole("button", { name: "Delete" })).not.toBeInTheDocument();
    expect(within(envRow).getByRole("button", { name: "Disable" })).toBeInTheDocument();
  });

  it("creates a connection with a master key", async () => {
    const user = userEvent.setup();
    const posts: unknown[] = [];
    stubFetch((method, url, body) => {
      if (url === "/api/aigw/connections" && method === "GET") return { connections: [] };
      if (method === "POST" && url === "/api/aigw/connections") {
        posts.push(body);
        return connection;
      }
      return {};
    });

    renderAt("/gateway/connections");

    await user.click(
      await screen.findByRole("button", { name: "New connection" }, { timeout: 3000 }),
    );
    await user.type(screen.getByLabelText("Name"), "AIGW secondary");
    await user.type(screen.getByLabelText("Admin API base URL"), "http://gateway.internal:8823");
    await user.type(screen.getByLabelText("Master key"), "sk-master");
    await user.click(screen.getByRole("button", { name: "Save connection" }));

    expect(await vi.waitFor(() => posts.length)).toBe(1);
    expect(posts[0]).toMatchObject({
      name: "AIGW secondary",
      provider: "litellm",
      base_url: "http://gateway.internal:8823",
      master_key: "sk-master",
    });
  });

  it("rotates the introspect token and shows it once", async () => {
    const user = userEvent.setup();
    stubFetch((method, url) => {
      if (method === "GET" && url === "/api/aigw/connections") {
        return { connections: [connection] };
      }
      if (method === "GET" && url === "/api/aigw/connections/conn-1/status") {
        return { reachable: true, models: ["gemini-flash"], error: null };
      }
      if (method === "POST" && url === "/api/aigw/connections/conn-1/introspect-token") {
        return { token: "itok-new-secret" };
      }
      return {};
    });

    renderAt("/gateway/connections");

    await user.click(
      await screen.findByRole("button", { name: "Rotate introspect token" }, { timeout: 3000 }),
    );

    expect(await screen.findByLabelText("Token value")).toHaveTextContent("itok-new-secret");
    await user.click(screen.getByRole("button", { name: "Done, I saved it" }));
    expect(screen.queryByText(/itok-new-secret/)).not.toBeInTheDocument();
  });

  it("deletes an unused connection and blocks deleting a used one", async () => {
    const user = userEvent.setup();
    const dels: string[] = [];
    stubFetch((method, url) => {
      if (method === "GET" && url === "/api/aigw/connections") {
        return { connections: [{ ...connection, agents_count: 0 }] };
      }
      if (method === "GET" && url === "/api/aigw/connections/conn-1/status") {
        return { reachable: true, models: ["gemini-flash"], error: null };
      }
      if (method === "DELETE" && url === "/api/aigw/connections/conn-1") {
        dels.push(url);
        return {};
      }
      return {};
    });

    renderAt("/gateway/connections");

    await user.click(await screen.findByRole("button", { name: "Delete" }, { timeout: 3000 }));
    const dialog = await screen.findByRole("alertdialog");
    await user.click(within(dialog).getByRole("button", { name: "Delete connection" }));

    expect(await vi.waitFor(() => dels.length)).toBe(1);
  });
});
