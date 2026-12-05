import { describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { Breadcrumbs } from "@/components/layout/breadcrumbs";

describe("Breadcrumbs", () => {
  it("renders the mapped parent/page for a route", () => {
    render(
      <MemoryRouter initialEntries={["/profiles/manage"]}>
        <Breadcrumbs />
      </MemoryRouter>,
    );
    expect(screen.getByText("Profiles")).toBeInTheDocument();
    expect(screen.getByText("Manage")).toBeInTheDocument();
  });

  it("uses the documented platform fallback for unmapped routes", () => {
    render(
      <MemoryRouter initialEntries={["/mcp-servers/install"]}>
        <Breadcrumbs />
      </MemoryRouter>,
    );
    expect(screen.getByText("Platform")).toBeInTheDocument();
    expect(screen.getByText("Dashboard")).toBeInTheDocument();
  });

  it("adds the detail crumb for user detail routes", () => {
    render(
      <MemoryRouter initialEntries={["/admin/users/11111111-1111-1111-1111-111111111111"]}>
        <Breadcrumbs />
      </MemoryRouter>,
    );
    expect(screen.getByText("Users")).toBeInTheDocument();
    expect(screen.getByText("Detail")).toBeInTheDocument();
  });
});

describe("sidebar capability filtering", () => {
  it("shows only platform groups when no capabilities are held", async () => {
    vi.doMock("@/contexts/auth", () => ({
      useAuth: () => ({ user: { name: "Test", email: "test@example.com" }, logout: vi.fn() }),
    }));
    vi.doMock("@/contexts/rbac", () => ({
      CAPABILITIES: {},
      useRBAC: () => ({ hasCapability: () => false, hasAnyCapability: () => false }),
    }));
    const { AppSidebar } = await import("@/components/layout/app-sidebar");
    render(
      <MemoryRouter>
        <AppSidebar collapsed={false} />
      </MemoryRouter>,
    );
    expect(screen.getByText("Profiles")).toBeInTheDocument();
    expect(screen.queryByText("Model Providers")).not.toBeInTheDocument();
    expect(screen.queryByText("Administration")).not.toBeInTheDocument();
    vi.doUnmock("@/contexts/auth");
    vi.doUnmock("@/contexts/rbac");
  });

  it("separates workspace and administration sections for admins", async () => {
    vi.doMock("@/contexts/auth", () => ({
      useAuth: () => ({ user: { name: "Admin", email: "admin@example.com" }, logout: vi.fn() }),
    }));
    vi.doMock("@/contexts/rbac", () => ({
      CAPABILITIES: {
        MANAGE_MODEL_PROVIDERS: "manage-model-providers",
        MANAGE_REGISTRY: "manage-registry",
        MANAGE_USER_PROFILES: "manage-user-profiles",
        MANAGE_ROLES: "manage-roles",
        ACCESS_AUDIT: "access-audit",
      },
      useRBAC: () => ({ hasCapability: () => true, hasAnyCapability: () => true }),
    }));
    vi.resetModules();
    const { AppSidebar } = await import("@/components/layout/app-sidebar");
    render(
      <MemoryRouter>
        <AppSidebar collapsed={false} />
      </MemoryRouter>,
    );
    expect(screen.getByText("Your workspace")).toBeInTheDocument();
    expect(screen.getByText("Administration")).toBeInTheDocument();
    expect(screen.getByText("Model Providers")).toBeInTheDocument();
    expect(screen.getByText("Server Registry")).toBeInTheDocument();
    vi.doUnmock("@/contexts/auth");
    vi.doUnmock("@/contexts/rbac");
  });

  it("highlights only the most specific entry on gateway sub-pages", async () => {
    vi.doMock("@/contexts/auth", () => ({
      useAuth: () => ({ user: { name: "Admin", email: "admin@example.com" }, logout: vi.fn() }),
    }));
    vi.doMock("@/contexts/rbac", () => ({
      CAPABILITIES: {},
      useRBAC: () => ({ hasCapability: () => true, hasAnyCapability: () => true }),
    }));
    vi.resetModules();
    const { AppSidebar } = await import("@/components/layout/app-sidebar");
    for (const [path, expected] of [
      ["/gateway/traces/abc", "Traces"],
      ["/gateway/map", "Agent map"],
      ["/gateway", "Overview"],
    ] as const) {
      const { unmount } = render(
        <MemoryRouter initialEntries={[path]}>
          <AppSidebar collapsed={false} />
        </MemoryRouter>,
      );
      const current = screen
        .getAllByRole("link")
        .filter((a) => a.getAttribute("aria-current") === "page");
      expect(current.map((a) => a.textContent)).toEqual([expect.stringContaining(expected)]);
      unmount();
    }
    vi.doUnmock("@/contexts/auth");
    vi.doUnmock("@/contexts/rbac");
  });
});
