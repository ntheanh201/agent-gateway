import { useCallback, useEffect, useMemo, useState } from "react";
import { Link, useParams } from "react-router-dom";
import {
  Activity,
  ArrowLeft,
  ChevronDown,
  ChevronRight,
  Globe,
  Lock,
  Power,
  RefreshCw,
  Server,
  UserPlus,
  UserMinus,
  Users,
} from "lucide-react";
import { api } from "@/lib/api";
import { CAPABILITIES, useRBAC } from "@/contexts/rbac";
import type { Capability, Role } from "@/lib/types";
import type { UserDetail, UserProfile, UserRolesResponse } from "@/components/admin/types";
import { AssignRoleDialog, RevokeRoleDialog, RoleBadge } from "@/components/admin/roles";
import { StatCard } from "@/components/admin/stat-card";
import { ConfirmDialog } from "@/components/common/confirm-dialog";
import {
  EmptyState,
  ErrorAlert,
  LoadingState,
  PageContainer,
} from "@/components/common/page-header";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { Spinner } from "@/components/ui/spinner";
import { formatDate } from "@/lib/utils";

function isDeactivated(profile: UserProfile): boolean {
  return profile.servers.length > 0 && profile.servers.every((server) => server.status === "draft");
}

function canDeactivate(profile: UserProfile): boolean {
  return profile.servers.some(
    (server) => server.status === "active" || server.status === "installed",
  );
}

function serverStatusVariant(status: string): "default" | "secondary" | "outline" {
  if (status === "active") return "default";
  if (status === "installed") return "secondary";
  return "outline";
}

export default function UsersDetailPage() {
  const { userId } = useParams<{ userId: string }>();
  const { hasCapability, loading: rbacLoading } = useRBAC();
  const canManageRoles = hasCapability(CAPABILITIES.MANAGE_ROLES);

  const [user, setUser] = useState<UserDetail | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [roles, setRoles] = useState<Role[]>([]);
  const [allRoles, setAllRoles] = useState<Role[]>([]);
  const [capabilities, setCapabilities] = useState<Capability[]>([]);
  const [rolesLoading, setRolesLoading] = useState(true);
  const [rolesError, setRolesError] = useState<string | null>(null);
  const [assignOpen, setAssignOpen] = useState(false);
  const [revokeRole, setRevokeRole] = useState<Role | null>(null);
  const [expandedProfiles, setExpandedProfiles] = useState<Set<string>>(new Set());
  const [deactivateProfile, setDeactivateProfile] = useState<UserProfile | null>(null);
  const [reactivateProfile, setReactivateProfile] = useState<UserProfile | null>(null);

  const loadUser = useCallback(async () => {
    if (!userId) return;
    setLoading(true);
    setError(null);
    try {
      const data = await api.get<{ user: UserDetail }>(`/api/users/${userId}`);
      setUser(data.user);
    } catch (loadError) {
      setError(loadError instanceof Error ? loadError.message : "User not found");
    } finally {
      setLoading(false);
    }
  }, [userId]);

  const loadRoles = useCallback(async () => {
    if (!userId || !canManageRoles) return;
    setRolesLoading(true);
    setRolesError(null);
    try {
      const data = await api.get<UserRolesResponse>(`/api/rbac/users/${userId}/roles`);
      setRoles(data.roles ?? []);
      setCapabilities(data.capabilities ?? []);
    } catch (loadError) {
      setRolesError(loadError instanceof Error ? loadError.message : "Failed to fetch user roles");
    } finally {
      setRolesLoading(false);
    }
  }, [userId, canManageRoles]);

  useEffect(() => {
    void loadUser();
  }, [loadUser]);

  useEffect(() => {
    if (rbacLoading) return;
    if (canManageRoles) {
      void loadRoles();
      api
        .get<{ roles: Role[] }>("/api/rbac/roles")
        .then((data) => setAllRoles(data.roles ?? []))
        .catch(() => setAllRoles([]));
    } else {
      setRolesLoading(false);
    }
  }, [rbacLoading, canManageRoles, loadRoles]);

  const refresh = () => {
    void loadUser();
    if (canManageRoles) void loadRoles();
  };

  const stats = useMemo(() => {
    const profiles = user?.profiles ?? [];
    const publicCount = profiles.filter((profile) => profile.is_public).length;
    const installations = profiles.reduce((sum, profile) => sum + (profile.server_count || 0), 0);
    const activeCount = profiles.reduce(
      (sum, profile) => sum + (profile.enabled_server_count || 0),
      0,
    );
    const created = user?.created_at ? new Date(user.created_at) : null;
    const daysAgo = created
      ? Math.max(0, Math.floor((Date.now() - created.getTime()) / 86_400_000))
      : 0;
    return { publicCount, installations, activeCount, daysAgo, active: activeCount > 0 };
  }, [user]);

  const userName = user ? user.name || user.username : "";
  const assignedRoleIds = roles.map((role) => role.id);
  const allRolesAssigned =
    allRoles.length > 0 && allRoles.every((role) => assignedRoleIds.includes(role.id));

  const toggleProfile = (profileId: string) => {
    setExpandedProfiles((current) => {
      const next = new Set(current);
      if (next.has(profileId)) next.delete(profileId);
      else next.add(profileId);
      return next;
    });
  };

  const deactivate = async () => {
    if (!deactivateProfile) return;
    try {
      await api.post(`/api/profiles/${deactivateProfile.id}/deactivate`);
      await loadUser();
    } catch (deactivateError) {
      alert(
        `Failed to deactivate profile: ${
          deactivateError instanceof Error ? deactivateError.message : "Unknown error"
        }`,
      );
    }
  };

  const reactivate = async () => {
    if (!reactivateProfile) return;
    try {
      const response = await api.post<{ serversReactivated?: number }>(
        `/api/profiles/${reactivateProfile.id}/reactivate`,
      );
      await loadUser();
      if (typeof response.serversReactivated === "number" && response.serversReactivated > 0) {
        alert(`Successfully reactivated ${response.serversReactivated} server installation(s)`);
      }
    } catch (reactivateError) {
      alert(
        `Failed to reactivate profile: ${
          reactivateError instanceof Error ? reactivateError.message : "Unknown error"
        }`,
      );
    }
  };

  if (loading) {
    return (
      <PageContainer>
        <LoadingState label="Loading user details..." />
      </PageContainer>
    );
  }

  if (error || !user) {
    return (
      <PageContainer>
        <div className="flex flex-col gap-4">
          <Button variant="ghost" size="sm" asChild className="self-start">
            <Link to="/admin/users/manage">
              <ArrowLeft className="size-4" />
              Back to Users
            </Link>
          </Button>
          <ErrorAlert message={error ?? "User not found"} onRetry={() => void loadUser()} />
        </div>
      </PageContainer>
    );
  }

  return (
    <PageContainer>
      <Button variant="ghost" size="sm" asChild className="self-start">
        <Link to="/admin/users/manage">
          <ArrowLeft className="size-4" />
          Back to Users
        </Link>
      </Button>

      <div className="flex flex-wrap items-start justify-between gap-4">
        <div className="flex items-center gap-4">
          {user.picture ? (
            <img src={user.picture} alt={userName} className="size-16 rounded-full object-cover" />
          ) : (
            <div className="bg-muted text-muted-foreground flex size-16 items-center justify-center rounded-full text-xl font-semibold">
              {userName.slice(0, 1).toUpperCase() || <Users className="size-6" />}
            </div>
          )}
          <div>
            <h1 className="text-3xl font-bold tracking-tight">{userName}</h1>
            <p className="text-muted-foreground">{user.email}</p>
          </div>
        </div>
        <Button variant="outline" onClick={refresh} disabled={loading}>
          <RefreshCw className="size-4" />
          Refresh
        </Button>
      </div>

      <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
        <StatCard
          label="Total Profiles"
          value={user.profiles.length}
          hint={`${stats.publicCount} public`}
          icon={Users}
        />
        <StatCard
          label="Server Installations"
          value={stats.installations}
          hint={`${stats.activeCount} active`}
          icon={Server}
        />
        <StatCard
          label="Account Created"
          value={formatDate(user.created_at)}
          hint={`${stats.daysAgo} days ago`}
          icon={Users}
        />
        <StatCard
          label="Activity Status"
          value={stats.active ? "Active" : "Inactive"}
          hint="Based on active servers"
          icon={Activity}
        />
      </div>

      <Card>
        <CardHeader className="flex-row flex-wrap items-start justify-between gap-3">
          <div>
            <CardTitle>{canManageRoles ? "Role Management" : "Role Information"}</CardTitle>
            <CardDescription>
              {canManageRoles
                ? `Assign and manage roles for ${userName}`
                : `Role information for ${userName} (view only)`}
            </CardDescription>
          </div>
          {canManageRoles ? (
            <Button
              variant="outline"
              size="sm"
              onClick={() => setAssignOpen(true)}
              disabled={allRolesAssigned}
            >
              <UserPlus className="size-4" />
              Assign Role
            </Button>
          ) : null}
        </CardHeader>
        <CardContent className="space-y-6">
          {!canManageRoles ? (
            <p className="text-muted-foreground text-sm">
              You need the <code className="bg-muted rounded px-1 py-0.5">manage-roles</code>{" "}
              capability to view and manage user roles.
            </p>
          ) : rolesLoading || rbacLoading ? (
            <div className="text-muted-foreground flex items-center justify-center gap-2 py-6 text-sm">
              <Spinner className="size-4" />
              Loading role information...
            </div>
          ) : rolesError ? (
            <div className="border-destructive/20 bg-destructive/15 rounded-md border p-3">
              <p className="text-destructive text-sm">{rolesError}</p>
            </div>
          ) : (
            <>
              <div>
                <h3 className="mb-3 text-sm font-semibold">Current Roles ({roles.length})</h3>
                {roles.length === 0 ? (
                  <p className="text-muted-foreground text-sm">No roles assigned</p>
                ) : (
                  <div className="space-y-2">
                    {roles.map((role) => {
                      const onlyRole = roles.length === 1;
                      return (
                        <div
                          key={role.id}
                          className="flex items-start justify-between gap-3 rounded-md border p-3"
                        >
                          <div className="space-y-1">
                            <RoleBadge role={role} />
                            {role.description ? (
                              <p className="text-muted-foreground text-sm">{role.description}</p>
                            ) : null}
                            <p className="text-muted-foreground text-xs">
                              {role.capabilities.length} capabilities
                            </p>
                          </div>
                          <Button
                            variant="ghost"
                            size="icon"
                            aria-label={`Revoke ${role.name} role from ${userName}`}
                            onClick={() => setRevokeRole(role)}
                            disabled={role.is_system_role && onlyRole}
                          >
                            <UserMinus className="text-destructive size-4" />
                          </Button>
                        </div>
                      );
                    })}
                  </div>
                )}
              </div>
              <div>
                <h3 className="mb-3 text-sm font-semibold">
                  Current Capabilities ({capabilities.length})
                </h3>
                {capabilities.length === 0 ? (
                  <p className="text-muted-foreground text-sm">No capabilities granted</p>
                ) : (
                  <div className="flex flex-wrap gap-1.5">
                    {capabilities.map((capability) => (
                      <Badge key={capability.id} variant="secondary">
                        {capability.name}
                      </Badge>
                    ))}
                  </div>
                )}
              </div>
            </>
          )}
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle>User Profiles</CardTitle>
          <CardDescription>
            All profiles created by this user and their server installations
          </CardDescription>
        </CardHeader>
        <CardContent>
          {user.profiles.length === 0 ? (
            <EmptyState
              icon={Users}
              title="No profiles found"
              description="This user hasn't created any profiles yet."
            />
          ) : (
            <div className="space-y-4">
              {user.profiles.map((profile) => {
                const expanded = expandedProfiles.has(profile.id);
                const deactivated = isDeactivated(profile);
                return (
                  <div key={profile.id} className="rounded-lg border p-4">
                    <div className="flex flex-wrap items-start justify-between gap-3">
                      <div className="space-y-1">
                        <h3 className="text-lg font-medium">{profile.name}</h3>
                        {profile.description ? (
                          <p className="text-muted-foreground text-sm">{profile.description}</p>
                        ) : null}
                        <div className="text-muted-foreground flex flex-wrap items-center gap-3 text-sm">
                          <span className="flex items-center gap-1">
                            {profile.is_public ? (
                              <>
                                <Globe className="size-3" /> Public
                              </>
                            ) : (
                              <>
                                <Lock className="size-3" /> Private
                              </>
                            )}
                          </span>
                          <span>Created {formatDate(profile.created_at)}</span>
                        </div>
                        <div className="flex flex-wrap items-center gap-2">
                          <Badge variant="secondary">{profile.server_count} servers</Badge>
                          {profile.enabled_server_count > 0 ? (
                            <Badge variant="default">{profile.enabled_server_count} active</Badge>
                          ) : null}
                          {deactivated ? <Badge variant="destructive">Deactivated</Badge> : null}
                        </div>
                      </div>
                      <div className="flex gap-2">
                        {canDeactivate(profile) ? (
                          <Button
                            variant="outline"
                            size="sm"
                            className="border-orange-300 text-orange-600 hover:bg-orange-50"
                            onClick={() => setDeactivateProfile(profile)}
                          >
                            <Power className="size-4" />
                            Deactivate
                          </Button>
                        ) : null}
                        {deactivated ? (
                          <Button
                            variant="outline"
                            size="sm"
                            className="border-green-300 text-green-700 hover:bg-green-50"
                            onClick={() => setReactivateProfile(profile)}
                          >
                            <Power className="size-4" />
                            Reactivate
                          </Button>
                        ) : null}
                      </div>
                    </div>

                    <div className="mt-4">
                      <button
                        type="button"
                        className="flex w-full items-center gap-2 text-left text-sm font-medium"
                        onClick={() => toggleProfile(profile.id)}
                        aria-expanded={expanded}
                      >
                        {expanded ? (
                          <ChevronDown className="size-4" />
                        ) : (
                          <ChevronRight className="size-4" />
                        )}
                        Server Installations ({profile.servers.length})
                      </button>
                      {expanded ? (
                        <div className="mt-3">
                          <Table>
                            <TableHeader>
                              <TableRow>
                                <TableHead>Name</TableHead>
                                <TableHead>Server</TableHead>
                                <TableHead>Status</TableHead>
                                <TableHead>Installed</TableHead>
                              </TableRow>
                            </TableHeader>
                            <TableBody>
                              {profile.servers.map((server) => (
                                <TableRow key={server.id}>
                                  <TableCell>{server.name}</TableCell>
                                  <TableCell>{server.server_name}</TableCell>
                                  <TableCell>
                                    <Badge variant={serverStatusVariant(server.status)}>
                                      {server.status}
                                    </Badge>
                                  </TableCell>
                                  <TableCell className="text-muted-foreground text-sm">
                                    {formatDate(server.created_at)}
                                  </TableCell>
                                </TableRow>
                              ))}
                            </TableBody>
                          </Table>
                        </div>
                      ) : null}
                    </div>
                  </div>
                );
              })}
            </div>
          )}
        </CardContent>
      </Card>

      {canManageRoles ? (
        <>
          <AssignRoleDialog
            open={assignOpen}
            onOpenChange={setAssignOpen}
            userId={user.id}
            userName={userName}
            roles={allRoles}
            assignedRoleIds={assignedRoleIds}
            onAssigned={() => {
              void loadRoles();
              void loadUser();
            }}
          />
          <RevokeRoleDialog
            role={revokeRole}
            userId={user.id}
            userName={userName}
            onClose={() => setRevokeRole(null)}
            onRevoked={() => {
              void loadRoles();
              void loadUser();
            }}
          />
        </>
      ) : null}

      <ConfirmDialog
        open={deactivateProfile !== null}
        onOpenChange={(open) => {
          if (!open) setDeactivateProfile(null);
        }}
        title="Deactivate Profile"
        description={`Are you sure you want to deactivate the profile "${deactivateProfile?.name ?? ""}"? This will set all server installations in this profile to draft status, effectively disabling them. This action can be reversed later.`}
        confirmLabel="Deactivate Profile"
        destructive
        onConfirm={async () => {
          await deactivate();
          setDeactivateProfile(null);
        }}
      />
      <ConfirmDialog
        open={reactivateProfile !== null}
        onOpenChange={(open) => {
          if (!open) setReactivateProfile(null);
        }}
        title="Reactivate Profile"
        description={`Are you sure you want to reactivate the profile "${reactivateProfile?.name ?? ""}"? This will set all server installations in this profile back to "installed" status, making them available for use again.`}
        confirmLabel="Reactivate Profile"
        onConfirm={async () => {
          await reactivate();
          setReactivateProfile(null);
        }}
      />
    </PageContainer>
  );
}
