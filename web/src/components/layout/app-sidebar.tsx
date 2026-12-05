import { Link, useLocation } from "react-router-dom";
import {
  Activity,
  BookOpen,
  Bot,
  ChevronsUpDown,
  ClipboardCheck,
  Compass,
  Cpu,
  FileDiff,
  FolderOpen,
  Gauge,
  KeyRound,
  LayoutDashboard,
  ListChecks,
  LogOut,
  PanelsTopLeft,
  PlugZap,
  Route,
  ScrollText,
  Server,
  Shield,
  ShieldAlert,
  ShieldCheck,
  UserCheck,
  Users,
  Waypoints,
  type LucideIcon,
} from "lucide-react";
import { cn } from "@/lib/utils";
import { useAuth } from "@/contexts/auth";
import { CAPABILITIES, useRBAC } from "@/contexts/rbac";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { usePendingCount } from "@/components/gateway/use-pending-count";

interface NavGroup {
  title: string;
  description: string;
  icon: LucideIcon;
  iconClassName: string;
  url: string;
  /** Route prefix used to keep the parent item highlighted on child pages. */
  match: string;
  /** Count shown next to the item when above zero. */
  badge?: number;
}

const NAV_MAIN: NavGroup[] = [
  {
    title: "Profiles",
    description: "Reusable server configurations",
    icon: FolderOpen,
    iconClassName: "text-violet-600 dark:text-violet-400",
    url: "/profiles/manage",
    match: "/profiles",
  },
  {
    title: "Tasks",
    description: "Run prompts with MCP tools",
    icon: ListChecks,
    iconClassName: "text-sky-600 dark:text-sky-400",
    url: "/tasks/manage",
    match: "/tasks",
  },
  {
    title: "MCP Servers",
    description: "Browse, install and register",
    icon: Server,
    iconClassName: "text-emerald-600 dark:text-emerald-400",
    url: "/mcp-servers/view",
    match: "/mcp-servers",
  },
  {
    title: "API Keys",
    description: "Programmatic access tokens",
    icon: KeyRound,
    iconClassName: "text-amber-600 dark:text-amber-400",
    url: "/api-keys/manage",
    match: "/api-keys",
  },
  {
    title: "Client Apps",
    description: "Connected MCP applications",
    icon: PanelsTopLeft,
    iconClassName: "text-cyan-600 dark:text-cyan-400",
    url: "/client-apps/manage",
    match: "/client-apps",
  },
  {
    title: "Documentation",
    description: "Guides and usage examples",
    icon: BookOpen,
    iconClassName: "text-rose-600 dark:text-rose-400",
    url: "/docs",
    match: "/docs",
  },
];

const NAV_GATEWAY: NavGroup[] = [
  {
    title: "Overview",
    description: "Tool calls and decisions",
    icon: Gauge,
    iconClassName: "text-teal-600 dark:text-teal-400",
    url: "/gateway",
    match: "/gateway",
  },
  {
    title: "Agent map",
    description: "Who calls what, and how it went",
    icon: Waypoints,
    iconClassName: "text-cyan-600 dark:text-cyan-400",
    url: "/gateway/map",
    match: "/gateway/map",
  },
  {
    title: "Traces",
    description: "One piece of work across hops",
    icon: Route,
    iconClassName: "text-fuchsia-600 dark:text-fuchsia-400",
    url: "/gateway/traces",
    match: "/gateway/traces",
  },
  {
    title: "Policies",
    description: "CEL rules: allow, deny, approval, dry run",
    icon: ScrollText,
    iconClassName: "text-red-600 dark:text-red-400",
    url: "/gateway/policies",
    match: "/gateway/policies",
  },
  {
    title: "Guardrails",
    description: "Providers, phases and the test chain",
    icon: ShieldAlert,
    iconClassName: "text-amber-600 dark:text-amber-400",
    url: "/gateway/guardrails",
    match: "/gateway/guardrails",
  },
  {
    title: "Tool changes",
    description: "Changed tools waiting for re-approval",
    icon: FileDiff,
    iconClassName: "text-orange-600 dark:text-orange-400",
    url: "/gateway/tool-changes",
    match: "/gateway/tool-changes",
  },
  {
    title: "OpenAPI servers",
    description: "REST APIs as MCP tools",
    icon: Waypoints,
    iconClassName: "text-lime-600 dark:text-lime-400",
    url: "/gateway/openapi-servers",
    match: "/gateway/openapi-servers",
  },
  {
    title: "Agents",
    description: "Identities, limits and keys",
    icon: Bot,
    iconClassName: "text-violet-600 dark:text-violet-400",
    url: "/agents",
    match: "/agents",
  },
  {
    title: "Connected agents",
    description: "Grants and chat identities",
    icon: UserCheck,
    iconClassName: "text-emerald-600 dark:text-emerald-400",
    url: "/grants",
    match: "/grants",
  },
  {
    title: "Approvals",
    description: "Actions waiting for you",
    icon: ClipboardCheck,
    iconClassName: "text-amber-600 dark:text-amber-400",
    url: "/approvals",
    match: "/approvals",
  },
  {
    title: "Discover",
    description: "Find tools and resources",
    icon: Compass,
    iconClassName: "text-sky-600 dark:text-sky-400",
    url: "/discover",
    match: "/discover",
  },
];

export function AppSidebar({ collapsed }: { collapsed: boolean }) {
  const { user, logout } = useAuth();
  const { hasCapability, hasAnyCapability } = useRBAC();
  const { pathname } = useLocation();
  const pendingCount = usePendingCount();
  const gatewayGroups = NAV_GATEWAY.map((group) =>
    group.url === "/approvals" ? { ...group, badge: pendingCount } : group,
  );

  const adminGroups: NavGroup[] = [];
  if (hasCapability(CAPABILITIES.MANAGE_MODEL_PROVIDERS)) {
    adminGroups.push({
      title: "Model Providers",
      description: "LLM provider connections",
      icon: Cpu,
      iconClassName: "text-indigo-600 dark:text-indigo-400",
      url: "/model-providers/manage",
      match: "/model-providers",
    });
  }
  if (hasCapability(CAPABILITIES.MANAGE_REGISTRY)) {
    adminGroups.push({
      title: "AIGW connections",
      description: "AI Gateway endpoints for agent LLM access",
      icon: PlugZap,
      iconClassName: "text-indigo-600 dark:text-indigo-400",
      url: "/gateway/connections",
      match: "/gateway/connections",
    });
    adminGroups.push({
      title: "Server Registry",
      description: "Approvals and catalog",
      icon: ShieldCheck,
      iconClassName: "text-teal-600 dark:text-teal-400",
      url: "/admin/server-registry/manage",
      match: "/admin/server-registry",
    });
  }
  if (hasAnyCapability([CAPABILITIES.MANAGE_USER_PROFILES, CAPABILITIES.MANAGE_ROLES])) {
    adminGroups.push({
      title: "Users",
      description: "Accounts and role access",
      icon: Users,
      iconClassName: "text-blue-600 dark:text-blue-400",
      url: "/admin/users/manage",
      match: "/admin/users",
    });
  }
  if (hasCapability(CAPABILITIES.MANAGE_ROLES)) {
    adminGroups.push({
      title: "OAuth",
      description: "OAuth client management",
      icon: Shield,
      iconClassName: "text-orange-600 dark:text-orange-400",
      url: "/admin/oauth/clients",
      match: "/admin/oauth",
    });
  }
  if (hasCapability(CAPABILITIES.ACCESS_AUDIT)) {
    adminGroups.push({
      title: "Activity",
      description: "Platform audit history",
      icon: Activity,
      iconClassName: "text-pink-600 dark:text-pink-400",
      url: "/admin/activity/platform-audit",
      match: "/admin/activity",
    });
  }

  const displayName = user?.name || user?.username || "User";
  const initial = displayName.slice(0, 1).toUpperCase();

  return (
    <aside
      className={cn(
        "bg-sidebar flex h-full shrink-0 flex-col border-r transition-[width] duration-200",
        collapsed ? "w-12" : "w-64",
      )}
    >
      <div className="flex h-16 items-center justify-center border-b px-2">
        <a href="/" className="flex items-center justify-center overflow-hidden">
          <img
            src="/logo.png"
            alt="MCP Relay"
            className={collapsed ? "h-6 w-12 object-contain" : "h-8 w-20 object-contain"}
          />
          {!collapsed ? (
            <span className="text-sidebar-foreground ml-1 text-sm font-bold tracking-wide">
              RELAY
            </span>
          ) : null}
        </a>
      </div>

      <nav className="thin-scrollbar flex-1 overflow-y-auto p-2">
        {collapsed ? (
          <>
            {NAV_MAIN.map((group) => (
              <SidebarLink key={group.title} group={group} pathname={pathname} collapsed />
            ))}
            <div className="border-sidebar-border my-2 border-t" />
            {gatewayGroups.map((group) => (
              <SidebarLink key={group.title} group={group} pathname={pathname} collapsed />
            ))}
            {adminGroups.length > 0 ? (
              <>
                <div className="border-sidebar-border my-2 border-t" />
                {adminGroups.map((group) => (
                  <SidebarLink key={group.title} group={group} pathname={pathname} collapsed />
                ))}
              </>
            ) : null}
          </>
        ) : (
          <>
            <SidebarHeading
              title="Your workspace"
              description="Profiles, tasks, keys and integrations"
              icon={LayoutDashboard}
              iconClassName="text-sky-600 dark:text-sky-400"
            />
            <div className="mt-2 ml-3 space-y-3">
              {NAV_MAIN.map((group) => (
                <SidebarLink key={group.title} group={group} pathname={pathname} />
              ))}
            </div>

            <div className="border-sidebar-border mt-5 border-t pt-4">
              <SidebarHeading
                title="Gateway"
                description="Control what agents may do"
                icon={Waypoints}
                iconClassName="text-teal-600 dark:text-teal-400"
              />
              <div className="mt-2 ml-3 space-y-3">
                {gatewayGroups.map((group) => (
                  <SidebarLink key={group.title} group={group} pathname={pathname} />
                ))}
              </div>
            </div>

            {adminGroups.length > 0 ? (
              <div className="border-sidebar-border mt-5 border-t pt-4">
                <SidebarHeading
                  title="Administration"
                  description="Platform-wide settings and access"
                  icon={Shield}
                  iconClassName="text-amber-600 dark:text-amber-400"
                />
                <div className="mt-2 ml-3 space-y-3">
                  {adminGroups.map((group) => (
                    <SidebarLink key={group.title} group={group} pathname={pathname} />
                  ))}
                </div>
              </div>
            ) : null}
          </>
        )}
      </nav>

      <div className="border-t p-2">
        <DropdownMenu>
          <DropdownMenuTrigger
            className={cn(
              "group hover:bg-sidebar-accent hover:text-sidebar-accent-foreground flex w-full items-center gap-2 rounded-md p-2 text-left transition-colors",
              collapsed && "justify-center",
            )}
          >
            <span className="bg-primary text-primary-foreground flex size-8 shrink-0 items-center justify-center rounded-full text-xs font-semibold">
              {initial}
            </span>
            {!collapsed ? (
              <>
                <span className="min-w-0 flex-1">
                  <span className="block truncate text-sm font-medium">{displayName}</span>
                  <span className="text-sidebar-foreground/65 group-hover:text-sidebar-accent-foreground/80 block truncate text-xs">
                    {user?.email}
                  </span>
                </span>
                <ChevronsUpDown className="size-4 opacity-60" />
              </>
            ) : null}
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end" side="top" className="w-56">
            <DropdownMenuLabel>
              <div className="flex flex-col">
                <span className="truncate">{displayName}</span>
                <span className="text-muted-foreground truncate text-xs font-normal">
                  {user?.email}
                </span>
              </div>
            </DropdownMenuLabel>
            <DropdownMenuSeparator />
            <DropdownMenuItem onSelect={() => void logout()}>
              <LogOut className="size-4" />
              Sign out
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      </div>
    </aside>
  );
}

function SidebarHeading({
  title,
  description,
  icon: Icon,
  iconClassName,
}: {
  title: string;
  description: string;
  icon?: LucideIcon;
  iconClassName?: string;
}) {
  return (
    <div className="px-2 pb-1">
      <div className="text-sidebar-foreground flex items-center gap-1.5 text-xs font-semibold tracking-[0.08em] uppercase">
        {Icon ? <Icon className={cn("size-3", iconClassName)} /> : null}
        {title}
      </div>
      <p className="text-sidebar-foreground/85 mt-1 text-[13px] leading-relaxed">{description}</p>
    </div>
  );
}

function matchesRoute(pathname: string, match: string): boolean {
  return pathname === match || pathname.startsWith(`${match}/`);
}

/** Every route prefix the sidebar can show, admin entries included. */
const ALL_MATCHES = [
  ...NAV_MAIN.map((g) => g.match),
  ...NAV_GATEWAY.map((g) => g.match),
  "/model-providers",
  "/gateway/connections",
  "/admin/server-registry",
  "/admin/users",
  "/admin/oauth",
  "/admin/activity",
];

/**
 * A parent prefix (e.g. /gateway, the Overview) must not light up on a page that has its own
 * entry (/gateway/traces): only the longest matching entry is active.
 */
function isShadowed(pathname: string, match: string): boolean {
  return ALL_MATCHES.some(
    (m) => m.length > match.length && m.startsWith(match) && matchesRoute(pathname, m),
  );
}

function SidebarLink({
  group,
  pathname,
  collapsed = false,
}: {
  group: NavGroup;
  pathname: string;
  collapsed?: boolean;
}) {
  const active = matchesRoute(pathname, group.match) && !isShadowed(pathname, group.match);

  if (collapsed) {
    return (
      <Link
        to={group.url}
        aria-current={active ? "page" : undefined}
        title={`${group.title} — ${group.description}`}
        className={cn(
          "text-sidebar-foreground hover:bg-sidebar-accent hover:text-sidebar-accent-foreground relative flex items-center justify-center rounded-md p-2",
          active && "bg-sidebar-accent text-sidebar-accent-foreground",
        )}
      >
        <group.icon
          className={cn("size-4", active ? "text-sidebar-accent-foreground" : group.iconClassName)}
        />
        {group.badge ? (
          <PendingBadge count={group.badge} className="absolute -top-1 -right-1" />
        ) : null}
      </Link>
    );
  }

  return (
    <Link
      to={group.url}
      aria-current={active ? "page" : undefined}
      className={cn(
        "text-sidebar-foreground flex items-center gap-2 rounded-md px-2 py-2 transition-colors",
        active ? "bg-sidebar-accent text-sidebar-accent-foreground" : "hover:bg-sidebar-accent/10",
      )}
    >
      <group.icon
        className={cn(
          "size-4 shrink-0",
          active ? "text-sidebar-accent-foreground" : group.iconClassName,
        )}
      />
      <span className="min-w-0">
        <span className="block truncate text-sm font-medium">{group.title}</span>
        <span
          className={cn(
            "block truncate text-xs leading-snug",
            active ? "text-sidebar-accent-foreground/80" : "text-sidebar-foreground/70",
          )}
        >
          {group.description}
        </span>
      </span>
      {group.badge ? <PendingBadge count={group.badge} className="ml-auto" /> : null}
    </Link>
  );
}

function PendingBadge({ count, className }: { count: number; className?: string }) {
  return (
    <span
      aria-label={`${count} pending`}
      className={cn(
        "flex h-4 min-w-4 shrink-0 items-center justify-center rounded-full bg-amber-500 px-1 text-[10px] font-semibold text-black",
        className,
      )}
    >
      {count > 99 ? "99+" : count}
    </span>
  );
}
