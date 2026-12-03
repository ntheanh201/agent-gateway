import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import ApiKeysCreatePage from "@/pages/api-keys/create";
import ApiKeysManagePage from "@/pages/api-keys/manage";
import ClientAppsManagePage from "@/pages/client-apps/manage";

function json(data: unknown, status = 200): Response {
  return {
    ok: status >= 200 && status < 300,
    status,
    json: async () => data,
  } as Response;
}

type Handler = (url: string, method: string, body: unknown) => Response | undefined;

const fetchMock = vi.fn();

function installFetch(handler: Handler) {
  fetchMock.mockImplementation(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url =
      typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
    const method = (init?.method ?? "GET").toUpperCase();
    let body: unknown;
    if (typeof init?.body === "string") {
      try {
        body = JSON.parse(init.body);
      } catch {
        body = init.body;
      }
    }
    const response = handler(url, method, body);
    if (!response) throw new Error(`Unhandled ${method} ${url}`);
    return response;
  });
}

beforeEach(() => {
  fetchMock.mockReset();
  vi.stubGlobal("fetch", fetchMock);
  vi.stubGlobal(
    "ResizeObserver",
    class {
      observe() {}
      unobserve() {}
      disconnect() {}
    },
  );
});

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("API key creation", () => {
  it("submits scopes and reveals the one-time secret", async () => {
    const user = userEvent.setup();
    installFetch((url, method, body) => {
      if (url === "/api/api-keys" && method === "POST") {
        expect(body).toEqual({
          name: "Production",
          scopes: ["read", "write"],
          expires_at: null,
        });
        return json({
          api_key: {
            id: "k1",
            name: "Production",
            scopes: ["read", "write"],
            expires_at: null,
            created_at: "2026-01-01T00:00:00.000Z",
            key: "mcpr_secret_value",
          },
        });
      }
      return undefined;
    });

    render(
      <MemoryRouter initialEntries={["/api-keys/create"]}>
        <Routes>
          <Route path="/api-keys/create" element={<ApiKeysCreatePage />} />
          <Route path="/api-keys/manage" element={<div>API Keys Destination</div>} />
        </Routes>
      </MemoryRouter>,
    );

    await user.type(await screen.findByLabelText("API Key Name"), "Production");
    await user.click(screen.getByRole("switch", { name: "Never expires" }));
    await user.click(screen.getByRole("checkbox", { name: "Write" }));
    await user.click(screen.getByRole("button", { name: "Create API Key" }));

    expect(await screen.findByText("API Key Created Successfully")).toBeInTheDocument();
    expect(
      screen.getByText(
        "This is your new API key. Copy it now - you won't be able to see it again.",
      ),
    ).toBeInTheDocument();
    expect(screen.getByDisplayValue("mcpr_secret_value")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Copy" })).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Continue to Manage API Keys" }));
    expect(await screen.findByText("API Keys Destination")).toBeInTheDocument();
  });

  it("requires a name before submitting", async () => {
    const user = userEvent.setup();
    installFetch(() => undefined);
    render(
      <MemoryRouter initialEntries={["/api-keys/create"]}>
        <Routes>
          <Route path="/api-keys/create" element={<ApiKeysCreatePage />} />
        </Routes>
      </MemoryRouter>,
    );

    await user.click(await screen.findByRole("button", { name: "Create API Key" }));
    expect(await screen.findByText("API Key name is required")).toBeInTheDocument();
  });
});

describe("API keys manage page", () => {
  it("renders keys and deletes one after confirmation", async () => {
    const user = userEvent.setup();
    installFetch((url, method) => {
      if (url === "/api/api-keys" && method === "GET") {
        return json({
          api_keys: [
            {
              id: "k1",
              name: "ci",
              scopes: ["read"],
              last_used_at: null,
              expires_at: null,
              created_at: "2026-01-01T00:00:00.000Z",
              modified_at: "2026-01-01T00:00:00.000Z",
              is_expired: false,
            },
            {
              id: "k2",
              name: "old",
              scopes: ["read", "write"],
              last_used_at: "2026-02-01T00:00:00.000Z",
              expires_at: "2026-02-02T00:00:00.000Z",
              created_at: "2026-01-01T00:00:00.000Z",
              modified_at: "2026-01-01T00:00:00.000Z",
              is_expired: true,
            },
          ],
        });
      }
      if (url === "/api/api-keys/k1" && method === "DELETE") return json({ success: true });
      return undefined;
    });

    render(
      <MemoryRouter initialEntries={["/api-keys/manage"]}>
        <Routes>
          <Route path="/api-keys/manage" element={<ApiKeysManagePage />} />
        </Routes>
      </MemoryRouter>,
    );

    expect(await screen.findByText("ci")).toBeInTheDocument();
    expect(screen.getByText("old")).toBeInTheDocument();
    expect(screen.getByText("Expired")).toBeInTheDocument();
    expect(screen.getByText("You have 2 API keys.")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Delete ci" }));
    const dialog = await screen.findByRole("alertdialog");
    expect(within(dialog).getByText("Delete API Key")).toBeInTheDocument();
    await user.click(within(dialog).getByRole("button", { name: "Delete" }));

    await waitFor(() => {
      expect(screen.queryByText("ci")).not.toBeInTheDocument();
    });
  });
});

describe("Client applications", () => {
  it("renders authorized apps and install instructions for agents", async () => {
    const user = userEvent.setup();
    installFetch((url, method) => {
      if (url === "/api/oauth/clients" && method === "GET") {
        return json({
          clients: [
            {
              id: "c1",
              clientId: "mcprelay_ci_123",
              name: "MCP Inspector",
              clientUri: "http://localhost:6274",
              authorizedAt: "2026-01-01T00:00:00.000Z",
              lastUsed: null,
              scope: "read",
              hasActiveToken: true,
            },
          ],
        });
      }
      return undefined;
    });

    render(
      <MemoryRouter initialEntries={["/client-apps/manage"]}>
        <Routes>
          <Route path="/client-apps/manage" element={<ClientAppsManagePage />} />
        </Routes>
      </MemoryRouter>,
    );

    expect(await screen.findByText("Authorizations")).toBeInTheDocument();
    expect(screen.getByText("MCP Inspector")).toBeInTheDocument();
    expect(screen.getByText("Client ID: mcprelay_ci_123")).toBeInTheDocument();
    expect(screen.getByText("Client Applications")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Claude Code" }));
    expect(await screen.findByText("Install MCP Server in Claude Code")).toBeInTheDocument();
    expect(screen.getByText(/claude mcp add -t http default/)).toBeInTheDocument();
  });
});
