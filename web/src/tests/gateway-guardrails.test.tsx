import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { afterEach, describe, expect, it, vi } from "vitest";
import GuardrailsPage from "@/pages/gateway/guardrails";
import type { GuardrailProvider, GuardrailTestResult } from "@/lib/types";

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

const provider: GuardrailProvider = {
  id: "g1",
  name: "soc-webhook",
  kind: "webhook",
  url: "http://127.0.0.1:8834/check",
  has_auth: true,
  phases: ["tool_response"],
  action: "block",
  timeout_ms: 3000,
  fail_mode: "closed",
  enabled: true,
  order: 0,
} as unknown as GuardrailProvider;

const testResult: GuardrailTestResult = {
  action: "redact",
  text: "key internal-secret-1 redacted",
  findings: [
    { kind: "secret", detail: "internal-secret-1", provider: "" },
    { kind: "card_number", detail: "matched", provider: "soc-webhook" },
  ],
};

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

function renderPage() {
  return render(
    <MemoryRouter initialEntries={["/gateway/guardrails"]}>
      <Routes>
        <Route path="/gateway/guardrails" element={<GuardrailsPage />} />
      </Routes>
    </MemoryRouter>,
  );
}
describe("guardrails page", () => {
  it("lists providers with phases, action and fail mode", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL) => {
        const url = String(input);
        if (url.startsWith("/api/guardrails/providers"))
          return jsonResponse({ providers: [provider] });
        if (url.startsWith("/api/guardrails/settings"))
          return jsonResponse({ tool_result_injection: "flag" });
        return jsonResponse({});
      }),
    );
    renderPage();
    await waitFor(() =>
      expect(screen.getByTestId("guardrail-provider-soc-webhook")).toBeInTheDocument(),
    );
    expect(screen.getByText("Tool Response")).toBeInTheDocument();
    expect(screen.getByText("fail closed")).toBeInTheDocument();
    expect(
      screen.getByText("Flag: pass the result, record the finding (today's behaviour)"),
    ).toBeInTheDocument();
  });

  it("creates a provider with phases and fail mode", async () => {
    const user = userEvent.setup();
    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      const method = (init?.method ?? "GET").toUpperCase();
      if (method === "POST" && url === "/api/guardrails/providers")
        return jsonResponse(provider, 201);
      if (url.startsWith("/api/guardrails/providers")) return jsonResponse({ providers: [] });
      if (url.startsWith("/api/guardrails/settings"))
        return jsonResponse({ tool_result_injection: "flag" });
      return jsonResponse({});
    });
    vi.stubGlobal("fetch", fetchMock);
    renderPage();
    await waitFor(() =>
      expect(screen.getAllByRole("button", { name: /new provider/i })[0]).toBeInTheDocument(),
    );
    await user.click(screen.getAllByRole("button", { name: /new provider/i })[0]);
    await user.type(screen.getByLabelText("Name"), "mock");
    await user.type(screen.getByLabelText("URL"), "http://127.0.0.1:8834/check");
    await user.click(screen.getByRole("button", { name: /save provider/i }));
    await waitFor(() => {
      const call = fetchMock.mock.calls.find(
        ([input, init]) => String(input) === "/api/guardrails/providers" && init?.method === "POST",
      );
      expect(call).toBeTruthy();
      const body = JSON.parse(String(call?.[1]?.body));
      expect(body.name).toBe("mock");
      expect(body.phases).toEqual(["tool_response"]);
      expect(body.fail_mode).toBe("open");
    });
  });

  it("runs the test box and shows the action with provider findings", async () => {
    const user = userEvent.setup();
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
        const url = String(input);
        const method = (init?.method ?? "GET").toUpperCase();
        if (method === "POST" && url === "/api/guardrails/test") return jsonResponse(testResult);
        if (url.startsWith("/api/guardrails/providers")) return jsonResponse({ providers: [] });
        if (url.startsWith("/api/guardrails/settings"))
          return jsonResponse({ tool_result_injection: "flag" });
        return jsonResponse({});
      }),
    );
    renderPage();
    await waitFor(() => expect(screen.getByTestId("guardrail-test-box")).toBeInTheDocument());
    await user.type(screen.getByLabelText("Sample text"), "internal-secret-1");
    await user.click(screen.getByRole("button", { name: /run the chain/i }));
    await waitFor(() => expect(screen.getByTestId("guardrail-test-result")).toBeInTheDocument());
    expect(screen.getByText("redact")).toBeInTheDocument();
    expect(screen.getByText(/soc-webhook/)).toBeInTheDocument();
  });

  it("switches prompt injection from flag to block", async () => {
    const user = userEvent.setup();
    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      const method = (init?.method ?? "GET").toUpperCase();
      if (method === "PUT" && url === "/api/guardrails/settings")
        return jsonResponse({
          tool_result_injection:
            (init?.body && JSON.parse(String(init.body)).tool_result_injection) ?? "flag",
        });
      if (url.startsWith("/api/guardrails/providers")) return jsonResponse({ providers: [] });
      if (url.startsWith("/api/guardrails/settings"))
        return jsonResponse({ tool_result_injection: "flag" });
      return jsonResponse({});
    });
    vi.stubGlobal("fetch", fetchMock);
    renderPage();
    await waitFor(() =>
      expect(
        screen.getByLabelText("Flag: pass the result, record the finding (today's behaviour)"),
      ).toBeChecked(),
    );
    await user.click(screen.getByLabelText("Block: refuse the result and tell the agent why"));
    await waitFor(() => {
      const call = fetchMock.mock.calls.find(
        ([input, init]) => String(input) === "/api/guardrails/settings" && init?.method === "PUT",
      );
      expect(call).toBeTruthy();
      expect(JSON.parse(String(call?.[1]?.body)).tool_result_injection).toBe("block");
    });
  });
});
