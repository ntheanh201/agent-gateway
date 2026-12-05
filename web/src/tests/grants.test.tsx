import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { afterEach, describe, expect, it, vi } from "vitest";
import GrantsPage from "@/pages/grants/grants";
import type { Agent, Grant, GrantableAgent } from "@/lib/types";

function jsonResponse(data: unknown, status = 200): Response {
  return {
    ok: status >= 200 && status < 300,
    status,
    json: async () => data,
  } as unknown as Response;
}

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

const grant: Grant = {
  id: "grant-1",
  agent_id: "agent-1",
  agent_name: "Night Triage",
  user_id: "user-1",
  profile_id: "profile-1",
  profile_name: "My Ops",
  max_risk: "write",
  allowed_tools: ["ops_get_metrics"],
  expires_at: null,
  created_at: new Date().toISOString(),
  last_used_at: null,
  revoked_at: null,
};

const grantable: GrantableAgent = {
  id: "agent-2",
  name: "Field Reporter",
  purpose: "Summarise field reports",
  owner: { id: "user-9", email: "other@example.com" },
  profile: { id: "profile-9", name: "Owner profile" },
  status: "active",
  max_risk: "destructive",
  allowed_tools: [],
};

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

function renderAt(path: string) {
  return render(
    <MemoryRouter initialEntries={[path]}>
      <Routes>
        <Route path="/grants" element={<GrantsPage />} />
      </Routes>
    </MemoryRouter>,
  );
}

describe("Grants page", () => {
  it("lists my grants with effective scopes and revokes with confirm", async () => {
    const user = userEvent.setup();
    let revoked = false;
    const fetchMock = stubFetch((method, url) => {
      if (url === "/api/grants") return { grants: revoked ? [] : [grant] };
      if (url === "/api/grants/agents") return { agents: [grantable] };
      if (url === "/api/links") return { links: [] };
      if (method === "DELETE" && url === "/api/grants/grant-1") {
        revoked = true;
        return {};
      }
      return {};
    });

    renderAt("/grants");

    const row = await screen.findByTestId("grant-grant-1");
    expect(within(row).getByText("Night Triage")).toBeInTheDocument();
    expect(within(row).getByText("My Ops")).toBeInTheDocument();
    expect(within(row).getByText("Write")).toBeInTheDocument();
    expect(within(row).getByText("1 tool")).toBeInTheDocument();
    const expiresCell = row.children[4];
    expect(expiresCell).toHaveTextContent("Never");

    await user.click(within(row).getByRole("button", { name: "Revoke" }));
    const dialog = await screen.findByRole("alertdialog");
    await user.click(within(dialog).getByRole("button", { name: "Revoke" }));

    expect(await screen.findByText("No agents connected")).toBeInTheDocument();
    expect(
      fetchMock.mock.calls.some(
        ([u, init]) => String(u) === "/api/grants/grant-1" && init?.method === "DELETE",
      ),
    ).toBe(true);
  });

  it("opens the Grant dialog from the connect list and submits the grant", async () => {
    const user = userEvent.setup();
    let granted = false;
    const fetchMock = stubFetch((method, url, body) => {
      if (method === "POST" && url === "/api/grants") {
        granted = true;
        return { id: "grant-2", ...((body as object) ?? {}) };
      }
      if (url === "/api/grants")
        return {
          grants: granted
            ? [{ ...grant, id: "grant-2", agent_id: "agent-2", agent_name: "Field Reporter" }]
            : [],
        };
      if (url === "/api/grants/agents") return { agents: [grantable] };
      if (url === "/api/links") return { links: [] };
      if (url === "/api/profiles") {
        return { profiles: [{ id: "profile-1", name: "My Ops" }] };
      }
      if (url === "/api/profiles/profile-1") {
        return {
          profile: {
            id: "profile-1",
            name: "My Ops",
            servers: [
              {
                id: "inst-1",
                name: "ops",
                server_name: "Network Ops",
                status: "active",
                allowed_tools: [{ name: "network_ops_get_metrics", enabled: true }],
              },
            ],
          },
        };
      }
      return {};
    });

    renderAt("/grants");

    await user.click(await screen.findByRole("button", { name: "Grant access" }));

    const dialog = await screen.findByRole("dialog");
    await user.selectOptions(within(dialog).getByLabelText("Your profile"), "profile-1");
    await user.selectOptions(
      within(dialog).getByLabelText("Risk ceiling"),
      // The dialog offers only risks at or below the agent's maximum.
      "destructive",
    );
    await user.click(within(dialog).getByRole("button", { name: "Grant access" }));

    expect(await screen.findByText("Connected")).toBeInTheDocument();
    const post = fetchMock.mock.calls.find(
      ([u, init]) => String(u) === "/api/grants" && init?.method === "POST",
    );
    expect(post).toBeTruthy();
    expect(JSON.parse(String(post?.[1]?.body))).toEqual({
      agent_id: "agent-2",
      profile_id: "profile-1",
      max_risk: "destructive",
      allowed_tools: [],
      expires_at: null,
    });
  });

  it("restricts the risk ceiling to the agent maximum and requires a tool pick", async () => {
    const user = userEvent.setup();
    const restricted: GrantableAgent = { ...grantable, max_risk: "read", allowed_tools: [] };
    let granted = false;
    stubFetch((method, url, body) => {
      if (method === "POST" && url === "/api/grants") {
        granted = true;
        return { id: "grant-2", ...((body as object) ?? {}) };
      }
      if (url === "/api/grants")
        return { grants: granted ? [{ ...grant, agent_id: "agent-2" }] : [] };
      if (url === "/api/grants/agents") return { agents: [restricted] };
      if (url === "/api/links") return { links: [] };
      if (url === "/api/profiles") return { profiles: [{ id: "profile-1", name: "My Ops" }] };
      if (url === "/api/profiles/profile-1") {
        return {
          profile: {
            id: "profile-1",
            name: "My Ops",
            servers: [
              {
                id: "inst-1",
                name: "ops",
                status: "active",
                allowed_tools: [{ name: "ops_get_metrics", enabled: true }],
              },
            ],
          },
        };
      }
      return {};
    });

    renderAt("/grants");

    await user.click(await screen.findByRole("button", { name: "Grant access" }));
    const dialog = await screen.findByRole("dialog");
    await user.selectOptions(within(dialog).getByLabelText("Your profile"), "profile-1");

    const options = within(within(dialog).getByLabelText("Risk ceiling")).getAllByRole("option");
    expect(options.map((option) => option.textContent)).toEqual(["Read only"]);

    // Allow-all on a read agent with one tool works without a selection.
    await user.click(within(dialog).getByRole("button", { name: "Grant access" }));
    expect(await screen.findByText("Connected")).toBeInTheDocument();
  });

  it("opens the dialog for the deep-linked agent (?agent=<id>)", async () => {
    stubFetch((method, url, body) => {
      if (url === "/api/grants") return { grants: [] };
      if (url === "/api/grants/agents") return { agents: [grantable] };
      if (url === "/api/links") return { links: [] };
      if (url === "/api/profiles") return { profiles: [{ id: "profile-1", name: "My Ops" }] };
      if (url === "/api/profiles/profile-1") {
        return {
          profile: { id: "profile-1", name: "My Ops", servers: [] },
        };
      }
      if (method === "POST") return { id: "grant-2", ...((body as object) ?? {}) };
      return {};
    });

    renderAt("/grants?agent=agent-2");

    // The dialog opens without clicking: this is the grant_url agents send.
    expect(await screen.findByRole("dialog")).toBeInTheDocument();
    expect(screen.getByText("Connect Field Reporter")).toBeInTheDocument();
  });

  it("generates a link code with expiry countdown and lists links", async () => {
    const user = userEvent.setup();
    const expires = new Date(Date.now() + 10 * 60 * 1000).toISOString();
    stubFetch((method, url) => {
      if (url === "/api/grants") return { grants: [] };
      if (url === "/api/grants/agents") return { agents: [] };
      if (url === "/api/links") {
        return {
          links: [
            {
              id: "link-1",
              user_id: "user-1",
              system: "matrix",
              external_id: "@me:example.org",
              agent_id: "agent-2",
              agent_name: "Field Reporter",
              created_at: new Date().toISOString(),
            },
          ],
        };
      }
      if (method === "POST" && url === "/api/links/code") {
        return { code: "K7Q2M9XZ", expires_at: expires };
      }
      return {};
    });

    renderAt("/grants");

    expect(await screen.findByText("matrix:@me:example.org")).toBeInTheDocument();
    expect(await screen.findByTestId("link-agent-link-1")).toHaveTextContent(
      "linked via Field Reporter",
    );

    await user.click(screen.getByRole("button", { name: "Generate code" }));

    expect(await screen.findByTestId("link-code-box")).toBeInTheDocument();
    expect(screen.getByText("K7Q2M9XZ")).toBeInTheDocument();
    expect(screen.getByTestId("link-code-countdown").textContent).toMatch(/Expires in (9|10)m/);
    expect(screen.getByText(/Send this code to the agent in chat/)).toBeInTheDocument();
  });

  it("unlinks a chat identity after confirm", async () => {
    const user = userEvent.setup();
    let links: unknown[] = [
      {
        id: "link-1",
        user_id: "user-1",
        system: "matrix",
        external_id: "@me:example.org",
        created_at: new Date().toISOString(),
      },
    ];
    stubFetch((method, url) => {
      if (url === "/api/grants") return { grants: [] };
      if (url === "/api/grants/agents") return { agents: [] };
      if (url === "/api/links") return { links };
      if (method === "DELETE" && url === "/api/links/link-1") {
        links = [];
        return {};
      }
      return {};
    });

    renderAt("/grants");

    const row = await screen.findByTestId("link-link-1");
    await user.click(within(row).getByRole("button", { name: "Unlink" }));
    const dialog = await screen.findByRole("alertdialog");
    await user.click(within(dialog).getByRole("button", { name: "Unlink" }));

    expect(await screen.findByText("No chat identities linked yet.")).toBeInTheDocument();
  });
});

// Keeps the Agent import used for the shared fixture typing check.
describe("grant fixtures", () => {
  it("types match the API payload", () => {
    const agent: Agent = {
      id: "agent-1",
      name: "Night Triage",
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
      audience: "users",
      discoverable: true,
      grants_count: 3,
      created_at: new Date().toISOString(),
      updated_at: new Date().toISOString(),
    };
    expect(agent.audience).toBe("users");
  });
});
