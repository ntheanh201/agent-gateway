import { useCallback, useEffect, useState } from "react";
import { Link } from "react-router-dom";
import {
  Eye,
  Globe,
  Loader2,
  Lock,
  MoreHorizontal,
  Pencil,
  Plus,
  Power,
  PowerOff,
  RefreshCw,
  Trash2,
  Users,
} from "lucide-react";
import { api } from "@/lib/api";
import { formatDate, parseError } from "@/lib/utils";
import { PageContainer, PageHeader } from "@/components/common/page-header";
import { ConfirmDialog } from "@/components/common/confirm-dialog";
import { Button } from "@/components/ui/button";
import { Badge } from "@/components/ui/badge";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import type { McpServer, Profile } from "@/lib/types";

export default function ProfilesManagePage() {
  const [profiles, setProfiles] = useState<Profile[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [pendingDelete, setPendingDelete] = useState<Profile | null>(null);

  const loadProfiles = useCallback(async () => {
    setLoading(true);
    setError("");
    try {
      const [profileResponse] = await Promise.all([
        api.get<{ profiles: Profile[] }>("/api/profiles"),
        api.get<{ profiles: Profile[] }>("/api/profiles/public"),
        api.get<{ servers: McpServer[] }>("/api/mcp/servers", { status: "published" }),
      ]);
      setProfiles(profileResponse.profiles ?? []);
    } catch (err) {
      setError(parseError(err) || "Failed to fetch data");
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void loadProfiles();
  }, [loadProfiles]);

  async function deleteProfile(profile: Profile) {
    try {
      await api.del(`/api/profiles/${profile.id}`);
      await loadProfiles();
    } catch (err) {
      setError(parseError(err) || "Unknown error");
    } finally {
      setPendingDelete(null);
    }
  }

  async function toggleProfileState(profile: Profile) {
    const shouldReactivate = Number(profile.enabled_server_count ?? 0) === 0;
    try {
      setError("");
      await api.post(
        `/api/profiles/${profile.id}/${shouldReactivate ? "reactivate" : "deactivate"}`,
      );
      await loadProfiles();
    } catch (err) {
      setError(parseError(err) || "Unknown error");
    }
  }

  return (
    <PageContainer>
      <PageHeader
        title="Manage Profiles"
        description="Organize your MCP server configurations into profiles"
        actions={
          <>
            <Button variant="outline" onClick={() => void loadProfiles()} disabled={loading}>
              <RefreshCw />
              Refresh
            </Button>
            <Button asChild>
              <Link to="/profiles/create">
                <Plus />
                Create Profile
              </Link>
            </Button>
          </>
        }
      />

      {loading ? (
        <div className="text-muted-foreground flex items-center justify-center gap-2 py-16 text-sm">
          <Loader2 className="size-6 animate-spin" />
          Loading profiles...
        </div>
      ) : error ? (
        <div
          role="alert"
          className="bg-destructive/15 border-destructive/20 text-destructive rounded-md border p-4 text-sm"
        >
          {error}
        </div>
      ) : (
        <Card>
          <div className="border-b px-6">
            <nav className="flex gap-4">
              <button
                type="button"
                className="border-primary text-primary -mb-px border-b-2 px-1 py-3 text-sm font-medium"
              >
                My Profiles ({profiles.length})
              </button>
            </nav>
          </div>
          <CardHeader>
            <CardTitle>Your Profiles</CardTitle>
            <CardDescription>
              Manage your profile configurations and server installations
            </CardDescription>
          </CardHeader>
          <CardContent>
            {profiles.length === 0 ? (
              <div className="flex flex-col items-center justify-center gap-4 py-10 text-center">
                <Users className="text-muted-foreground mx-auto mb-1 h-12 w-12" />
                <div className="space-y-1">
                  <h3 className="font-semibold">No profiles yet</h3>
                  <p className="text-muted-foreground text-sm">
                    Create your first profile to organize your MCP server configurations.
                  </p>
                </div>
                <Button asChild>
                  <Link to="/profiles/create">
                    <Plus />
                    Create Profile
                  </Link>
                </Button>
              </div>
            ) : (
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>Profile</TableHead>
                    <TableHead>Servers</TableHead>
                    <TableHead>Visibility</TableHead>
                    <TableHead>Created</TableHead>
                    <TableHead className="w-[70px]" />
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {profiles.map((profile) => {
                    const total = Number(profile.server_count ?? 0);
                    const active = Number(profile.enabled_server_count ?? 0);
                    return (
                      <TableRow key={profile.id}>
                        <TableCell>
                          <Link
                            to={`/profiles/${profile.id}`}
                            className="text-primary cursor-pointer font-medium hover:underline"
                          >
                            {profile.name}
                          </Link>
                          {profile.description ? (
                            <p className="text-muted-foreground text-sm">{profile.description}</p>
                          ) : null}
                        </TableCell>
                        <TableCell>
                          <div className="flex flex-wrap items-center gap-2">
                            <Badge variant="secondary">{total} total</Badge>
                            {active > 0 ? <Badge variant="default">{active} active</Badge> : null}
                          </div>
                        </TableCell>
                        <TableCell>
                          <span className="text-muted-foreground inline-flex items-center gap-1.5 text-sm">
                            {profile.is_public ? (
                              <>
                                <Globe className="size-4" />
                                Public
                              </>
                            ) : (
                              <>
                                <Lock className="size-4" />
                                Private
                              </>
                            )}
                          </span>
                        </TableCell>
                        <TableCell className="text-muted-foreground text-sm">
                          {formatDate(profile.created_at)}
                        </TableCell>
                        <TableCell>
                          <DropdownMenu>
                            <DropdownMenuTrigger asChild>
                              <Button variant="ghost" size="icon" aria-label="Profile actions">
                                <MoreHorizontal />
                              </Button>
                            </DropdownMenuTrigger>
                            <DropdownMenuContent align="end">
                              <DropdownMenuItem asChild>
                                <Link to={`/profiles/${profile.id}`}>
                                  <Eye />
                                  View Details
                                </Link>
                              </DropdownMenuItem>
                              <DropdownMenuItem asChild>
                                <Link to={`/profiles/${profile.id}/edit`}>
                                  <Pencil />
                                  Edit Profile
                                </Link>
                              </DropdownMenuItem>
                              <DropdownMenuItem onClick={() => void toggleProfileState(profile)}>
                                {Number(profile.enabled_server_count ?? 0) === 0 ? (
                                  <>
                                    <Power />
                                    Reactivate
                                  </>
                                ) : (
                                  <>
                                    <PowerOff />
                                    Deactivate
                                  </>
                                )}
                              </DropdownMenuItem>
                              {profile.name !== "default" ? (
                                <>
                                  <DropdownMenuSeparator />
                                  <DropdownMenuItem
                                    className="text-destructive"
                                    onClick={() => setPendingDelete(profile)}
                                  >
                                    <Trash2 />
                                    Delete
                                  </DropdownMenuItem>
                                </>
                              ) : null}
                            </DropdownMenuContent>
                          </DropdownMenu>
                        </TableCell>
                      </TableRow>
                    );
                  })}
                </TableBody>
              </Table>
            )}
          </CardContent>
        </Card>
      )}

      <ConfirmDialog
        open={pendingDelete !== null}
        onOpenChange={(open) => {
          if (!open) setPendingDelete(null);
        }}
        title="Delete Profile"
        description={
          pendingDelete
            ? `Are you sure you want to delete the profile "${pendingDelete.name}"? This action cannot be undone.`
            : undefined
        }
        confirmLabel="Delete"
        destructive
        onConfirm={async () => {
          if (pendingDelete) await deleteProfile(pendingDelete);
        }}
      />
    </PageContainer>
  );
}
