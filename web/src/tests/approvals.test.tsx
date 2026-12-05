import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { afterEach, describe, expect, it, vi } from "vitest";
import ApprovalsPage from "@/pages/approvals/manage";
import ApprovalDetailPage from "@/pages/approvals/detail";
import { RiskPolicySection } from "@/components/gateway/risk-policy-section";
import type { Proposal } from "@/lib/types";

function jsonResponse(data: unknown, status = 200): Response {
  return {
    ok: status >= 200 && status < 300,
    status,
    json: async () => data,
    headers: new Headers(),
  } as unknown as Response;
}

const proposal: Proposal = {
  id: "proposal-1",
  profile_id: "profile-1",
  tool_name: "ops__restart_service",
  upstream_tool: "restart_service",
  arguments: { service_id: "svc-001" },
  risk: "destructive",
  effect: "Restart service svc-001",
  effect_generic: true,
  state: "pending",
  created_at: new Date().toISOString(),
  expires_at: new Date(Date.now() + 10 * 60 * 1000).toISOString(),
  approval_url: "http://localhost/approvals/proposal-1",
};

function renderAt(path: string) {
  return render(
    <MemoryRouter initialEntries={[path]}>
      <Routes>
        <Route path="/approvals" element={<ApprovalsPage />} />
        <Route path="/approvals/:proposalId" element={<ApprovalDetailPage />} />
      </Routes>
    </MemoryRouter>,
  );
}

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("Approvals", () => {
  it("shows the effect and approves a destructive proposal only after confirmation", async () => {
    const user = userEvent.setup();
    let decided = false;
    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      const method = init?.method ?? "GET";
      if (method === "GET" && url === "/api/gateway/proposals?state=pending") {
        return jsonResponse({ proposals: decided ? [] : [proposal] });
      }
      if (method === "POST" && url === "/api/gateway/proposals/proposal-1/approve") {
        decided = true;
        return jsonResponse({ ...proposal, state: "executed" });
      }
      if (url === "/api/profiles") {
        return jsonResponse({ profiles: [{ id: "profile-1", name: "Ops" }] });
      }
      return jsonResponse({});
    });
    vi.stubGlobal("fetch", fetchMock);
    const approvals = () =>
      fetchMock.mock.calls.filter(([url]) => String(url).endsWith("/approve"));

    renderAt("/approvals");

    expect(await screen.findByText("Restart service svc-001")).toBeInTheDocument();
    expect(screen.getByText("Generic description: check the raw arguments")).toBeInTheDocument();
    expect(screen.getByText("Destructive")).toBeInTheDocument();
    expect(await screen.findByRole("link", { name: "Ops" })).toBeInTheDocument();
    expect(screen.getByText(/"service_id": "svc-001"/)).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Approve" }));
    const dialog = await screen.findByRole("alertdialog");
    expect(approvals()).toHaveLength(0);

    await user.click(within(dialog).getByRole("button", { name: "Approve and run" }));

    expect(await screen.findByText("Nothing waiting for approval")).toBeInTheDocument();
    expect(approvals()).toHaveLength(1);
    expect(screen.getByRole("link", { name: "View result" })).toHaveAttribute(
      "href",
      "/approvals/proposal-1",
    );
  });

  it("shows the result of an executed proposal without decision buttons", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL) =>
        String(input) === "/api/gateway/proposals/proposal-1"
          ? jsonResponse({ ...proposal, state: "executed", result: { status: "restarted" } })
          : jsonResponse({}),
      ),
    );

    renderAt("/approvals/proposal-1");

    expect(await screen.findByText(/"status": "restarted"/)).toBeInTheDocument();
    expect(screen.getByText("Executed")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Approve" })).not.toBeInTheDocument();
  });

  it("disables the decision buttons once a proposal has expired", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async () =>
        jsonResponse({ ...proposal, expires_at: new Date(Date.now() - 1000).toISOString() }),
      ),
    );

    renderAt("/approvals/proposal-1");

    expect(await screen.findByRole("button", { name: "Approve" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Reject" })).toBeDisabled();
  });
});

describe("Risk policy section", () => {
  it("saves the risk class and effect template of one tool", async () => {
    const user = userEvent.setup();
    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      if ((init?.method ?? "GET") === "GET") {
        return jsonResponse({
          policies: [
            {
              tool_name: "restart_service",
              risk: "write",
              effect_template: null,
              source: "default",
            },
          ],
        });
      }
      return jsonResponse({ url: String(input) });
    });
    vi.stubGlobal("fetch", fetchMock);

    render(<RiskPolicySection serverId="server-1" />);

    await user.selectOptions(
      await screen.findByLabelText("Risk for restart_service"),
      "destructive",
    );
    await user.type(screen.getByLabelText("Effect template for restart_service"), "Restart it");
    await user.click(screen.getByRole("button", { name: "Save policy for restart_service" }));

    await waitFor(() => expect(screen.getByText("policy")).toBeInTheDocument());
    const [url, init] = fetchMock.mock.calls.find(([, i]) => i?.method === "PUT")!;
    expect(String(url)).toBe("/api/gateway/policies/server-1/restart_service");
    expect(JSON.parse(String(init?.body))).toEqual({
      risk: "destructive",
      effect_template: "Restart it",
    });
  });
});
