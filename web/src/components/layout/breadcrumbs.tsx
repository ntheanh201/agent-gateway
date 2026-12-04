import { Link, useLocation } from "react-router-dom";
import { ChevronRight } from "lucide-react";

const BREADCRUMBS: Record<string, { parent: string; page: string }> = {
  "/": { parent: "Platform", page: "Dashboard" },
  "/profiles/create": { parent: "Profiles", page: "Create" },
  "/profiles/manage": { parent: "Profiles", page: "Manage" },
  "/profiles/templates": { parent: "Profiles", page: "Templates" },
  "/mcp-servers/view": { parent: "MCP Servers", page: "View" },
  "/mcp-servers/register": { parent: "MCP Servers", page: "Register" },
  "/mcp-servers/create": { parent: "MCP Servers", page: "Create" },
  "/api-keys/create": { parent: "API Keys", page: "Create" },
  "/api-keys/manage": { parent: "API Keys", page: "Manage" },
  "/client-apps/manage": { parent: "Client Apps", page: "Manage" },
  "/tasks/create": { parent: "Tasks", page: "Create" },
  "/tasks/manage": { parent: "Tasks", page: "Manage" },
  "/gateway": { parent: "Gateway", page: "Overview" },
  "/gateway/map": { parent: "Gateway", page: "Agent map" },
  "/gateway/traces": { parent: "Gateway", page: "Traces" },
  "/gateway/connections": { parent: "Gateway", page: "AIGW connections" },
  "/gateway/policies": { parent: "Gateway", page: "Policies" },
  "/gateway/guardrails": { parent: "Gateway", page: "Guardrails" },
  "/gateway/tool-changes": { parent: "Gateway", page: "Tool changes" },
  "/gateway/openapi-servers": { parent: "Gateway", page: "OpenAPI servers" },
  "/approvals": { parent: "Gateway", page: "Approvals" },
  "/discover": { parent: "Gateway", page: "Discover" },
  "/agents": { parent: "Gateway", page: "Agents" },
  "/grants": { parent: "Gateway", page: "Connected agents" },
  "/docs": { parent: "Documentation", page: "Overview" },
  "/docs/create-profile": { parent: "Documentation", page: "Create a Profile" },
  "/docs/use-mcp-servers": { parent: "Documentation", page: "Use MCP Servers" },
  "/docs/create-mcp-servers": { parent: "Documentation", page: "Create MCP Servers" },
  "/admin/server-registry/pending": { parent: "Server Registry", page: "Pending Approvals" },
  "/admin/server-registry/manage": { parent: "Server Registry", page: "Manage" },
  "/admin/users/manage": { parent: "Users", page: "Manage" },
  "/admin/activity/platform-audit": { parent: "Activity", page: "Platform Audit" },
  "/admin/activity/client-overview": { parent: "Activity", page: "Client Overview" },
  "/admin/activity/server-insights": { parent: "Activity", page: "Server Insights" },
};

export function Breadcrumbs() {
  const location = useLocation();
  let crumbs = BREADCRUMBS[location.pathname] ?? { parent: "Platform", page: "Dashboard" };
  let detail: string | undefined;
  if (location.pathname.startsWith("/approvals/")) {
    crumbs = { parent: "Gateway", page: "Approvals" };
    detail = "Detail";
  }
  if (location.pathname.startsWith("/agents/")) {
    crumbs = { parent: "Gateway", page: "Agents" };
    detail = location.pathname === "/agents/new" ? "New" : "Detail";
  }
  if (location.pathname.startsWith("/gateway/traces/")) {
    crumbs = { parent: "Gateway", page: "Traces" };
    detail = "Trace";
  }
  if (
    location.pathname.startsWith("/admin/users/") &&
    location.pathname !== "/admin/users/manage"
  ) {
    crumbs = { parent: "Users", page: "Manage" };
    detail = "Detail";
  }

  return (
    <nav aria-label="breadcrumb" data-slot="breadcrumb">
      <ol className="text-muted-foreground flex flex-wrap items-center gap-1.5 text-sm break-words sm:gap-2.5">
        <li className="hidden items-center gap-1.5 md:inline-flex">
          <span role="link" aria-disabled="true" className="text-foreground font-normal">
            {crumbs.parent}
          </span>
        </li>
        <li className="hidden items-center md:inline-flex" role="presentation" aria-hidden="true">
          <ChevronRight className="size-3.5" />
        </li>
        <li className="inline-flex items-center gap-1.5">
          {detail ? (
            <Link
              to={
                location.pathname.startsWith("/approvals/")
                  ? "/approvals"
                  : location.pathname.startsWith("/agents/")
                    ? "/agents"
                    : location.pathname.replace(/\/[^/]+$/, "/manage")
              }
              className="hover:text-foreground transition-colors"
            >
              {crumbs.page}
            </Link>
          ) : (
            <span
              role="link"
              aria-disabled="true"
              aria-current="page"
              className="text-foreground font-normal"
            >
              {crumbs.page}
            </span>
          )}
        </li>
        {detail ? (
          <>
            <li className="inline-flex items-center" role="presentation" aria-hidden="true">
              <ChevronRight className="size-3.5" />
            </li>
            <li className="inline-flex items-center gap-1.5">
              <span
                role="link"
                aria-disabled="true"
                aria-current="page"
                className="text-foreground font-normal"
              >
                {detail}
              </span>
            </li>
          </>
        ) : null}
      </ol>
    </nav>
  );
}
