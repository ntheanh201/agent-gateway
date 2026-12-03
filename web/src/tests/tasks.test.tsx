import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import TasksCreatePage from "@/pages/tasks/create";
import TasksManagePage from "@/pages/tasks/manage";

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

const profile = {
  id: "p1",
  name: "default",
  description: null,
  is_public: false,
  created_at: "2026-01-01T00:00:00.000Z",
  modified_at: "2026-01-01T00:00:00.000Z",
};

const provider = {
  id: "m1",
  name: "prod-anthropic",
  provider_type: "anthropic" as const,
  settings: { model: "claude-sonnet-4-0", max_tokens: 4096 },
  created_at: "2026-01-01T00:00:00.000Z",
  modified_at: "2026-01-01T00:00:00.000Z",
};

const task = {
  id: "t1",
  slug: "alice/daily-report",
  name: "Daily Report",
  description: null,
  prompt_template: "Summarise {{topic}}",
  default_profile_id: "p1",
  default_profile_name: "default",
  default_model_provider_id: "m1",
  default_model_provider_name: "prod-anthropic",
  default_provider_type: "anthropic",
  settings: { max_tokens: 4000 },
  output_config: { action: "log", config: {} },
  owner_id: "u1",
  is_active: true,
  latest_run: null,
  total_runs: 0,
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

describe("Task form", () => {
  it("validates required fields and submits the output configuration", async () => {
    const user = userEvent.setup();
    installFetch((url, method, body) => {
      if (url === "/api/profiles" && method === "GET") return json({ profiles: [profile] });
      if (url === "/api/model-providers" && method === "GET")
        return json({ providers: [provider] });
      if (url === "/api/tasks" && method === "GET") return json({ tasks: [] });
      if (url === "/api/tasks" && method === "POST") {
        expect(body).toMatchObject({
          name: "Daily Report",
          prompt_template: "Summarise {{topic}} for {{user.email}}",
          default_profile_id: "p1",
          default_model_provider_id: "m1",
          settings: { max_tokens: 4000 },
          output_config: { action: "email", config: { email: "ops@example.com" } },
        });
        return json({
          ...task,
          output_config: { action: "email", config: { email: "ops@example.com" } },
        });
      }
      return undefined;
    });

    render(
      <MemoryRouter initialEntries={["/tasks/create"]}>
        <Routes>
          <Route path="/tasks/create" element={<TasksCreatePage />} />
          <Route path="/tasks/manage" element={<div>Manage Tasks Destination</div>} />
        </Routes>
      </MemoryRouter>,
    );

    const nameInput = await screen.findByLabelText("Task Name");
    expect(screen.getByRole("button", { name: "Create Task" })).toBeDisabled();

    await user.type(nameInput, "Daily Report");
    fireEvent.change(screen.getByLabelText("Prompt Template"), {
      target: { value: "Summarise {{topic}} for {{user.email}}" },
    });

    expect(screen.getByText("Detected parameters:")).toBeInTheDocument();
    expect(screen.getByText("topic")).toBeInTheDocument();
    expect(screen.getByText("user.email")).toBeInTheDocument();

    await user.selectOptions(screen.getByLabelText("Default Profile"), "p1");
    await user.selectOptions(screen.getByLabelText("Default Model Provider"), "m1");

    await user.click(screen.getByRole("button", { name: /Task Output Configuration/ }));
    await user.click(screen.getByRole("tab", { name: "Send to..." }));
    await user.click(screen.getByRole("button", { name: /Send Email/ }));
    await user.type(screen.getByLabelText("Email Address"), "ops@example.com");

    await user.click(screen.getByRole("button", { name: "Create Task" }));

    await waitFor(() => {
      expect(requestBody("POST", "/api/tasks")).toBeTruthy();
    });
    expect(await screen.findByText("Manage Tasks Destination")).toBeInTheDocument();
  });
});

describe("Tasks manage page", () => {
  it("runs a task with parameters from the task list", async () => {
    const user = userEvent.setup();
    const pendingRun = {
      id: "r1",
      task_id: "t1",
      name: "run-1",
      slug: "alice/daily-report/run-1",
      status: "pending",
      payload: { topic: "sales" },
      inference_turns: [],
      tool_calls_count: 0,
      output: null,
      started_at: null,
      completed_at: null,
      created_at: "2026-01-01T00:00:00.000Z",
      modified_at: "2026-01-01T00:00:00.000Z",
    };

    installFetch((url, method, body) => {
      if (url === "/api/tasks" && method === "GET") return json({ tasks: [task] });
      if (url.startsWith("/api/tasks/t1/runs") && method === "GET") {
        return json({
          runs: [pendingRun],
          pagination: { cursor: null, hasNext: false, total: 1, limit: 20 },
        });
      }
      if (url === "/api/tasks/t1/run" && method === "POST") {
        expect(body).toEqual({ payload: { topic: "sales" } });
        return json(pendingRun);
      }
      if (url === "/api/runs/alice/daily-report/run-1" && method === "GET") {
        return json(pendingRun);
      }
      return undefined;
    });

    render(
      <MemoryRouter initialEntries={["/tasks/manage"]}>
        <Routes>
          <Route path="/tasks/manage" element={<TasksManagePage />} />
        </Routes>
      </MemoryRouter>,
    );

    expect(await screen.findByText("Daily Report")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Run" }));

    expect(await screen.findByText("Task Parameters")).toBeInTheDocument();
    await user.type(screen.getByLabelText("Topic"), "sales");
    await user.click(screen.getByRole("button", { name: "Run Task" }));

    await waitFor(() => {
      expect(requestBody("POST", "/api/tasks/t1/run")).toEqual({ payload: { topic: "sales" } });
    });

    expect(await screen.findByText("Execution History")).toBeInTheDocument();
    expect(await screen.findByText("run-1")).toBeInTheDocument();
    expect(screen.getAllByText("pending").length).toBeGreaterThan(0);
  });

  it("shows the empty state and links to task creation", async () => {
    installFetch((url, method) => {
      if (url === "/api/tasks" && method === "GET") return json({ tasks: [] });
      return undefined;
    });

    render(
      <MemoryRouter initialEntries={["/tasks/manage"]}>
        <Routes>
          <Route path="/tasks/manage" element={<TasksManagePage />} />
          <Route path="/tasks/create" element={<div>Create Task Destination</div>} />
        </Routes>
      </MemoryRouter>,
    );

    expect(await screen.findByText("No tasks yet")).toBeInTheDocument();
    expect(
      screen.getByText("Create your first automated task to get started."),
    ).toBeInTheDocument();
    expect(screen.getAllByRole("link", { name: /Create Task/ }).length).toBeGreaterThan(0);
  });

  it("shows the webhook endpoint and expected parameters", async () => {
    const user = userEvent.setup();
    installFetch((url, method) => {
      if (url === "/api/tasks" && method === "GET") return json({ tasks: [task] });
      return undefined;
    });

    render(
      <MemoryRouter initialEntries={["/tasks/manage"]}>
        <Routes>
          <Route path="/tasks/manage" element={<TasksManagePage />} />
        </Routes>
      </MemoryRouter>,
    );

    expect(await screen.findByText("Daily Report")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Webhook" }));

    expect(await screen.findByText("Webhook Configuration")).toBeInTheDocument();
    expect(
      screen.getByDisplayValue(`${window.location.origin}/api/webhooks/alice/daily-report`),
    ).toBeInTheDocument();
    expect(screen.getByText("This task expects the following parameters:")).toBeInTheDocument();
    expect(screen.getByText("Manage API Keys")).toBeInTheDocument();
  });
});
