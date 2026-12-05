import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { afterEach, describe, expect, it, vi } from "vitest";
import GatewayOverviewPage from "@/pages/gateway/overview";
import type { GatewayStats } from "@/pages/gateway/overview";

function jsonResponse(data: unknown, status = 200): Response {
  return {
    ok: status >= 200 && status < 300,
    status,
    json: async () => data,
    headers: new Headers(),
  } as unknown as Response;
}

const stats: GatewayStats = {
  by_decision: { allowed: 2, blocked: 1 },
  by_risk: { read: 2 },
  top_tools: [],
  proposals: {},
  findings: {},
  by_agent: [],
  hourly: [],
};

const events = [
  {
    id: 1,
    ts: new Date().toISOString(),
    profile_id: null,
    user_id: null,
    client: "apikey:test",
    agent_id: null,
    agent_name: null,
    tool_name: "ops_list_incidents",
    server_id: null,
    risk: "read",
    decision: "allowed",
    proposal_id: null,
    latency_ms: 12,
    findings: [],
    args_preview: {},
    result_preview: "ok",
    policy_id: "p1",
    policy_name: "allow-ops-reads",
    policy_effect: "allow",
    policy_audit: [
      { policy_id: "p2", policy_name: "no-ops-after-hours", effect: "deny", scope: "global" },
    ],
  },
  {
    id: 2,
    ts: new Date().toISOString(),
    profile_id: null,
    user_id: null,
    client: "session",
    agent_id: null,
    agent_name: null,
    tool_name: "ops_list_hosts",
    server_id: null,
    risk: "read",
    decision: "allowed",
    proposal_id: null,
    latency_ms: 5,
    findings: [],
    args_preview: {},
    result_preview: "ok",
  },
];

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("gateway overview policy columns", () => {
  it("shows the deciding policy and the would-have audit hits in the event detail", async () => {
    const user = userEvent.setup();
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL) => {
        const url = String(input);
        if (url.startsWith("/api/gateway/events")) return jsonResponse({ events });
        if (url.startsWith("/api/gateway/stats")) return jsonResponse(stats);
        return jsonResponse({});
      }),
    );
    render(
      <MemoryRouter initialEntries={["/gateway"]}>
        <Routes>
          <Route path="/gateway" element={<GatewayOverviewPage />} />
        </Routes>
      </MemoryRouter>,
    );
    await waitFor(() => expect(screen.getByText("ops_list_incidents")).toBeInTheDocument());
    await user.click(screen.getByText("ops_list_incidents"));
    const policy = screen.getByTestId("event-policy");
    expect(within(policy).getByText("allow-ops-reads")).toBeInTheDocument();
    const audit = screen.getByTestId("event-policy-audit");
    expect(within(audit).getByText("no-ops-after-hours")).toBeInTheDocument();
    expect(audit).toHaveTextContent(/would have deny/i);
    // The second event has no policy section.
    await user.click(screen.getByText("ops_list_hosts"));
    expect(screen.queryByTestId("event-policy")).not.toBeInTheDocument();
  });
});
