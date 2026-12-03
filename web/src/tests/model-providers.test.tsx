import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { ReactNode } from "react";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { AuthProvider } from "@/contexts/auth";
import { RBACProvider } from "@/contexts/rbac";
import ModelProvidersCreatePage from "@/pages/model-providers/create";
import ModelProvidersManagePage from "@/pages/model-providers/manage";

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

function requestBody(method: string, path: string): unknown {
  const call = fetchMock.mock.calls.find(([input, init]) => {
    const url =
      typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
    const callMethod = ((init as RequestInit | undefined)?.method ?? "GET").toUpperCase();
    return url === path && callMethod === method;
  });
  if (!call) return undefined;
  const raw = (call[1] as RequestInit | undefined)?.body;
  return typeof raw === "string" ? JSON.parse(raw) : undefined;
}

const session = {
  authenticated: true,
  user: {
    id: "u1",
    email: "alice@example.com",
    username: "alice",
    name: "Alice",
  },
  expires_at: Math.floor(Date.now() / 1000) + 3600,
};

function rbacMe(withCapability = true) {
  return {
    user_id: "u1",
    roles: [],
    capabilities: withCapability
      ? [
          {
            id: "c1",
            name: "manage-model-providers",
            description: null,
            is_sensitive: true,
          },
        ]
      : [],
    timestamp: "2026-01-01T00:00:00.000Z",
  };
}

function renderPage(element: ReactNode, path: string) {
  return render(
    <AuthProvider>
      <RBACProvider>
        <MemoryRouter initialEntries={[path]}>
          <Routes>
            <Route path={path} element={element} />
            <Route
              path="/model-providers/manage"
              element={<div>Manage Providers Destination</div>}
            />
          </Routes>
        </MemoryRouter>
      </RBACProvider>
    </AuthProvider>,
  );
}

const createdProvider = {
  id: "mp1",
  name: "prod-anthropic",
  provider_type: "anthropic" as const,
  base_url: null,
  settings: { model: "claude-sonnet-4-0", max_tokens: 4096 },
  created_at: "2026-01-01T00:00:00.000Z",
  modified_at: "2026-01-01T00:00:00.000Z",
};

beforeEach(() => {
  fetchMock.mockReset();
  vi.stubGlobal("fetch", fetchMock);
});

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("Model provider creation", () => {
  it("validates the configuration and creates the provider", async () => {
    const user = userEvent.setup();
    installFetch((url, method, body) => {
      if (url === "/api/auth/session" && method === "GET") return json(session);
      if (url === "/api/rbac/me" && method === "GET") return json(rbacMe(true));
      if (url === "/api/model-providers/validate" && method === "POST") {
        expect(body).toMatchObject({
          provider_type: "anthropic",
          settings: { model: "claude-sonnet-4-0", max_tokens: 4096 },
          secrets: { key: "sk-test" },
        });
        return json({ valid: true, message: "Provider configuration is valid" });
      }
      if (url === "/api/model-providers" && method === "POST") {
        expect(body).toMatchObject({
          name: "prod-anthropic",
          provider_type: "anthropic",
          settings: { model: "claude-sonnet-4-0", max_tokens: 4096 },
          secrets: { key: "sk-test" },
        });
        return json({ provider: createdProvider });
      }
      return undefined;
    });

    renderPage(<ModelProvidersCreatePage />, "/model-providers/create");

    await user.type(await screen.findByLabelText("Provider Name"), "prod-anthropic");
    await user.type(screen.getByLabelText("API Key"), "sk-test");

    await user.click(screen.getByRole("button", { name: "Test Configuration" }));
    expect(await screen.findByText("Provider configuration is valid")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Create Provider" }));
    expect(await screen.findByText("Manage Providers Destination")).toBeInTheDocument();

    expect(requestBody("POST", "/api/model-providers")).toMatchObject({
      name: "prod-anthropic",
      provider_type: "anthropic",
      secrets: { key: "sk-test" },
    });
  });

  it("requires an API key before testing", async () => {
    const user = userEvent.setup();
    installFetch((url, method) => {
      if (url === "/api/auth/session" && method === "GET") return json(session);
      if (url === "/api/rbac/me" && method === "GET") return json(rbacMe(true));
      return undefined;
    });

    renderPage(<ModelProvidersCreatePage />, "/model-providers/create");
    await user.type(await screen.findByLabelText("Provider Name"), "prod-anthropic");
    await user.click(screen.getByRole("button", { name: "Test Configuration" }));
    expect(await screen.findByText("API key is required")).toBeInTheDocument();
  });

  it("shows the formatted provider response for debugging", async () => {
    const user = userEvent.setup();
    installFetch((url, method) => {
      if (url === "/api/auth/session" && method === "GET") return json(session);
      if (url === "/api/rbac/me" && method === "GET") return json(rbacMe(true));
      if (url === "/api/model-providers/validate" && method === "POST") {
        return json({
          valid: false,
          message:
            "Provider request failed (HTTP 400): The supported API model names are deepseek-flash, deepseek-v4-pro, but you passed deepseek-flash1.",
          provider_response:
            '{\n  "error": {\n    "code": "invalid_request_error",\n    "message": "bad model"\n  }\n}',
        });
      }
      return undefined;
    });

    renderPage(<ModelProvidersCreatePage />, "/model-providers/create");
    await user.type(await screen.findByLabelText("Provider Name"), "prod-anthropic");
    await user.type(screen.getByLabelText("API Key"), "sk-test");
    await user.click(screen.getByRole("button", { name: "Test Configuration" }));

    expect(await screen.findByText(/Provider request failed \(HTTP 400\)/)).toBeInTheDocument();
    expect(screen.getByText("Show provider response")).toBeInTheDocument();
    expect(
      screen.getByText(/"code": "invalid_request_error"/, { selector: "pre" }),
    ).toBeInTheDocument();
  });
});

describe("Model providers manage page", () => {
  it("lists providers and shows the RBAC access denied state", async () => {
    installFetch((url, method) => {
      if (url === "/api/auth/session" && method === "GET") return json(session);
      if (url === "/api/rbac/me" && method === "GET") return json(rbacMe(true));
      if (url === "/api/model-providers" && method === "GET") {
        return json({ providers: [createdProvider] });
      }
      return undefined;
    });

    const { unmount } = render(
      <AuthProvider>
        <RBACProvider>
          <MemoryRouter initialEntries={["/model-providers/manage"]}>
            <Routes>
              <Route path="/model-providers/manage" element={<ModelProvidersManagePage />} />
            </Routes>
          </MemoryRouter>
        </RBACProvider>
      </AuthProvider>,
    );

    expect(await screen.findByText("prod-anthropic")).toBeInTheDocument();
    expect(screen.getByText("Anthropic")).toBeInTheDocument();
    expect(screen.getByText("Claude Sonnet 4")).toBeInTheDocument();
    expect(screen.getByText("4096")).toBeInTheDocument();
    unmount();
  });

  it("denies access without the capability", async () => {
    installFetch((url, method) => {
      if (url === "/api/auth/session" && method === "GET") return json(session);
      if (url === "/api/rbac/me" && method === "GET") return json(rbacMe(false));
      return undefined;
    });

    renderPage(<ModelProvidersManagePage />, "/model-providers/manage");

    expect(await screen.findByText("Access Denied")).toBeInTheDocument();
    expect(
      screen.getByText("You don't have permission to manage model providers."),
    ).toBeInTheDocument();
  });

  it("deletes a provider after confirmation", async () => {
    const user = userEvent.setup();
    let deleted = false;
    installFetch((url, method) => {
      if (url === "/api/auth/session" && method === "GET") return json(session);
      if (url === "/api/rbac/me" && method === "GET") return json(rbacMe(true));
      if (url === "/api/model-providers" && method === "GET") {
        return json({ providers: deleted ? [] : [createdProvider] });
      }
      if (url === "/api/model-providers/mp1" && method === "DELETE") {
        deleted = true;
        return json({ success: true });
      }
      return undefined;
    });

    renderPage(<ModelProvidersManagePage />, "/model-providers/manage");

    await user.click(await screen.findByRole("button", { name: "Delete prod-anthropic" }));
    const dialog = await screen.findByRole("alertdialog");
    expect(within(dialog).getByText("Delete Model Provider")).toBeInTheDocument();
    await user.click(within(dialog).getByRole("button", { name: "Delete" }));

    await waitFor(() => {
      expect(screen.queryByText("prod-anthropic")).not.toBeInTheDocument();
    });
  });
});
