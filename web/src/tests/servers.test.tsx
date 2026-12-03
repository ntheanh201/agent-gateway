import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { afterEach, describe, expect, it, vi } from "vitest";
import ServersInstallPage from "@/pages/servers/install";
import ServersRegisterPage from "@/pages/servers/register";

function jsonResponse(data: unknown, status = 200): Response {
  return {
    ok: status >= 200 && status < 300,
    status,
    json: async () => data,
    headers: new Headers(),
  } as unknown as Response;
}

function renderServers(path: string) {
  return render(
    <MemoryRouter initialEntries={[path]}>
      <Routes>
        <Route path="/mcp-servers/install" element={<ServersInstallPage />} />
        <Route path="/mcp-servers/register" element={<ServersRegisterPage />} />
        <Route path="/profiles/:profileId" element={<div>profile page</div>} />
        <Route path="/mcp-servers/view" element={<div>servers view</div>} />
        <Route path="/admin/server-registry/pending" element={<div>pending reviews</div>} />
      </Routes>
    </MemoryRouter>,
  );
}

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("Install MCP server page", () => {
  it("loads the server and submits the selected tools", async () => {
    const user = userEvent.setup();
    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      const method = init?.method ?? "GET";
      if (method === "GET" && url === "/api/mcp/servers/server-1") {
        return jsonResponse({
          server: {
            id: "server-1",
            name: "Weather API",
            description: "Weather tools",
            endpoint: "https://example.com/mcp",
            transport: "http",
            auth_type: "none",
            status: "published",
            created_at: "2026-01-01T00:00:00.000Z",
            modified_at: "2026-01-01T00:00:00.000Z",
            allowed_tools: [
              {
                name: "search",
                description: "Search weather",
                inputSchema: { type: "object" },
                enabled: true,
              },
              {
                name: "read",
                description: "Read a forecast",
                inputSchema: { type: "object" },
                enabled: true,
              },
            ],
          },
        });
      }
      if (method === "GET" && url === "/api/profiles") {
        return jsonResponse({
          profiles: [
            {
              id: "profile-1",
              name: "default",
              is_public: false,
              created_at: "2026-01-01T00:00:00.000Z",
              modified_at: "2026-01-01T00:00:00.000Z",
            },
          ],
        });
      }
      if (method === "GET" && url === "/api/profiles/profile-1") {
        return jsonResponse({
          profile: {
            id: "profile-1",
            name: "default",
            is_public: false,
            created_at: "2026-01-01T00:00:00.000Z",
            modified_at: "2026-01-01T00:00:00.000Z",
            servers: [],
          },
        });
      }
      if (method === "POST" && url === "/api/profiles/profile-1/servers") {
        return jsonResponse({ installation: { id: "installation-1" } }, 201);
      }
      return jsonResponse({});
    });
    vi.stubGlobal("fetch", fetchMock);

    renderServers("/mcp-servers/install?server_id=server-1&profile_id=profile-1&name=my-weather");

    expect(await screen.findByRole("heading", { name: "Install MCP Server" })).toBeInTheDocument();
    expect(screen.getByText('Install "Weather API" to one of your profiles')).toBeInTheDocument();
    expect(await screen.findByText("Available Tools")).toBeInTheDocument();

    const readTool = screen.getByRole("checkbox", { name: "read" });
    expect(readTool).toHaveAttribute("aria-checked", "true");
    await user.click(readTool);
    expect(readTool).toHaveAttribute("aria-checked", "false");

    await user.click(screen.getByRole("button", { name: "Install Server" }));

    await waitFor(() => {
      const postCall = fetchMock.mock.calls.find(
        ([url, init]) =>
          String(url) === "/api/profiles/profile-1/servers" &&
          (init as RequestInit | undefined)?.method === "POST",
      );
      expect(postCall).toBeTruthy();
      if (!postCall) throw new Error("Expected install request");
      const body = JSON.parse(String((postCall[1] as RequestInit).body)) as {
        server_id: string;
        name: string;
        status: string;
        allowed_tools: { name: string; enabled: boolean }[];
      };
      expect(body.server_id).toBe("server-1");
      expect(body.name).toBe("my-weather");
      expect(body.status).toBe("active");
      const read = body.allowed_tools.find((tool) => tool.name === "read");
      const search = body.allowed_tools.find((tool) => tool.name === "search");
      expect(read?.enabled).toBe(false);
      expect(search?.enabled).toBe(true);
    });
  });
});

describe("Register MCP server page", () => {
  it("checks the name, tests the connection and submits the multipart form", async () => {
    const user = userEvent.setup();
    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      const method = init?.method ?? "GET";
      if (method === "GET" && url.startsWith("/api/mcp/servers/check-name")) {
        return jsonResponse({ exists: false });
      }
      if (method === "POST" && url === "/api/mcp/servers/test-connection") {
        return jsonResponse({
          success: true,
          tools: [
            {
              name: "search",
              description: "Search the web",
              inputSchema: { type: "object" },
            },
          ],
        });
      }
      if (method === "POST" && url === "/api/mcp/servers") {
        return jsonResponse({ server: { id: "server-2" } });
      }
      return jsonResponse({});
    });
    vi.stubGlobal("fetch", fetchMock);

    renderServers("/mcp-servers/register");

    expect(await screen.findByRole("heading", { name: "Register MCP Server" })).toBeInTheDocument();

    await user.type(screen.getByLabelText("Server Name"), "Weather API");
    await user.type(screen.getByLabelText("Remote URL"), "https://example.com/mcp");

    expect(
      await screen.findByText("Server name is available", {}, { timeout: 4000 }),
    ).toBeInTheDocument();

    const nextButton = screen.getByRole("button", { name: "Next" });
    expect(nextButton).toBeEnabled();
    await user.click(nextButton);

    expect(
      await screen.findByText("Configure how to authenticate with this MCP Server."),
    ).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Next" }));

    expect(await screen.findByText("Test Connection & Configure Tools")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Test Connection" }));

    expect(await screen.findByText(/Connection successful! Found 1 tool\./)).toBeInTheDocument();

    const testCall = fetchMock.mock.calls.find(
      ([url, init]) =>
        String(url) === "/api/mcp/servers/test-connection" &&
        (init as RequestInit | undefined)?.method === "POST",
    );
    expect(testCall).toBeTruthy();
    if (!testCall) throw new Error("Expected connection test request");
    expect(JSON.parse(String((testCall[1] as RequestInit).body))).toMatchObject({
      endpoint: "https://example.com/mcp",
      auth_type: "none",
    });

    await user.click(screen.getByRole("button", { name: "Next" }));
    expect(await screen.findByText("Submission Explanation")).toBeInTheDocument();

    await user.type(
      screen.getByLabelText(/Describe the reason you are submitting/),
      "We use this server for weather lookups.",
    );
    await user.click(screen.getByRole("button", { name: "Submit for Approval" }));

    await waitFor(() => {
      const submitCall = fetchMock.mock.calls.find(
        ([url, init]) =>
          String(url) === "/api/mcp/servers" &&
          (init as RequestInit | undefined)?.method === "POST",
      );
      expect(submitCall).toBeTruthy();
      if (!submitCall) throw new Error("Expected submit request");
      const body = (submitCall[1] as RequestInit).body as FormData;
      expect(body).toBeInstanceOf(FormData);
      expect(body.get("name")).toBe("Weather API");
      expect(body.get("endpoint")).toBe("https://example.com/mcp");
      expect(body.get("transport")).toBe("http");
      expect(body.get("auth_type")).toBe("none");
      expect(body.get("status")).toBe("pending");
      expect(body.get("submission_note")).toBe("We use this server for weather lookups.");
      const tools = JSON.parse(String(body.get("allowed_tools"))) as { name: string }[];
      expect(tools[0]?.name).toBe("search");
    });
  });
});

describe("Register MCP server OAuth flow", () => {
  it("sends registrationUrl and endpoint in the OAuth test config", async () => {
    const user = userEvent.setup();
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL) => {
        const url = String(input);
        if (url.startsWith("/api/oauth/test/status")) {
          return jsonResponse({ status: "pending" });
        }
        if (url.startsWith("/api/mcp/servers/check-name")) {
          return jsonResponse({ exists: false });
        }
        return jsonResponse({});
      }),
    );
    const popup = { closed: false, close: vi.fn(), focus: vi.fn() };
    const openSpy = vi.spyOn(window, "open").mockReturnValue(popup as unknown as Window);

    renderServers("/mcp-servers/register");

    await user.type(screen.getByLabelText("Server Name"), "notion");
    await user.type(screen.getByLabelText("Remote URL"), "https://mcp.notion.com/mcp");
    await screen.findByText("Server name is available");
    await user.click(screen.getByRole("button", { name: /^Next$/ }));

    await user.click(screen.getByRole("tab", { name: "OAuth" }));
    await user.type(screen.getByLabelText(/Authorization URL/), "https://mcp.notion.com/authorize");
    await user.type(screen.getByLabelText(/Token URL/), "https://mcp.notion.com/token");
    await user.type(screen.getByLabelText(/Registration URL/), "https://mcp.notion.com/register");
    await user.click(screen.getByRole("button", { name: /^Next$/ }));

    await user.click(screen.getByRole("button", { name: /Sign In with OAuth/i }));

    expect(openSpy).toHaveBeenCalledOnce();
    const opened = String(openSpy.mock.calls[0][0]);
    const parsed = new URL(opened, "http://localhost");
    expect(parsed.pathname).toBe("/api/oauth/test/authorize");
    const rawConfig = parsed.searchParams.get("server_config");
    expect(rawConfig).toBeTruthy();
    const config = JSON.parse(rawConfig ?? "{}") as Record<string, unknown>;
    expect(config.registrationUrl).toBe("https://mcp.notion.com/register");
    expect(config.registrationEndpoint).toBeUndefined();
    expect(config.endpoint).toBe("https://mcp.notion.com/mcp");
    expect(config.authorizationEndpoint).toBe("https://mcp.notion.com/authorize");
    expect(config.tokenEndpoint).toBe("https://mcp.notion.com/token");
  });

  it("requires a client ID when the provider has no dynamic registration", async () => {
    const user = userEvent.setup();
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL) => {
        const url = String(input);
        if (url.startsWith("/api/mcp/servers/check-name")) {
          return jsonResponse({ exists: false });
        }
        return jsonResponse({});
      }),
    );

    renderServers("/mcp-servers/register");

    await user.type(screen.getByLabelText("Server Name"), "github");
    await user.type(screen.getByLabelText("Remote URL"), "https://api.githubcopilot.com/mcp/");
    await screen.findByText("Server name is available");
    await user.click(screen.getByRole("button", { name: /^Next$/ }));

    await user.click(screen.getByRole("tab", { name: "OAuth" }));
    await user.type(
      screen.getByLabelText(/Authorization URL/),
      "https://github.com/login/oauth/authorize",
    );
    await user.type(
      screen.getByLabelText(/Token URL/),
      "https://github.com/login/oauth/access_token",
    );

    expect(
      screen.getByText("GitHub does not support Dynamic Client Registration"),
    ).toBeInTheDocument();
    const next = screen.getByRole("button", { name: /^Next$/ });
    expect(next).toBeDisabled();

    await user.type(screen.getByLabelText(/Client ID/), "github-client-id");
    expect(next).toBeEnabled();
  });

  it("auto-discovers OAuth settings through the API", async () => {
    const user = userEvent.setup();
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
        const url = String(input);
        if (url.startsWith("/api/mcp/servers/check-name")) {
          return jsonResponse({ exists: false });
        }
        if (url === "/api/oauth/discover" && init?.method === "POST") {
          return jsonResponse({
            authorizationEndpoint: "https://gitlab.com/oauth/authorize",
            tokenEndpoint: "https://gitlab.com/oauth/token",
            revokeEndpoint: "https://gitlab.com/oauth/revoke",
            registrationEndpoint: "https://gitlab.com/oauth/register",
            supportsDCR: true,
            supportedPkceMethods: ["plain", "S256"],
            discoveredScopes: ["mcp", ""],
          });
        }
        return jsonResponse({});
      }),
    );

    renderServers("/mcp-servers/register");

    await user.type(screen.getByLabelText("Server Name"), "gitlab");
    await user.type(screen.getByLabelText("Remote URL"), "https://gitlab.com/api/v4/mcp");
    await screen.findByText("Server name is available");
    await user.click(screen.getByRole("button", { name: /^Next$/ }));
    await user.click(screen.getByRole("tab", { name: "OAuth" }));
    await user.click(screen.getByRole("button", { name: "Auto-discover OAuth Settings" }));

    await waitFor(() =>
      expect(screen.getByLabelText(/Authorization URL/)).toHaveValue(
        "https://gitlab.com/oauth/authorize",
      ),
    );
    expect(screen.getByLabelText(/Token URL/)).toHaveValue("https://gitlab.com/oauth/token");
    expect(screen.getByLabelText(/Registration URL/)).toHaveValue(
      "https://gitlab.com/oauth/register",
    );
    expect(screen.getByText("Dynamic Client Registration supported")).toBeInTheDocument();
    expect(screen.getByText(/If you don't provide client credentials/)).toBeInTheDocument();
    expect(screen.getByDisplayValue("mcp")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /^Next$/ })).toBeEnabled();
  });
});
