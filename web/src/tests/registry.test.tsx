import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { afterEach, describe, expect, it, vi } from "vitest";
import RegistryPendingPage from "@/pages/registry/pending";

function jsonResponse(data: unknown, status = 200): Response {
  return {
    ok: status >= 200 && status < 300,
    status,
    json: async () => data,
    headers: new Headers(),
  } as unknown as Response;
}

const pendingServer = {
  id: "server-1",
  name: "Weather API",
  description: "Weather tools",
  endpoint: "https://example.com/mcp",
  transport: "http",
  auth_type: "oauth",
  status: "pending",
  allowed_tools: [{ name: "search", enabled: true }],
  auth_config: {},
  headers: {},
  created_at: "2026-01-01T00:00:00.000Z",
  modified_at: "2026-01-01T00:00:00.000Z",
  submitter_email: "dev@example.com",
  submitter_username: "dev",
  submission_note: "Please approve",
  review_type: "new",
};

function renderPending() {
  return render(
    <MemoryRouter initialEntries={["/admin/server-registry/pending"]}>
      <Routes>
        <Route path="/admin/server-registry/pending" element={<RegistryPendingPage />} />
      </Routes>
    </MemoryRouter>,
  );
}

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("Registry pending page", () => {
  it("approves a pending server and refreshes the lists", async () => {
    const user = userEvent.setup();
    let reviewed = false;
    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      const method = init?.method ?? "GET";
      if (method === "GET" && url === "/api/mcp/servers?status=pending") {
        return jsonResponse({ servers: reviewed ? [] : [pendingServer] });
      }
      if (method === "GET" && url === "/api/mcp/servers?my=true") {
        return jsonResponse({ servers: [] });
      }
      if (method === "POST" && url === "/api/mcp/servers/server-1/review") {
        reviewed = true;
        return jsonResponse({ success: true });
      }
      return jsonResponse({});
    });
    vi.stubGlobal("fetch", fetchMock);

    renderPending();

    expect(await screen.findByRole("heading", { name: "Review Dashboard" })).toBeInTheDocument();
    expect(
      screen.getByText("Review pending server requests and track your submissions."),
    ).toBeInTheDocument();
    expect(await screen.findByText("Weather API")).toBeInTheDocument();
    expect(screen.getByText("Pending Approvals (1)")).toBeInTheDocument();
    expect(screen.getByText("dev@example.com")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Approve" }));
    const dialog = await screen.findByRole("dialog");
    expect(
      within(dialog).getByText(
        'Are you sure you want to approve "Weather API"? This will make it available for use.',
      ),
    ).toBeInTheDocument();

    await user.click(within(dialog).getByRole("button", { name: "Approve" }));

    await waitFor(() => {
      const postCall = fetchMock.mock.calls.find(
        ([url, init]) =>
          String(url) === "/api/mcp/servers/server-1/review" &&
          (init as RequestInit | undefined)?.method === "POST",
      );
      expect(postCall).toBeTruthy();
      if (!postCall) throw new Error("Expected review request");
      expect(JSON.parse(String((postCall[1] as RequestInit).body))).toEqual({
        status: "approved",
      });
    });

    expect(await screen.findByText("No servers pending approval.")).toBeInTheDocument();
  });

  it("requires a reason before rejecting and posts it", async () => {
    const user = userEvent.setup();
    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      const method = init?.method ?? "GET";
      if (method === "GET" && url === "/api/mcp/servers?status=pending") {
        return jsonResponse({ servers: [pendingServer] });
      }
      if (method === "GET" && url === "/api/mcp/servers?my=true") {
        return jsonResponse({ servers: [] });
      }
      if (method === "POST" && url === "/api/mcp/servers/server-1/review") {
        return jsonResponse({ success: true });
      }
      return jsonResponse({});
    });
    vi.stubGlobal("fetch", fetchMock);

    renderPending();

    await screen.findByText("Weather API");
    await user.click(screen.getByRole("button", { name: "Reject" }));
    const dialog = await screen.findByRole("dialog");
    const rejectButton = within(dialog).getByRole("button", { name: "Reject" });
    expect(rejectButton).toBeDisabled();

    await user.type(within(dialog).getByLabelText("Reason for rejection *"), "Invalid endpoint");
    expect(rejectButton).toBeEnabled();
    await user.click(rejectButton);

    await waitFor(() => {
      const postCall = fetchMock.mock.calls.find(
        ([url, init]) =>
          String(url) === "/api/mcp/servers/server-1/review" &&
          (init as RequestInit | undefined)?.method === "POST",
      );
      expect(postCall).toBeTruthy();
      if (!postCall) throw new Error("Expected review request");
      expect(JSON.parse(String((postCall[1] as RequestInit).body))).toEqual({
        status: "rejected",
        reason: "Invalid endpoint",
      });
    });
  });
});
