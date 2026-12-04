import { createBrowserRouter, Outlet } from "react-router-dom";
import { useAuth } from "@/contexts/auth";
import { FullPageSpinner } from "@/components/ui/spinner";
import { RouteErrorPage } from "@/components/layout/route-error";
import { ProtectedRoute } from "@/components/layout/protected-route";
import { AppShell } from "@/components/layout/app-shell";

import LoginPage from "@/pages/login";
import OAuthAuthorizePage from "@/pages/oauth-authorize";
import ProfilesCreatePage from "@/pages/profiles/create";
import ProfilesManagePage from "@/pages/profiles/manage";
import ProfileDetailPage from "@/pages/profiles/detail";
import ProfileEditPage from "@/pages/profiles/edit";
import ProfilesTemplatesPage from "@/pages/profiles/templates";
import ServersViewPage from "@/pages/servers/view";
import ServersInstallPage from "@/pages/servers/install";
import ServersRegisterPage from "@/pages/servers/register";
import ServersCreatePage from "@/pages/servers/create";
import ApiKeysCreatePage from "@/pages/api-keys/create";
import ApiKeysManagePage from "@/pages/api-keys/manage";
import ModelProvidersCreatePage from "@/pages/model-providers/create";
import ModelProvidersManagePage from "@/pages/model-providers/manage";
import DocsIndexPage from "@/pages/docs/index";
import DocsCreateProfilePage from "@/pages/docs/create-profile";
import DocsUseMcpServersPage from "@/pages/docs/use-mcp-servers";
import DocsCreateMcpServersPage from "@/pages/docs/create-mcp-servers";
import ClientAppsManagePage from "@/pages/client-apps/manage";
import TasksCreatePage from "@/pages/tasks/create";
import TasksManagePage from "@/pages/tasks/manage";
import TasksEditPage from "@/pages/tasks/edit";
import RegistryPendingPage from "@/pages/registry/pending";
import RegistryManagePage from "@/pages/registry/manage";
import RegistryDetailPage from "@/pages/registry/detail";
import UsersManagePage from "@/pages/users/manage";
import UsersDetailPage from "@/pages/users/detail";
import ActivityPlatformAuditPage from "@/pages/activity/platform-audit";
import ActivityClientOverviewPage from "@/pages/activity/client-overview";
import ActivityServerInsightsPage from "@/pages/activity/server-insights";
import ActivityAuditLogDetailPage from "@/pages/activity/audit-log-detail";
import OAuthClientsListPage from "@/pages/oauth-clients/list";
import OAuthClientsNewPage from "@/pages/oauth-clients/new";
import OAuthClientsEditPage from "@/pages/oauth-clients/edit";
import ApprovalsPage from "@/pages/approvals/manage";
import ApprovalDetailPage from "@/pages/approvals/detail";
import { DiscoverPage } from "@/pages/discover/discover";
import { GatewayOverviewPage } from "@/pages/gateway/overview";
import GatewayMapPage from "@/pages/gateway/map";
import TraceListPage from "@/pages/gateway/traces";
import TraceDetailPage from "@/pages/gateway/trace-detail";
import AigwConnectionsPage from "@/pages/gateway/connections";
import PoliciesPage from "@/pages/gateway/policies";
import GuardrailsPage from "@/pages/gateway/guardrails";
import ToolChangesPage from "@/pages/gateway/tool-changes";
import OpenApiServersPage from "@/pages/gateway/openapi-servers";
import AgentsPage from "@/pages/agents/agents";
import AgentNewPage from "@/pages/agents/new";
import AgentDetailPage from "@/pages/agents/detail";
import GrantsPage from "@/pages/grants/grants";
import { HomeRedirect, RememberReturnPath } from "@/components/gateway/return-path";

function RootLayout() {
  const { loading } = useAuth();
  if (loading) return <FullPageSpinner />;
  return (
    <div className="app-background min-h-screen">
      <Outlet />
    </div>
  );
}

const gated = (element: React.ReactNode) => (
  <ProtectedRoute>
    <AppShell>{element}</AppShell>
  </ProtectedRoute>
);

const open = (element: React.ReactNode) => <AppShell>{element}</AppShell>;

/** Like `gated`, but the path survives the SSO round trip (approval URLs sent by agents). */
const returnable = (element: React.ReactNode) => (
  <RememberReturnPath>{gated(element)}</RememberReturnPath>
);

export const router = createBrowserRouter([
  {
    path: "/",
    element: <RootLayout />,
    errorElement: <RouteErrorPage />,
    children: [
      { index: true, element: <HomeRedirect fallback="/profiles/manage" /> },
      { path: "login", element: <LoginPage /> },
      {
        path: "oauth/authorize",
        element: (
          <ProtectedRoute>
            <OAuthAuthorizePage />
          </ProtectedRoute>
        ),
      },
      { path: "gateway", element: gated(<GatewayOverviewPage />) },
      { path: "gateway/map", element: gated(<GatewayMapPage />) },
      { path: "gateway/traces", element: gated(<TraceListPage />) },
      { path: "gateway/traces/:traceId", element: gated(<TraceDetailPage />) },
      { path: "gateway/connections", element: gated(<AigwConnectionsPage />) },
      { path: "gateway/policies", element: gated(<PoliciesPage />) },
      { path: "gateway/guardrails", element: gated(<GuardrailsPage />) },
      { path: "gateway/tool-changes", element: gated(<ToolChangesPage />) },
      { path: "gateway/openapi-servers", element: gated(<OpenApiServersPage />) },
      { path: "approvals", element: returnable(<ApprovalsPage />) },
      { path: "approvals/:proposalId", element: returnable(<ApprovalDetailPage />) },
      { path: "discover", element: gated(<DiscoverPage />) },
      { path: "agents", element: gated(<AgentsPage />) },
      { path: "agents/new", element: gated(<AgentNewPage />) },
      { path: "agents/:agentId", element: gated(<AgentDetailPage />) },
      { path: "grants", element: gated(<GrantsPage />) },
      { path: "profiles/create", element: gated(<ProfilesCreatePage />) },
      { path: "profiles/manage", element: gated(<ProfilesManagePage />) },
      { path: "profiles/templates", element: gated(<ProfilesTemplatesPage />) },
      { path: "profiles/:profileId", element: gated(<ProfileDetailPage />) },
      { path: "profiles/:profileId/edit", element: gated(<ProfileEditPage />) },
      { path: "mcp-servers/view", element: gated(<ServersViewPage />) },
      { path: "mcp-servers/install", element: gated(<ServersInstallPage />) },
      { path: "mcp-servers/register", element: gated(<ServersRegisterPage />) },
      { path: "mcp-servers/create", element: gated(<ServersCreatePage />) },
      { path: "api-keys/create", element: gated(<ApiKeysCreatePage />) },
      { path: "api-keys/manage", element: gated(<ApiKeysManagePage />) },
      { path: "model-providers/create", element: gated(<ModelProvidersCreatePage />) },
      { path: "model-providers/manage", element: gated(<ModelProvidersManagePage />) },
      { path: "tasks/create", element: gated(<TasksCreatePage />) },
      { path: "tasks/manage", element: gated(<TasksManagePage />) },
      { path: "tasks/:taskId/edit", element: gated(<TasksEditPage />) },
      { path: "docs", element: open(<DocsIndexPage />) },
      { path: "docs/create-profile", element: open(<DocsCreateProfilePage />) },
      { path: "docs/use-mcp-servers", element: open(<DocsUseMcpServersPage />) },
      { path: "docs/create-mcp-servers", element: open(<DocsCreateMcpServersPage />) },
      { path: "client-apps/manage", element: open(<ClientAppsManagePage />) },
      { path: "admin/server-registry/pending", element: open(<RegistryPendingPage />) },
      { path: "admin/server-registry/manage", element: open(<RegistryManagePage />) },
      {
        path: "admin/server-registry/servers/:serverId",
        element: open(<RegistryDetailPage />),
      },
      { path: "admin/users/manage", element: open(<UsersManagePage />) },
      { path: "admin/users/:userId", element: open(<UsersDetailPage />) },
      { path: "admin/activity/platform-audit", element: open(<ActivityPlatformAuditPage />) },
      { path: "admin/activity/client-overview", element: open(<ActivityClientOverviewPage />) },
      { path: "admin/activity/server-insights", element: open(<ActivityServerInsightsPage />) },
      { path: "admin/audit-logs/:logId", element: open(<ActivityAuditLogDetailPage />) },
      { path: "admin/oauth/clients", element: open(<OAuthClientsListPage />) },
      { path: "admin/oauth/clients/new", element: open(<OAuthClientsNewPage />) },
      { path: "admin/oauth/clients/:id/edit", element: open(<OAuthClientsEditPage />) },
    ],
  },
]);
