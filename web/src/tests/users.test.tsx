import { MemoryRouter, Route, Routes } from "react-router-dom";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import UsersManagePage from "@/pages/users/manage";
import UsersDetailPage from "@/pages/users/detail";

const mocks = vi.hoisted(() => ({
  auth: {
    user: {
      id: "admin",
      email: "admin@example.com",
      username: "admin",
      name: "Admin User",
    },
    loading: false,
    authenticated: true,
    login: vi.fn(),
    logout: vi.fn(),
    refreshAuth: vi.fn(),
    refreshToken: vi.fn(),
  },
  rbac: {
    capabilities: [],
    roles: [],
    loading: false,
    hasCapability: vi.fn(),
    hasAnyCapability: vi.fn(),
    hasAllCapabilities: vi.fn(),
    refresh: vi.fn(),
  },
}));

vi.mock("@/contexts/auth", () => ({
  useAuth: () => mocks.auth,
}));

vi.mock("@/contexts/rbac", () => ({
  useRBAC: () => mocks.rbac,
  CAPABILITIES: {
    MANAGE_REGISTRY: "manage-registry",
    ACCESS_AUDIT: "access-audit",
    MANAGE_USER_PROFILES: "manage-user-profiles",
    MANAGE_ROLES: "manage-roles",
    MANAGE_MODEL_PROVIDERS: "manage-model-providers",
  },
}));

const USERS = [
  {
    id: "u1",
    email: "alice@example.com",
    username: "alice",
    name: "Alice Doe",
    picture: "",
    created_at: "2026-01-02T10:00:00.000Z",
    updated_at: "2026-01-02T10:00:00.000Z",
    profile_count: 2,
    total_server_installations: 3,
    role_count: 1,
  },
  {
    id: "u2",
    email: "bob@example.com",
    username: "bob",
    name: "Bob Smith",
    picture: "",
    created_at: "2026-01-03T10:00:00.000Z",
    updated_at: "2026-01-03T10:00:00.000Z",
    profile_count: 0,
    total_server_installations: 0,
    role_count: 0,
  },
];

const ROLES = [
  {
    id: "r1",
    name: "Auditor",
    description: "Can access audit logs",
    is_system_role: true,
    capabilities: [
      { id: "c1", name: "access-audit", description: "Audit access", is_sensitive: true },
    ],
  },
  {
    id: "r2",
    name: "Registry Manager",
    description: "Can manage the registry",
    is_system_role: false,
    capabilities: [
      { id: "c2", name: "manage-registry", description: "Registry access", is_sensitive: true },
    ],
  },
];

const USER_ROLES = {
  user_id: "u1",
  roles: [ROLES[0]],
  capabilities: [ROLES[0].capabilities[0]],
};

const USER_DETAIL = {
  user: {
    ...USERS[0],
    profiles: [
      {
        id: "p1",
        name: "Work Tools",
        description: "Everyday tools",
        is_public: false,
        created_at: "2026-01-04T10:00:00.000Z",
        modified_at: "2026-01-04T10:00:00.000Z",
        server_count: 1,
        enabled_server_count: 1,
        servers: [
          {
            id: "s1",
            name: "github-install",
            server_name: "github",
            status: "active",
            created_at: "2026-01-04T11:00:00.000Z",
          },
        ],
      },
    ],
  },
};

function jsonResponse(data: unknown, status = 200) {
  return {
    ok: status >= 200 && status < 300,
    status,
    json: async () => data,
    text: async () => JSON.stringify(data),
  } as unknown as Response;
}

function requestPath(input: RequestInfo | URL): string {
  const url = typeof input === "string" ? input : input.toString();
  return new URL(url, "http://localhost").pathname;
}

const fetchMock = vi.fn();
vi.stubGlobal("fetch", fetchMock);

beforeEach(() => {
  fetchMock.mockReset();
  mocks.rbac.hasCapability.mockImplementation((name: string) => name === "manage-roles");
  mocks.rbac.hasAnyCapability.mockImplementation(() => true);
  fetchMock.mockImplementation((input: RequestInfo | URL, init?: RequestInit) => {
    const path = requestPath(input);
    const method = init?.method ?? "GET";
    if (path === "/api/users" && method === "GET") {
      return Promise.resolve(jsonResponse({ users: USERS }));
    }
    if (path === "/api/users/u1") {
      return Promise.resolve(jsonResponse(USER_DETAIL));
    }
    if (path === "/api/rbac/roles") {
      return Promise.resolve(jsonResponse({ roles: ROLES }));
    }
    if (path === "/api/rbac/users/u1/roles") {
      return Promise.resolve(jsonResponse(USER_ROLES));
    }
    if (path === "/api/rbac/assign-role" && method === "POST") {
      return Promise.resolve(
        jsonResponse({ success: true, message: "Role assigned successfully" }),
      );
    }
    if (path === "/api/rbac/revoke-role" && method === "POST") {
      return Promise.resolve(jsonResponse({ success: true, message: "Role revoked successfully" }));
    }
    return Promise.resolve(jsonResponse({ error: "Not found" }, 404));
  });
});

function renderAt(entry: string) {
  return render(
    <MemoryRouter initialEntries={[entry]}>
      <Routes>
        <Route path="/admin/users/manage" element={<UsersManagePage />} />
        <Route path="/admin/users/:userId" element={<UsersDetailPage />} />
      </Routes>
    </MemoryRouter>,
  );
}

describe("UsersManagePage", () => {
  it("renders the users table and assigns a role", async () => {
    const user = userEvent.setup();
    renderAt("/admin/users/manage");

    expect(await screen.findByText("Alice Doe")).toBeInTheDocument();
    expect(screen.getByText("Bob Smith")).toBeInTheDocument();
    expect(screen.getByText("Total Users")).toBeInTheDocument();
    expect(screen.getByText("Server Installations")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Manage roles for Alice Doe" }));
    const manageDialog = await screen.findByRole("dialog", { name: /Manage Roles/i });
    expect(await within(manageDialog).findByText("Current Roles (1)")).toBeInTheDocument();

    await user.click(within(manageDialog).getByRole("button", { name: "Assign Role" }));
    const assignDialog = await screen.findByRole("dialog", { name: /Assign Role to Alice Doe/i });
    const select = within(assignDialog).getByLabelText("Select a role to assign");
    await user.selectOptions(select, "r2");
    await user.click(within(assignDialog).getByRole("button", { name: "Assign Role" }));

    await waitFor(() => {
      const assignCall = fetchMock.mock.calls.find(
        ([input, init]) =>
          requestPath(input) === "/api/rbac/assign-role" &&
          (init as RequestInit | undefined)?.method === "POST",
      );
      expect(assignCall).toBeTruthy();
    });
    const assignCall = fetchMock.mock.calls.find(
      ([input, init]) =>
        requestPath(input) === "/api/rbac/assign-role" &&
        (init as RequestInit | undefined)?.method === "POST",
    );
    const body = JSON.parse(String((assignCall?.[1] as RequestInit | undefined)?.body));
    expect(body).toEqual({ user_id: "u1", role_id: "r2" });
  });

  it("shows access denied without the required capability", () => {
    mocks.rbac.hasAnyCapability.mockImplementation(() => false);
    renderAt("/admin/users/manage");

    expect(screen.getByText("Access Denied")).toBeInTheDocument();
    expect(
      screen.getByText("You don't have permission to manage user profiles."),
    ).toBeInTheDocument();
    expect(fetchMock).not.toHaveBeenCalled();
  });
});

describe("UsersDetailPage", () => {
  it("renders the user profile and role management", async () => {
    renderAt("/admin/users/u1");

    expect(await screen.findByRole("heading", { name: "Alice Doe" })).toBeInTheDocument();
    expect(screen.getByText("alice@example.com")).toBeInTheDocument();
    expect(screen.getByText("Role Management")).toBeInTheDocument();
    expect(await screen.findByText("Current Roles (1)")).toBeInTheDocument();
    expect(screen.getByText("Work Tools")).toBeInTheDocument();
    expect(screen.getByText("1 servers")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: /Back to Users/i })).toBeInTheDocument();
  });
});
