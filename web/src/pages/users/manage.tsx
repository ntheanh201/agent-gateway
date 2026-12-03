import { useCallback, useEffect, useMemo, useState } from "react";
import { Link } from "react-router-dom";
import {
  ChevronDown,
  ChevronUp,
  RefreshCw,
  Search,
  Server,
  ShieldCheck,
  UserCheck,
  Users,
} from "lucide-react";
import { api } from "@/lib/api";
import { CAPABILITIES, useRBAC } from "@/contexts/rbac";
import type { Role } from "@/lib/types";
import type { UserSummary } from "@/components/admin/types";
import { AccessDenied } from "@/components/admin/access-denied";
import { ManageUserRolesDialog } from "@/components/admin/roles";
import { StatCard } from "@/components/admin/stat-card";
import {
  EmptyState,
  ErrorAlert,
  LoadingState,
  PageContainer,
  PageHeader,
} from "@/components/common/page-header";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";

type SortField =
  | "name"
  | "email"
  | "profile_count"
  | "total_server_installations"
  | "role_count"
  | "created_at";

function compareValues(left: UserSummary, right: UserSummary, field: SortField): number {
  if (field === "created_at") {
    return new Date(left.created_at ?? 0).getTime() - new Date(right.created_at ?? 0).getTime();
  }
  if (
    field === "profile_count" ||
    field === "total_server_installations" ||
    field === "role_count"
  ) {
    return left[field] - right[field];
  }
  const leftValue = (
    field === "name" ? left.name || left.username || "" : left.email || ""
  ).toLowerCase();
  const rightValue = (
    field === "name" ? right.name || right.username || "" : right.email || ""
  ).toLowerCase();
  return leftValue.localeCompare(rightValue);
}

export default function UsersManagePage() {
  const { hasAnyCapability, hasCapability, loading: rbacLoading } = useRBAC();
  const allowed = hasAnyCapability([CAPABILITIES.MANAGE_USER_PROFILES, CAPABILITIES.MANAGE_ROLES]);
  const canManageRoles = hasCapability(CAPABILITIES.MANAGE_ROLES);

  const [users, setUsers] = useState<UserSummary[]>([]);
  const [roles, setRoles] = useState<Role[]>([]);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [search, setSearch] = useState("");
  const [sortField, setSortField] = useState<SortField>("created_at");
  const [sortDirection, setSortDirection] = useState<"asc" | "desc">("desc");
  const [rolesUser, setRolesUser] = useState<UserSummary | null>(null);

  const loadUsers = useCallback(async () => {
    if (!allowed) return;
    setLoading(true);
    setError(null);
    try {
      const data = await api.get<{ users: UserSummary[] }>("/api/users");
      setUsers(data.users ?? []);
    } catch (loadError) {
      setError(loadError instanceof Error ? loadError.message : "Failed to fetch users");
    } finally {
      setLoading(false);
    }
  }, [allowed]);

  useEffect(() => {
    if (rbacLoading) return;
    if (!allowed) {
      setLoading(false);
      return;
    }
    void loadUsers();
  }, [rbacLoading, allowed, loadUsers]);

  useEffect(() => {
    if (!allowed || !canManageRoles) return;
    let active = true;
    api
      .get<{ roles: Role[] }>("/api/rbac/roles")
      .then((data) => {
        if (active) setRoles(data.roles ?? []);
      })
      .catch(() => {
        if (active) setRoles([]);
      });
    return () => {
      active = false;
    };
  }, [allowed, canManageRoles]);

  const totals = useMemo(
    () => ({
      profiles: users.reduce((sum, user) => sum + (user.profile_count || 0), 0),
      installations: users.reduce((sum, user) => sum + (user.total_server_installations || 0), 0),
      active: users.filter((user) => (user.profile_count || 0) > 0).length,
    }),
    [users],
  );

  const visibleUsers = useMemo(() => {
    const query = search.trim().toLowerCase();
    const filtered = query
      ? users.filter((user) =>
          [user.name, user.username, user.email].some((value) =>
            value?.toLowerCase().includes(query),
          ),
        )
      : users;
    return [...filtered].sort((left, right) => {
      const result = compareValues(left, right, sortField);
      return sortDirection === "asc" ? result : -result;
    });
  }, [users, search, sortField, sortDirection]);

  const toggleSort = (field: SortField) => {
    if (sortField === field) {
      setSortDirection((current) => (current === "asc" ? "desc" : "asc"));
    } else {
      setSortField(field);
      setSortDirection("asc");
    }
  };

  const SortHeader = ({ label, field }: { label: string; field: SortField }) => (
    <TableHead className="hover:bg-muted/50 cursor-pointer" onClick={() => toggleSort(field)}>
      <div className="flex items-center gap-1">
        {label}
        {sortField === field ? (
          sortDirection === "asc" ? (
            <ChevronUp className="size-3" />
          ) : (
            <ChevronDown className="size-3" />
          )
        ) : null}
      </div>
    </TableHead>
  );

  if (rbacLoading || (loading && users.length === 0)) {
    return (
      <PageContainer>
        <PageHeader
          title="Manage Users"
          description="View and manage user accounts and their activity"
        />
        <LoadingState label="Loading users..." />
      </PageContainer>
    );
  }

  if (!allowed) {
    return (
      <PageContainer>
        <AccessDenied message="You don't have permission to manage user profiles." />
      </PageContainer>
    );
  }

  return (
    <PageContainer>
      <PageHeader
        title="Manage Users"
        description="View and manage user accounts and their activity"
        actions={
          <Button variant="outline" onClick={() => void loadUsers()} disabled={loading}>
            <RefreshCw className="size-4" />
            Refresh
          </Button>
        }
      />

      {error ? <ErrorAlert message={error} onRetry={() => void loadUsers()} /> : null}

      <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
        <StatCard label="Total Users" value={users.length} icon={Users} />
        <StatCard label="Total Profiles" value={totals.profiles} icon={Users} />
        <StatCard label="Server Installations" value={totals.installations} icon={Server} />
        <StatCard label="Active Users" value={totals.active} icon={UserCheck} />
      </div>

      <Card>
        <CardHeader className="gap-4">
          <div>
            <CardTitle>Users</CardTitle>
            <CardDescription>All user accounts and their activity statistics</CardDescription>
          </div>
          <div className="relative max-w-sm">
            <Search className="text-muted-foreground pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2" />
            <Input
              value={search}
              onChange={(event) => setSearch(event.target.value)}
              placeholder="Search users..."
              aria-label="Search users"
              className="pl-9"
            />
          </div>
        </CardHeader>
        <CardContent>
          {visibleUsers.length === 0 ? (
            <EmptyState
              icon={Users}
              title="No users found"
              description="No user accounts are currently registered."
            />
          ) : (
            <Table>
              <TableHeader>
                <TableRow>
                  <SortHeader label="Name" field="name" />
                  <SortHeader label="Email" field="email" />
                  <SortHeader label="Profiles" field="profile_count" />
                  <SortHeader label="Server Installs" field="total_server_installations" />
                  <SortHeader label="Roles" field="role_count" />
                  <SortHeader label="Joined" field="created_at" />
                  {canManageRoles ? <TableHead className="w-[80px]">Actions</TableHead> : null}
                </TableRow>
              </TableHeader>
              <TableBody>
                {visibleUsers.map((user) => (
                  <TableRow key={user.id}>
                    <TableCell>
                      <Link
                        to={`/admin/users/${user.id}`}
                        className="text-primary font-medium underline underline-offset-4"
                      >
                        {user.name || user.username}
                      </Link>
                    </TableCell>
                    <TableCell className="font-mono text-sm">{user.email}</TableCell>
                    <TableCell>
                      <Badge
                        variant={user.profile_count > 0 ? "default" : "secondary"}
                        className="px-2 py-0.5 text-xs"
                      >
                        {user.profile_count}
                      </Badge>
                    </TableCell>
                    <TableCell>
                      <Badge
                        variant={user.total_server_installations > 0 ? "default" : "secondary"}
                        className="px-2 py-0.5 text-xs"
                      >
                        {user.total_server_installations}
                      </Badge>
                    </TableCell>
                    <TableCell>
                      <Link to={`/admin/users/${user.id}`}>
                        <Badge
                          variant={user.role_count > 0 ? "default" : "secondary"}
                          className="px-2 py-0.5 text-xs"
                        >
                          {user.role_count}
                        </Badge>
                      </Link>
                    </TableCell>
                    <TableCell className="text-muted-foreground text-sm">
                      {user.created_at ? new Date(user.created_at).toLocaleDateString() : "—"}
                    </TableCell>
                    {canManageRoles ? (
                      <TableCell>
                        <Button
                          variant="ghost"
                          size="icon"
                          aria-label={`Manage roles for ${user.name || user.username}`}
                          onClick={() => setRolesUser(user)}
                        >
                          <ShieldCheck className="size-4" />
                        </Button>
                      </TableCell>
                    ) : null}
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          )}
        </CardContent>
      </Card>

      {rolesUser ? (
        <ManageUserRolesDialog
          open={rolesUser !== null}
          onOpenChange={(open) => {
            if (!open) setRolesUser(null);
          }}
          userId={rolesUser.id}
          userName={rolesUser.name || rolesUser.username}
          allRoles={roles}
          onChanged={() => void loadUsers()}
        />
      ) : null}
    </PageContainer>
  );
}
