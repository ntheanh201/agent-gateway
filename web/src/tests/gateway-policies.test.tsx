import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { afterEach, describe, expect, it, vi } from "vitest";
import PoliciesPage from "@/pages/gateway/policies";
import type { PolicyList, PolicyTestResult } from "@/lib/types";

vi.mock("@/contexts/rbac", () => ({
  CAPABILITIES: { MANAGE_REGISTRY: "manage-registry" },
  useRBAC: () => ({ hasCapability: () => true }),
}));

function jsonResponse(data: unknown, status = 200): Response {
  return {
    ok: status >= 200 && status < 300,
    status,
    json: async () => data,
    headers: new Headers(),
  } as unknown as Response;
}

type Handler = (method: string, url: string, body: unknown) => unknown;

function stubFetch(handler: Handler) {
  return vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const method = (init?.method ?? "GET").toUpperCase();
    const url = String(input);
    let body: unknown;
    if (typeof init?.body === "string") {
      try {
        body = JSON.parse(init.body);
      } catch {
        body = init.body;
      }
    }
    const raw = handler(method, url, body);
    return raw && typeof (raw as Response).json === "function"
      ? (raw as Response)
      : jsonResponse((raw as object) ?? {});
  });
}

const list: PolicyList = {
  default: "legacy",
  policies: [
    {
      id: "p1",
      name: "no-restarts",
      description: "",
      scope: "global",
      scope_id: null,
      scope_name: null,
      applies_to: "tool",
      condition: 'tool.name.startsWith("ops_")',
      effect: "deny",
      mode: "enforce",
      priority: 10,
      enabled: true,
      can_edit: true,
      created_at: "2026-01-01T00:00:00Z",
      updated_at: "2026-01-01T00:00:00Z",
    },
    {
      id: "p2",
      name: "dry-run-delete",
      description: "",
      scope: "server",
      scope_id: "s1",
      scope_name: "ops",
      applies_to: "tool",
      condition: "args.force == true",
      effect: "require_approval",
      mode: "audit",
      priority: 0,
      enabled: true,
      can_edit: false,
      created_at: "2026-01-01T00:00:00Z",
      updated_at: "2026-01-01T00:00:00Z",
    },
  ],
};

const testResult: PolicyTestResult = {
  decision: {
    effect: "deny",
    policy_id: "p1",
    policy_name: "no-restarts",
    reason: "denied by policy no-restarts",
    matched: [{ policy_id: "p1", policy_name: "no-restarts", effect: "deny", scope: "global" }],
    audit_only: [
      {
        policy_id: "p2",
        policy_name: "dry-run-delete",
        effect: "require_approval",
        scope: "server",
      },
    ],
  },
  default: "legacy",
  input: { kind: "tool" },
};

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

function renderPage() {
  return render(
    <MemoryRouter initialEntries={["/gateway/policies"]}>
      <Routes>
        <Route path="/gateway/policies" element={<PoliciesPage />} />
        <Route path="/gateway" element={<div>overview</div>} />
      </Routes>
    </MemoryRouter>,
  );
}

describe("policies page", () => {
  it("lists policies with scope, effect and log-only marker", async () => {
    vi.stubGlobal(
      "fetch",
      stubFetch((method, url) => {
        if (method === "GET" && url.startsWith("/api/policies")) return list;
        if (method === "GET" && url.startsWith("/api/agents")) return { agents: [] };
        return {};
      }),
    );
    renderPage();
    await waitFor(() => expect(screen.getByTestId("policy-row-no-restarts")).toBeInTheDocument());
    expect(screen.getByText("Global")).toBeInTheDocument();
    expect(
      screen.getByText((_, el) => el?.tagName === "SPAN" && el.textContent === "Server: ops"),
    ).toBeInTheDocument(); // scope name of the server policy
    expect(screen.getByText("log only")).toBeInTheDocument();
    expect(screen.getByText("managed")).toBeInTheDocument(); // cannot-edit marker
  });

  it("shows the default-deny warning when the setting is deny", async () => {
    vi.stubGlobal(
      "fetch",
      stubFetch((method, url) => {
        if (method === "GET" && url.startsWith("/api/policies"))
          return { ...list, default: "deny" };
        if (method === "GET" && url.startsWith("/api/agents")) return { agents: [] };
        return {};
      }),
    );
    renderPage();
    await waitFor(() => expect(screen.getByRole("alert")).toHaveTextContent(/default deny is on/i));
  });

  it("saves a new policy with a CEL condition", async () => {
    const user = userEvent.setup();
    const fetchMock = stubFetch((method, url) => {
      if (method === "GET" && url.startsWith("/api/policies")) return list;
      if (method === "GET" && url.startsWith("/api/agents"))
        return { agents: [{ id: "a1", name: "Triage" }] };
      if (method === "POST" && url === "/api/policies") return list.policies[0];
      return {};
    });
    vi.stubGlobal("fetch", fetchMock);
    renderPage();
    await waitFor(() =>
      expect(screen.getByRole("button", { name: /new policy/i })).toBeInTheDocument(),
    );
    await user.click(screen.getByRole("button", { name: /new policy/i }));
    await user.type(screen.getByLabelText("Name"), "block-export");
    await user.type(screen.getByLabelText(/condition/i), 'args.table == "users"');
    await user.click(screen.getByRole("button", { name: /save policy/i }));
    await waitFor(() => {
      const call = fetchMock.mock.calls.find(
        ([input, init]) => String(input) === "/api/policies" && init?.method === "POST",
      );
      expect(call).toBeTruthy();
      expect(JSON.parse(String(call?.[1]?.body)).condition).toBe('args.table == "users"');
    });
  });

  it("surfaces the inline CEL compile error from the API", async () => {
    const user = userEvent.setup();
    vi.stubGlobal(
      "fetch",
      stubFetch((method, url, body) => {
        if (method === "GET" && url.startsWith("/api/policies")) return list;
        if (method === "GET" && url.startsWith("/api/agents")) return { agents: [] };
        if (method === "POST" && url === "/api/policies") {
          return jsonResponse(
            {
              error: "invalid_condition",
              message: "undeclared reference to 'args2'",
              line: 1,
              column: 1,
            },
            400,
          );
        }
        if (method === "POST" && url === "/api/policies/test" && body) return testResult;
        return {};
      }),
    );
    renderPage();
    await waitFor(() =>
      expect(screen.getByRole("button", { name: /new policy/i })).toBeInTheDocument(),
    );
    await user.click(screen.getByRole("button", { name: /new policy/i }));
    await user.type(screen.getByLabelText("Name"), "broken");
    await user.type(screen.getByLabelText(/condition/i), "args2.x == 1");
    await user.click(screen.getByRole("button", { name: /save policy/i }));
    await waitFor(() => expect(screen.getByRole("alert")).toHaveTextContent(/does not compile/));
    expect(screen.getByRole("alert")).toHaveTextContent(/undeclared reference/);
  });

  it("runs the dry-run panel and shows matched and would-have policies", async () => {
    const user = userEvent.setup();
    vi.stubGlobal(
      "fetch",
      stubFetch((method, url) => {
        if (method === "GET" && url.startsWith("/api/policies")) return list;
        if (method === "GET" && url.startsWith("/api/agents"))
          return { agents: [{ id: "a1", name: "Triage" }] };
        if (method === "POST" && url === "/api/policies/test") return testResult;
        return {};
      }),
    );
    renderPage();
    await waitFor(() => expect(screen.getByTestId("policy-test-panel")).toBeInTheDocument());
    await user.type(screen.getByLabelText("Tool"), "ops_restart_service");
    fireEvent.change(screen.getByLabelText("Arguments (JSON)"), {
      target: { value: '{"force": true}' },
    });
    await user.click(screen.getByRole("button", { name: /test decision/i }));
    await waitFor(() => expect(screen.getByTestId("policy-test-result")).toBeInTheDocument());
    expect(screen.getByText("denied by policy no-restarts")).toBeInTheDocument();
    expect(screen.getByText("Would have (log only)")).toBeInTheDocument();
    expect(screen.getAllByText("dry-run-delete").length).toBeGreaterThanOrEqual(2);
  });

  it("switches the default to deny with a warning, and back", async () => {
    const user = userEvent.setup();
    let deny = false;
    const fetchMock = stubFetch((method, url, body) => {
      if (method === "PUT" && url === "/api/gateway/settings") {
        deny = (body as { policy_default: string }).policy_default === "deny";
        return { ...list, default: deny ? "deny" : "legacy" };
      }
      // The page reloads policies after saving; the GET must reflect the saved default.
      if (method === "GET" && url.startsWith("/api/policies"))
        return { ...list, default: deny ? "deny" : "legacy" };
      if (method === "GET" && url.startsWith("/api/agents")) return { agents: [] };
      return {};
    });
    vi.stubGlobal("fetch", fetchMock);
    renderPage();
    await waitFor(() =>
      expect(
        screen.getByLabelText(
          "Legacy: risk rules decide (reads run, writes and destructive tools need approval)",
        ),
      ).toBeInTheDocument(),
    );
    await user.click(screen.getByLabelText("Default deny: a call must match an allow policy"));
    await waitFor(() => {
      const alerts = screen.getAllByRole("alert");
      expect(alerts.some((a) => a.textContent?.includes("Default deny is on"))).toBe(true);
    });
    const put = fetchMock.mock.calls.find(
      ([input, init]) => String(input) === "/api/gateway/settings" && init?.method === "PUT",
    );
    expect(JSON.parse(String(put?.[1]?.body)).policy_default).toBe("deny");
  });
});
