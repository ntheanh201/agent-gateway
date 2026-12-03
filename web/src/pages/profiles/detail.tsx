import { useCallback, useEffect, useMemo, useState } from "react";
import { Link, useNavigate, useParams, useSearchParams } from "react-router-dom";
import {
  ArrowLeft,
  CheckCircle2,
  Copy,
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
  Server,
  Settings,
  ToggleLeft,
  ToggleRight,
  Trash2,
  TriangleAlert,
} from "lucide-react";
import { api } from "@/lib/api";
import { copyToClipboard, formatDate, parseError } from "@/lib/utils";
import { PageContainer } from "@/components/common/page-header";
import { ConfirmDialog } from "@/components/common/confirm-dialog";
import { Button } from "@/components/ui/button";
import { Badge } from "@/components/ui/badge";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Spinner } from "@/components/ui/spinner";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import {
  AgentInstructionsDialog,
  AGENTS,
  INSTRUCTIONS_CSS,
} from "@/components/profiles/agent-instructions";
import type { Profile, ProfileServer } from "@/lib/types";

interface ConfigResponse {
  config?: Record<string, unknown>;
  auth_type?: string;
}

export default function ProfileDetailPage() {
  const { profileId = "" } = useParams<{ profileId: string }>();
  const navigate = useNavigate();
  const [searchParams] = useSearchParams();
  const [profile, setProfile] = useState<Profile | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [instructionsOpen, setInstructionsOpen] = useState(false);
  const [selectedAgent, setSelectedAgent] = useState<string | null>(null);
  const [configDialogOpen, setConfigDialogOpen] = useState(false);
  const [selectedInstallation, setSelectedInstallation] = useState<ProfileServer | null>(null);
  const [config, setConfig] = useState<Record<string, unknown>>({});
  const [configLoading, setConfigLoading] = useState(false);
  const [configError, setConfigError] = useState("");
  const [pendingRemove, setPendingRemove] = useState<ProfileServer | null>(null);
  const [pendingDelete, setPendingDelete] = useState(false);

  const successMessage = useMemo(() => {
    const installSuccess = searchParams.get("install_success");
    const oauthSuccess = searchParams.get("oauth_success");
    const server = searchParams.get("server");
    if (installSuccess && server) {
      return `Successfully installed "${server}" to this profile!`;
    }
    if (oauthSuccess && server) {
      return `Successfully authenticated "${server}"!`;
    }
    return "";
  }, [searchParams]);

  const loadProfile = useCallback(
    async (showLoading = true) => {
      if (showLoading) setLoading(true);
      setError("");
      try {
        const data = await api.get<{ profile: Profile }>(`/api/profiles/${profileId}`);
        setProfile(data.profile);
      } catch (err) {
        setError(parseError(err) || "Failed to fetch profile");
      } finally {
        if (showLoading) setLoading(false);
      }
    },
    [profileId],
  );

  useEffect(() => {
    void loadProfile();
  }, [loadProfile]);

  useEffect(() => {
    const style = document.createElement("style");
    style.textContent = INSTRUCTIONS_CSS;
    document.head.appendChild(style);
    return () => {
      document.head.removeChild(style);
    };
  }, []);

  const servers = profile?.servers ?? [];
  const activeServers = servers.filter((server) => server.status === "active");
  const mcpUrl = `${window.location.origin}/api/profiles/${profileId}/mcp`;

  function openAgentInstructions(agentKey: string) {
    setSelectedAgent(agentKey);
    setInstructionsOpen(true);
  }

  async function toggleInstallation(installation: ProfileServer) {
    const status = installation.status === "active" ? "installed" : "active";
    try {
      setError("");
      await api.put(`/api/profiles/${profileId}/servers/${installation.id}`, { status });
      await loadProfile(false);
    } catch (err) {
      setError(parseError(err) || "Unknown error");
    }
  }

  async function openConfig(installation: ProfileServer) {
    setSelectedInstallation(installation);
    setConfigDialogOpen(true);
    setConfig({});
    setConfigError("");
    setConfigLoading(true);
    try {
      const data = await api.get<ConfigResponse>(
        `/api/profiles/${profileId}/servers/${installation.id}/config`,
      );
      setConfig(data.config ?? {});
    } catch (err) {
      setConfigError(parseError(err) || "Unknown error");
    } finally {
      setConfigLoading(false);
    }
  }

  async function removeInstallation(installation: ProfileServer) {
    try {
      await api.del(`/api/profiles/${profileId}/servers/${installation.id}`);
      await loadProfile(false);
    } catch (err) {
      setError(parseError(err) || "Unknown error");
    } finally {
      setPendingRemove(null);
    }
  }

  async function toggleProfileState() {
    const endpoint = activeServers.length > 0 ? "deactivate" : "reactivate";
    try {
      setError("");
      await api.post(`/api/profiles/${profileId}/${endpoint}`);
      await loadProfile(false);
    } catch (err) {
      setError(parseError(err) || "Unknown error");
    }
  }

  async function deleteProfile() {
    try {
      await api.del(`/api/profiles/${profileId}`);
      navigate("/profiles/manage");
    } catch (err) {
      setError(parseError(err) || "Unknown error");
      setPendingDelete(false);
    }
  }

  if (loading) {
    return (
      <PageContainer>
        <div className="text-muted-foreground flex items-center justify-center gap-2 py-16 text-sm">
          <Spinner />
          Loading profile...
        </div>
      </PageContainer>
    );
  }

  if (!profile) {
    return (
      <PageContainer>
        <div className="mx-auto flex max-w-md flex-col items-center gap-4 py-16 text-center">
          <h2 className="text-2xl font-semibold">Profile not found</h2>
          <p className="text-muted-foreground text-sm">The requested profile could not be found.</p>
          <Button asChild variant="outline">
            <Link to="/profiles/manage">
              <ArrowLeft />
              Back to Profiles
            </Link>
          </Button>
        </div>
      </PageContainer>
    );
  }

  return (
    <PageContainer>
      <div className="flex flex-col gap-4">
        <div className="flex flex-wrap items-start justify-between gap-4">
          <div className="flex items-start gap-2">
            <Button variant="ghost" size="icon" asChild aria-label="Back to profiles">
              <Link to="/profiles/manage">
                <ArrowLeft />
              </Link>
            </Button>
            <div className="space-y-1">
              <div className="flex flex-wrap items-center gap-3">
                <h1 className="text-2xl font-semibold tracking-tight">{profile.name}</h1>
                <span className="text-muted-foreground inline-flex items-center gap-1 text-sm">
                  {profile.is_public ? (
                    <>
                      <Globe className="h-4 w-4" />
                      Public
                    </>
                  ) : (
                    <>
                      <Lock className="h-4 w-4" />
                      Private
                    </>
                  )}
                </span>
              </div>
              {profile.description ? (
                <p className="text-muted-foreground text-sm">{profile.description}</p>
              ) : null}
            </div>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <Button variant="outline" onClick={() => void loadProfile()} disabled={loading}>
              <RefreshCw />
              Refresh
            </Button>
            <Button variant="outline" asChild>
              <Link to={`/profiles/${profile.id}/edit`}>
                <Pencil />
                Edit
              </Link>
            </Button>
            <Button variant="outline" onClick={() => void toggleProfileState()}>
              {activeServers.length > 0 ? <PowerOff /> : <Power />}
              {activeServers.length > 0 ? "Deactivate" : "Reactivate"}
            </Button>
            {profile.name !== "default" ? (
              <Button variant="destructive" onClick={() => setPendingDelete(true)}>
                <Trash2 />
                Delete
              </Button>
            ) : null}
            <Button asChild>
              <Link to="/mcp-servers/view">
                <Plus />
                Install Server
              </Link>
            </Button>
          </div>
        </div>

        {successMessage ? (
          <div className="flex items-center gap-2 rounded-md border border-green-200 bg-green-50 p-3 text-sm text-green-800">
            <CheckCircle2 className="size-4" />
            {successMessage}
          </div>
        ) : null}

        {error ? (
          <div
            role="alert"
            className="bg-destructive/15 border-destructive/20 text-destructive rounded-md border p-3 text-sm"
          >
            {error}
          </div>
        ) : null}
      </div>

      <div className="grid gap-4 md:grid-cols-3">
        <Card>
          <CardHeader>
            <CardDescription className="flex items-center gap-2">
              <Server className="size-4" />
              Installed Servers
            </CardDescription>
            <CardTitle className="text-3xl">{servers.length}</CardTitle>
          </CardHeader>
          <CardContent>
            <p className="text-muted-foreground text-sm">{activeServers.length} active</p>
          </CardContent>
        </Card>
        <Card>
          <CardHeader>
            <CardDescription className="flex items-center gap-2">
              <Settings className="size-4" />
              Profile Type
            </CardDescription>
            <CardTitle className="text-3xl">{profile.is_public ? "Public" : "Private"}</CardTitle>
          </CardHeader>
          <CardContent>
            <p className="text-muted-foreground text-sm">
              {profile.is_public ? "Visible to all users" : "Only visible to you"}
            </p>
          </CardContent>
        </Card>
        <Card>
          <CardHeader>
            <CardDescription className="flex items-center gap-2">
              <Eye className="size-4" />
              Created
            </CardDescription>
            <CardTitle className="text-3xl">{formatDate(profile.created_at)}</CardTitle>
          </CardHeader>
          <CardContent>
            <p className="text-muted-foreground text-sm">
              Modified {formatDate(profile.modified_at)}
            </p>
          </CardContent>
        </Card>
      </div>

      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2">
            <Globe className="size-5 text-blue-600" />
            MCP Server Installation
          </CardTitle>
          <CardDescription>
            Connect to this profile as a virtual MCP server from your agent / AI app
          </CardDescription>
        </CardHeader>
        <CardContent className="space-y-4">
          <p className="text-sm font-medium">
            Pick your agent / AI app to learn how to add this profile:
          </p>
          <div className="grid grid-cols-6 gap-6 sm:grid-cols-8 md:grid-cols-10 lg:grid-cols-11">
            {AGENTS.map((agent) => (
              <button
                key={agent.key}
                type="button"
                title={agent.name}
                aria-label={agent.name}
                onClick={() => openAgentInstructions(agent.key)}
                className="flex aspect-square items-center justify-center rounded-md border bg-white p-2 transition-colors hover:bg-muted"
              >
                <img
                  src={`/agents/${agent.key}.svg`}
                  alt={agent.name}
                  className="h-8 w-8 object-contain"
                  onError={(event) => {
                    event.currentTarget.src = "/agents/mcp.svg";
                  }}
                />
              </button>
            ))}
          </div>

          <div className="space-y-2">
            <p className="text-sm font-medium">MCP Endpoint URL</p>
            <div className="flex flex-wrap items-center gap-2">
              <code className="bg-muted flex-1 overflow-x-auto rounded-md px-3 py-2 font-mono text-sm">
                {mcpUrl}
              </code>
              <Button
                variant="outline"
                onClick={() => {
                  void copyToClipboard(mcpUrl).catch(() => undefined);
                }}
              >
                <Copy />
                Copy
              </Button>
            </div>
          </div>

          <div className="space-y-2">
            <p className="text-sm font-medium">Active Servers</p>
            <p className="text-sm">
              This virtual MCP server aggregates <strong>{activeServers.length}</strong> active
              servers in this profile
            </p>
            {activeServers.length === 0 ? (
              <div className="flex items-center gap-2 rounded-md bg-amber-50 p-3 text-sm text-amber-600">
                <TriangleAlert className="size-4" />
                No active servers. Install and activate servers to use this connection.
              </div>
            ) : null}
          </div>
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle>Server Installations</CardTitle>
          <CardDescription>Manage the MCP servers installed in this profile</CardDescription>
        </CardHeader>
        <CardContent>
          {servers.length === 0 ? (
            <div className="flex flex-col items-center justify-center gap-4 py-10 text-center">
              <Server className="text-muted-foreground h-12 w-12" />
              <div className="space-y-1">
                <h3 className="font-semibold">No servers installed</h3>
                <p className="text-muted-foreground text-sm">
                  Install MCP servers to add functionality to this profile.
                </p>
              </div>
              <Button asChild>
                <Link to="/mcp-servers/view">
                  <Plus />
                  Browse Servers
                </Link>
              </Button>
            </div>
          ) : (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>Server</TableHead>
                  <TableHead>Status</TableHead>
                  <TableHead>Transport</TableHead>
                  <TableHead>Auth Type</TableHead>
                  <TableHead>Installed</TableHead>
                  <TableHead className="w-[70px]" />
                </TableRow>
              </TableHeader>
              <TableBody>
                {servers.map((installation) => {
                  const tools = installation.allowed_tools ?? [];
                  const enabledTools = tools.filter((tool) => tool.enabled).length;
                  return (
                    <TableRow key={installation.id}>
                      <TableCell>
                        <p className="font-medium">{installation.name}</p>
                        <p className="text-muted-foreground text-sm">{installation.server_name}</p>
                        {tools.length > 0 ? (
                          <p className="text-muted-foreground text-xs">
                            {enabledTools} of {tools.length} tools enabled
                          </p>
                        ) : null}
                      </TableCell>
                      <TableCell>
                        <div className="flex items-center gap-2">
                          <Button
                            variant="ghost"
                            size="icon"
                            className="size-7"
                            aria-label={
                              installation.status === "active"
                                ? `Deactivate ${installation.name}`
                                : `Activate ${installation.name}`
                            }
                            onClick={() => void toggleInstallation(installation)}
                          >
                            {installation.status === "active" ? (
                              <ToggleRight className="size-5 text-green-600" />
                            ) : (
                              <ToggleLeft className="text-muted-foreground size-5" />
                            )}
                          </Button>
                          <Badge
                            variant={installation.status === "active" ? "default" : "secondary"}
                          >
                            {installation.status === "active" ? "Active" : "Installed"}
                          </Badge>
                        </div>
                      </TableCell>
                      <TableCell>
                        <Badge variant="outline">{installation.transport}</Badge>
                      </TableCell>
                      <TableCell>
                        <Badge variant="outline">{installation.auth_type}</Badge>
                      </TableCell>
                      <TableCell>{formatDate(installation.created_at)}</TableCell>
                      <TableCell>
                        <DropdownMenu>
                          <DropdownMenuTrigger asChild>
                            <Button variant="ghost" size="icon" aria-label="Installation actions">
                              <MoreHorizontal />
                            </Button>
                          </DropdownMenuTrigger>
                          <DropdownMenuContent align="end">
                            <DropdownMenuItem onClick={() => void openConfig(installation)}>
                              <Settings />
                              View Config
                            </DropdownMenuItem>
                            <DropdownMenuSeparator />
                            <DropdownMenuItem
                              className="text-destructive"
                              onClick={() => setPendingRemove(installation)}
                            >
                              <Trash2 />
                              Remove
                            </DropdownMenuItem>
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

      <AgentInstructionsDialog
        open={instructionsOpen}
        onOpenChange={setInstructionsOpen}
        agentKey={selectedAgent}
        mcpUrl={mcpUrl}
        profileName={profile.name}
      />

      <Dialog open={configDialogOpen} onOpenChange={setConfigDialogOpen}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>Server Configuration</DialogTitle>
            <DialogDescription>
              Configuration for &quot;{selectedInstallation?.name ?? ""}&quot;
            </DialogDescription>
          </DialogHeader>
          {configLoading ? (
            <div className="text-muted-foreground flex items-center gap-2 py-4 text-sm">
              <Loader2 className="size-4 animate-spin" />
              Loading configuration...
            </div>
          ) : configError ? (
            <p role="alert" className="text-destructive text-sm">
              {configError}
            </p>
          ) : (
            <div className="space-y-4">
              <div className="space-y-1">
                <p className="text-sm font-medium">Server Details</p>
                <p className="text-sm">
                  <strong>Name:</strong> {selectedInstallation?.server_name}
                </p>
                <p className="text-sm">
                  <strong>Endpoint:</strong> {selectedInstallation?.endpoint}
                </p>
                <p className="text-sm">
                  <strong>Transport:</strong> {selectedInstallation?.transport}
                </p>
                <p className="text-sm">
                  <strong>Auth Type:</strong> {selectedInstallation?.auth_type}
                </p>
              </div>
              <div className="space-y-1">
                <p className="text-sm font-medium">Configuration</p>
                <pre className="bg-muted max-h-64 overflow-auto rounded-md p-3 text-xs">
                  {JSON.stringify(config, null, 2)}
                </pre>
              </div>
            </div>
          )}
          <DialogFooter>
            <Button variant="outline" onClick={() => setConfigDialogOpen(false)}>
              Close
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <ConfirmDialog
        open={pendingRemove !== null}
        onOpenChange={(open) => {
          if (!open) setPendingRemove(null);
        }}
        title="Remove Server"
        description={
          pendingRemove
            ? `Remove "${pendingRemove.name}" from this profile? This action cannot be undone.`
            : undefined
        }
        confirmLabel="Remove"
        destructive
        onConfirm={async () => {
          if (pendingRemove) await removeInstallation(pendingRemove);
        }}
      />

      <ConfirmDialog
        open={pendingDelete}
        onOpenChange={setPendingDelete}
        title="Delete Profile"
        description={`Are you sure you want to delete the profile "${profile.name}"? This action cannot be undone.`}
        confirmLabel="Delete"
        destructive
        onConfirm={deleteProfile}
      />
    </PageContainer>
  );
}
