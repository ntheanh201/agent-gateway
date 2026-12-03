import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { afterEach, describe, expect, it, vi } from "vitest";
import ProfilesManagePage from "@/pages/profiles/manage";
import ProfilesCreatePage from "@/pages/profiles/create";
import ProfileDetailPage from "@/pages/profiles/detail";

function jsonResponse(data: unknown, status = 200): Response {
  return {
    ok: status >= 200 && status < 300,
    status,
    json: async () => data,
    headers: new Headers(),
  } as unknown as Response;
}

function renderAt(path: string) {
  return render(
    <MemoryRouter initialEntries={[path]}>
      <Routes>
        <Route path="/profiles/manage" element={<ProfilesManagePage />} />
        <Route path="/profiles/create" element={<ProfilesCreatePage />} />
        <Route path="/profiles/manage-landing" element={<div>manage landing</div>} />
      </Routes>
    </MemoryRouter>,
  );
}

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("Profiles manage page", () => {
  it("fetches profiles and renders the header, tabs and table rows", async () => {
    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      const method = init?.method ?? "GET";
      if (method === "GET" && url === "/api/profiles") {
        return jsonResponse({
          profiles: [
            {
              id: "p1",
              name: "default",
              description: "Default profile",
              is_public: false,
              server_count: "2",
              enabled_server_count: "1",
              created_at: "2026-01-02T00:00:00.000Z",
              modified_at: "2026-01-02T00:00:00.000Z",
            },
            {
              id: "p2",
              name: "team",
              description: null,
              is_public: true,
              server_count: "0",
              enabled_server_count: "0",
              created_at: "2026-01-03T00:00:00.000Z",
              modified_at: "2026-01-03T00:00:00.000Z",
            },
          ],
        });
      }
      if (method === "GET" && url === "/api/profiles/public") {
        return jsonResponse({ profiles: [] });
      }
      if (method === "GET" && url.startsWith("/api/mcp/servers")) {
        return jsonResponse({ servers: [] });
      }
      return jsonResponse({});
    });
    vi.stubGlobal("fetch", fetchMock);

    renderAt("/profiles/manage");

    expect(await screen.findByRole("heading", { name: "Manage Profiles" })).toBeInTheDocument();
    expect(
      screen.getByText("Organize your MCP server configurations into profiles"),
    ).toBeInTheDocument();
    expect(await screen.findByText("My Profiles (2)")).toBeInTheDocument();
    expect(screen.getByText("default")).toBeInTheDocument();
    expect(screen.getByText("2 total")).toBeInTheDocument();
    expect(screen.getByText("1 active")).toBeInTheDocument();
    expect(screen.getByText("Public")).toBeInTheDocument();
    expect(screen.getByText("Private")).toBeInTheDocument();

    expect(fetchMock).toHaveBeenCalledWith(
      "/api/profiles",
      expect.objectContaining({ method: "GET", credentials: "include" }),
    );
    expect(fetchMock).toHaveBeenCalledWith(
      "/api/profiles/public",
      expect.objectContaining({ method: "GET" }),
    );
    expect(fetchMock).toHaveBeenCalledWith(
      "/api/mcp/servers?status=published",
      expect.objectContaining({ method: "GET" }),
    );
  });

  it("renders the empty state when no profiles exist", async () => {
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url === "/api/profiles") return jsonResponse({ profiles: [] });
      if (url === "/api/profiles/public") return jsonResponse({ profiles: [] });
      return jsonResponse({ servers: [] });
    });
    vi.stubGlobal("fetch", fetchMock);

    renderAt("/profiles/manage");

    expect(await screen.findByText("No profiles yet")).toBeInTheDocument();
    expect(
      screen.getByText("Create your first profile to organize your MCP server configurations."),
    ).toBeInTheDocument();
    expect(screen.getAllByRole("link", { name: "Create Profile" }).length).toBeGreaterThan(0);
  });
});

describe("Profiles create page", () => {
  it("validates the profile name and posts the expected body", async () => {
    const user = userEvent.setup();
    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (init?.method === "POST" && url === "/api/profiles") {
        return jsonResponse({ profile: { id: "p3", name: "valid-name" } }, 201);
      }
      return jsonResponse({});
    });
    vi.stubGlobal("fetch", fetchMock);

    renderAt("/profiles/create");

    expect(await screen.findByRole("heading", { name: "Create Profile" })).toBeInTheDocument();
    const nameInput = screen.getByLabelText("Profile Name");
    const submit = screen.getByRole("button", { name: "Create Profile" });
    expect(submit).toBeDisabled();

    await user.type(nameInput, "bad name!");
    expect(
      await screen.findByText("Name must only contain letters, numbers, hyphens, and underscores"),
    ).toBeInTheDocument();

    await user.clear(nameInput);
    await user.type(nameInput, "valid-name");
    await user.type(screen.getByLabelText("Description (Optional)"), "A useful profile");
    expect(submit).toBeEnabled();

    await user.click(submit);

    await waitFor(() => {
      const postCall = fetchMock.mock.calls.find(
        ([url, init]) =>
          String(url) === "/api/profiles" && (init as RequestInit | undefined)?.method === "POST",
      );
      expect(postCall).toBeTruthy();
      if (!postCall) throw new Error("Expected create request");
      const init = postCall[1] as RequestInit;
      expect(JSON.parse(String(init.body))).toEqual({
        name: "valid-name",
        description: "A useful profile",
        is_public: false,
      });
    });
  });
});

describe("Profile detail page", () => {
  it("renders profile stats, the MCP endpoint and installed servers", async () => {
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url === "/api/profiles/p1") {
        return jsonResponse({
          profile: {
            id: "p1",
            name: "default",
            description: "My tools",
            is_public: false,
            created_at: "2026-01-01T00:00:00.000Z",
            modified_at: "2026-01-02T00:00:00.000Z",
            servers: [
              {
                id: "i1",
                name: "weather",
                server_name: "Weather API",
                status: "active",
                transport: "http",
                auth_type: "none",
                created_at: "2026-01-03T00:00:00.000Z",
                allowed_tools: [
                  { name: "search", enabled: true },
                  { name: "read", enabled: false },
                ],
              },
            ],
          },
        });
      }
      return jsonResponse({});
    });
    vi.stubGlobal("fetch", fetchMock);

    render(
      <MemoryRouter initialEntries={["/profiles/p1?install_success=true&server=Weather%20API"]}>
        <Routes>
          <Route path="/profiles/:profileId" element={<ProfileDetailPage />} />
        </Routes>
      </MemoryRouter>,
    );

    expect(await screen.findByRole("heading", { name: "default" })).toBeInTheDocument();
    expect(
      screen.getByText('Successfully installed "Weather API" to this profile!'),
    ).toBeInTheDocument();
    expect(screen.getByText("1 active")).toBeInTheDocument();
    expect(screen.getByText("MCP Endpoint URL")).toBeInTheDocument();
    expect(screen.getByText("weather")).toBeInTheDocument();
    expect(screen.getByText("Weather API")).toBeInTheDocument();
    expect(screen.getByText("1 of 2 tools enabled")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Install Server" })).toHaveAttribute(
      "href",
      "/mcp-servers/view",
    );
  });
});
