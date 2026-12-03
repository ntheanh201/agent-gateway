import { MemoryRouter, Route, Routes } from "react-router-dom";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import ActivityPlatformAuditPage from "@/pages/activity/platform-audit";
import ActivityAuditLogDetailPage from "@/pages/activity/audit-log-detail";

const LOG = {
  id: "log-1",
  event: "profile_created",
  user_id: "u1",
  user_email: "alice@example.com",
  timestamp: "2026-01-05T12:30:00.000Z",
  details: {
    profile_id: "p1",
    profile_name: "Work Tools",
    server_name: "github",
    method: "POST",
    nested: { key: "value" },
  },
  created_at: "2026-01-05T12:30:00.000Z",
};

function jsonResponse(data: unknown, status = 200) {
  return {
    ok: status >= 200 && status < 300,
    status,
    json: async () => data,
    text: async () => JSON.stringify(data),
  } as unknown as Response;
}

function requestUrl(input: RequestInfo | URL): URL {
  const value = typeof input === "string" ? input : input.toString();
  return new URL(value, "http://localhost");
}

const fetchMock = vi.fn();
vi.stubGlobal("fetch", fetchMock);

beforeEach(() => {
  fetchMock.mockReset();
  fetchMock.mockImplementation((input: RequestInfo | URL) => {
    const url = requestUrl(input);
    if (url.pathname === "/api/admin/audit-logs/stats") {
      return Promise.resolve(
        jsonResponse({
          event_stats: [
            { event: "profile_created", count: "7" },
            { event: "tool_call_executed", count: "42" },
          ],
          summary: {
            total_events: 51,
            recent_events: 12,
            top_users: [{ email: "alice@example.com", username: "alice", activity_count: "40" }],
          },
        }),
      );
    }
    if (url.pathname === "/api/admin/audit-logs/events") {
      return Promise.resolve(
        jsonResponse({
          events: [
            { event: "profile_created", count: 7, description: "Profile created" },
            { event: "tool_call_executed", count: 42, description: "Tool call executed" },
          ],
        }),
      );
    }
    if (url.pathname === "/api/admin/audit-logs/log-1") {
      return Promise.resolve(jsonResponse(LOG));
    }
    if (url.pathname === "/api/admin/audit-logs") {
      if (url.searchParams.get("event") === "missing") {
        return Promise.resolve(
          jsonResponse({ logs: [], pagination: { limit: 50, offset: 0, total: 0 } }),
        );
      }
      return Promise.resolve(
        jsonResponse({ logs: [LOG], pagination: { limit: 50, offset: 0, total: 1 } }),
      );
    }
    return Promise.resolve(jsonResponse({ error: "Not found" }, 404));
  });
});

describe("PlatformAuditPage", () => {
  it("renders logs, applies filters, and navigates to detail", async () => {
    const user = userEvent.setup();
    render(
      <MemoryRouter initialEntries={["/admin/activity/platform-audit"]}>
        <Routes>
          <Route path="/admin/activity/platform-audit" element={<ActivityPlatformAuditPage />} />
          <Route path="/admin/audit-logs/:logId" element={<ActivityAuditLogDetailPage />} />
        </Routes>
      </MemoryRouter>,
    );

    expect(await screen.findByText("alice@example.com")).toBeInTheDocument();
    expect(screen.getAllByText("Profile Created").length).toBeGreaterThan(0);
    expect(screen.getByText("Total Events")).toBeInTheDocument();
    expect(screen.getByText("51")).toBeInTheDocument();

    await user.selectOptions(screen.getByLabelText("Event Type"), "profile_created");
    await user.click(screen.getByRole("button", { name: "Apply Filters" }));

    await waitFor(() => {
      const filteredCall = fetchMock.mock.calls.find(([input]) => {
        const url = requestUrl(input);
        return (
          url.pathname === "/api/admin/audit-logs" &&
          url.searchParams.get("event") === "profile_created"
        );
      });
      expect(filteredCall).toBeTruthy();
    });

    await user.click(screen.getByText("alice@example.com"));
    expect(await screen.findByRole("heading", { name: "Audit Log Detail" })).toBeInTheDocument();
  });
});

describe("AuditLogDetailPage", () => {
  it("renders the event summary, user, and formatted details", async () => {
    render(
      <MemoryRouter initialEntries={["/admin/audit-logs/log-1"]}>
        <Routes>
          <Route path="/admin/audit-logs/:logId" element={<ActivityAuditLogDetailPage />} />
        </Routes>
      </MemoryRouter>,
    );

    expect(await screen.findByRole("heading", { name: "Audit Log Detail" })).toBeInTheDocument();
    expect(screen.getByText("Profile Created")).toBeInTheDocument();
    expect(screen.getByText("log-1")).toBeInTheDocument();
    expect(screen.getByText("alice@example.com")).toBeInTheDocument();
    expect(screen.getByText("Profile Name")).toBeInTheDocument();
    expect(screen.getByText("Work Tools")).toBeInTheDocument();
    expect(screen.getByText("Nested")).toBeInTheDocument();
  });

  it("shows the not-found state", async () => {
    fetchMock.mockImplementation((input: RequestInfo | URL) => {
      const url = requestUrl(input);
      if (url.pathname === "/api/admin/audit-logs/log-missing") {
        return Promise.resolve(jsonResponse({ error: "Audit log not found" }, 404));
      }
      if (url.pathname === "/api/admin/audit-logs") {
        return Promise.resolve(
          jsonResponse({ logs: [], pagination: { limit: 1000, offset: 0, total: 0 } }),
        );
      }
      return Promise.resolve(jsonResponse({ error: "Not found" }, 404));
    });

    render(
      <MemoryRouter initialEntries={["/admin/audit-logs/log-missing"]}>
        <Routes>
          <Route path="/admin/audit-logs/:logId" element={<ActivityAuditLogDetailPage />} />
        </Routes>
      </MemoryRouter>,
    );

    expect(await screen.findByText("Audit Log Not Found")).toBeInTheDocument();
  });
});
