import { useCallback, useEffect, useMemo, useState } from "react";
import { Crown, Eye, Settings, Shield, UserMinus, UserPlus } from "lucide-react";
import type { Capability, Role } from "@/lib/types";
import { api } from "@/lib/api";
import type { UserRolesResponse } from "@/components/admin/types";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Label } from "@/components/ui/label";
import { Select } from "@/components/ui/select";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Spinner } from "@/components/ui/spinner";

const ROLE_ICONS = {
  "Super Admin": Crown,
  "Registry Manager": Settings,
  Auditor: Eye,
} as const;

export function RoleBadge({ role }: { role: Role }) {
  const Icon = ROLE_ICONS[role.name as keyof typeof ROLE_ICONS] ?? Shield;
  const variant =
    role.name === "Super Admin"
      ? "default"
      : role.name === "Registry Manager"
        ? "secondary"
        : "outline";
  return (
    <Badge variant={variant} className="gap-1">
      <Icon className="size-3" />
      {role.name}
    </Badge>
  );
}

function roleErrorMessage(error: unknown): string {
  return error instanceof Error ? error.message : "Unknown error";
}

export function AssignRoleDialog({
  open,
  onOpenChange,
  userId,
  userName,
  roles,
  assignedRoleIds,
  onAssigned,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  userId: string;
  userName: string;
  roles: Role[];
  assignedRoleIds: string[];
  onAssigned: () => void;
}) {
  const [selectedRoleId, setSelectedRoleId] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    if (!open) {
      setSelectedRoleId("");
      setError(null);
      setSubmitting(false);
    }
  }, [open]);

  const availableRoles = useMemo(
    () => roles.filter((role) => !assignedRoleIds.includes(role.id)),
    [roles, assignedRoleIds],
  );
  const selectedRole = roles.find((role) => role.id === selectedRoleId) ?? null;

  const submit = async () => {
    if (!selectedRoleId || submitting) return;
    setSubmitting(true);
    setError(null);
    try {
      await api.post("/api/rbac/assign-role", { user_id: userId, role_id: selectedRoleId });
      setSelectedRoleId("");
      onAssigned();
      onOpenChange(false);
    } catch (assignError) {
      const message = roleErrorMessage(assignError);
      setError(message);
      alert(`Failed to assign role: ${message}`);
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2">
            <UserPlus className="size-5" />
            Assign Role to {userName}
          </DialogTitle>
          <DialogDescription>
            Select a role to assign to this user. This will grant them the associated capabilities.
          </DialogDescription>
        </DialogHeader>
        <div className="space-y-3">
          <div className="space-y-2">
            <Label htmlFor="assign-role-select">Select a role to assign</Label>
            <Select
              id="assign-role-select"
              aria-label="Select a role to assign"
              value={selectedRoleId}
              onChange={(event) => setSelectedRoleId(event.target.value)}
              disabled={submitting || availableRoles.length === 0}
            >
              <option value="">Select a role to assign</option>
              {availableRoles.map((role) => (
                <option key={role.id} value={role.id}>
                  {role.name}
                  {role.description ? ` - ${role.description}` : ""}
                </option>
              ))}
            </Select>
          </div>
          {selectedRole ? (
            <div className="bg-muted/60 rounded-md border p-3">
              <p className="mb-2 text-sm font-medium">This role grants:</p>
              {selectedRole.capabilities.length === 0 ? (
                <p className="text-muted-foreground text-sm">No capabilities</p>
              ) : (
                <div className="flex flex-wrap gap-1.5">
                  {selectedRole.capabilities.map((capability) => (
                    <Badge key={capability.id} variant="secondary">
                      {capability.name}
                    </Badge>
                  ))}
                </div>
              )}
            </div>
          ) : null}
          {error ? <p className="text-destructive text-sm">{error}</p> : null}
        </div>
        <DialogFooter>
          <Button variant="outline" onClick={() => onOpenChange(false)} disabled={submitting}>
            Cancel
          </Button>
          <Button onClick={submit} disabled={!selectedRoleId || submitting}>
            {submitting ? <Spinner className="size-4" /> : <UserPlus className="size-4" />}
            {submitting ? "Assigning..." : "Assign Role"}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export function RevokeRoleDialog({
  role,
  userId,
  userName,
  onClose,
  onRevoked,
}: {
  role: Role | null;
  userId: string;
  userName: string;
  onClose: () => void;
  onRevoked: () => void;
}) {
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const submit = async () => {
    if (!role || submitting) return;
    setSubmitting(true);
    setError(null);
    try {
      await api.post("/api/rbac/revoke-role", { user_id: userId, role_id: role.id });
      onRevoked();
      onClose();
    } catch (revokeError) {
      const message = roleErrorMessage(revokeError);
      setError(message);
      alert(`Failed to revoke role: ${message}`);
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <Dialog open={role !== null} onOpenChange={(open) => (!open ? onClose() : undefined)}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle className="text-destructive flex items-center gap-2">
            <UserMinus className="size-5" />
            Revoke Role
          </DialogTitle>
          <DialogDescription>
            Are you sure you want to revoke the "{role?.name ?? ""}" role from {userName}? This will
            remove all associated capabilities from this user.
          </DialogDescription>
        </DialogHeader>
        {error ? <p className="text-destructive text-sm">{error}</p> : null}
        <DialogFooter>
          <Button variant="outline" onClick={onClose} disabled={submitting}>
            Cancel
          </Button>
          <Button variant="destructive" onClick={submit} disabled={submitting}>
            {submitting ? <Spinner className="size-4" /> : <UserMinus className="size-4" />}
            {submitting ? "Revoking..." : "Revoke Role"}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export function ManageUserRolesDialog({
  open,
  onOpenChange,
  userId,
  userName,
  allRoles,
  onChanged,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  userId: string;
  userName: string;
  allRoles: Role[];
  onChanged: () => void;
}) {
  const [roles, setRoles] = useState<Role[]>([]);
  const [capabilities, setCapabilities] = useState<Capability[]>([]);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [assignOpen, setAssignOpen] = useState(false);
  const [revokeRole, setRevokeRole] = useState<Role | null>(null);

  const load = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      const data = await api.get<UserRolesResponse>(`/api/rbac/users/${userId}/roles`);
      setRoles(data.roles ?? []);
      setCapabilities(data.capabilities ?? []);
    } catch (loadError) {
      setError(roleErrorMessage(loadError));
    } finally {
      setLoading(false);
    }
  }, [userId]);

  useEffect(() => {
    if (open) {
      void load();
    } else {
      setRoles([]);
      setCapabilities([]);
      setAssignOpen(false);
      setRevokeRole(null);
    }
  }, [open, load]);

  const assignedRoleIds = roles.map((role) => role.id);
  const allAssigned =
    allRoles.length > 0 && allRoles.every((role) => assignedRoleIds.includes(role.id));

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="max-h-[90vh] overflow-y-auto">
        <DialogHeader>
          <DialogTitle>Manage Roles</DialogTitle>
          <DialogDescription>Assign and manage roles for {userName}</DialogDescription>
        </DialogHeader>
        <div className="space-y-4">
          <div className="flex items-center justify-between gap-2">
            <h3 className="text-sm font-semibold">Current Roles ({roles.length})</h3>
            <Button
              size="sm"
              variant="outline"
              onClick={() => setAssignOpen(true)}
              disabled={allAssigned}
            >
              <UserPlus className="size-4" />
              Assign Role
            </Button>
          </div>
          {loading ? (
            <div className="text-muted-foreground flex items-center justify-center gap-2 py-6 text-sm">
              <Spinner className="size-4" />
              Loading role information...
            </div>
          ) : null}
          {error ? (
            <div className="border-destructive/20 bg-destructive/15 rounded-md border p-3">
              <p className="text-destructive text-sm">{error}</p>
            </div>
          ) : null}
          {!loading && !error ? (
            roles.length === 0 ? (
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
            )
          ) : null}
          <div>
            <h3 className="mb-2 text-sm font-semibold">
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
        </div>
        <DialogFooter>
          <Button variant="outline" onClick={() => onOpenChange(false)}>
            Close
          </Button>
        </DialogFooter>
        <AssignRoleDialog
          open={assignOpen}
          onOpenChange={setAssignOpen}
          userId={userId}
          userName={userName}
          roles={allRoles}
          assignedRoleIds={assignedRoleIds}
          onAssigned={() => {
            void load();
            onChanged();
          }}
        />
        <RevokeRoleDialog
          role={revokeRole}
          userId={userId}
          userName={userName}
          onClose={() => setRevokeRole(null)}
          onRevoked={() => {
            void load();
            onChanged();
          }}
        />
      </DialogContent>
    </Dialog>
  );
}
