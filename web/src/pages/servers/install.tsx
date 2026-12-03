import { useCallback, useEffect, useMemo, useState } from "react";
import { useNavigate, useSearchParams } from "react-router-dom";
import { ArrowLeft, KeyRound, Loader2, Plug, Shield, TriangleAlert } from "lucide-react";
import { api } from "@/lib/api";
import { parseError, slugify } from "@/lib/utils";
import { PageContainer, PageHeader } from "@/components/common/page-header";
import { Button } from "@/components/ui/button";
import { Badge } from "@/components/ui/badge";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select } from "@/components/ui/select";
import { ServerLogo, serverLogoUrl } from "@/components/servers/server-logo";
import { Switch } from "@/components/servers/switch";
import { ToolSelector, type ToolSelectorTool } from "@/components/servers/tool-selector";
import type { McpServer, Profile, ProfileServer } from "@/lib/types";

interface InstallForm {
  profile_id: string;
  name: string;
  status: "active" | "installed";
  allowed_tools: ToolSelectorTool[];
}

interface InstallErrors {
  profile_id?: string;
  name?: string;
  general?: string;
}

const INSTALL_NAME_PATTERN = /^[a-z0-9-]+$/;

export default function ServersInstallPage() {
  const navigate = useNavigate();
  const [searchParams] = useSearchParams();
  const serverId = searchParams.get("server_id") ?? searchParams.get("serverId") ?? "";
  const profileIdParam = searchParams.get("profile_id") ?? searchParams.get("profileId") ?? "";
  const nameParam = searchParams.get("name") ?? "";

  const [server, setServer] = useState<McpServer | null>(null);
  const [profiles, setProfiles] = useState<Profile[]>([]);
  const [profileDetail, setProfileDetail] = useState<Profile | null>(null);
  const [loading, setLoading] = useState(true);
  const [submitting, setSubmitting] = useState(false);
  const [errors, setErrors] = useState<InstallErrors>({});
  const [form, setForm] = useState<InstallForm>({
    profile_id: "",
    name: "",
    status: "active",
    allowed_tools: [],
  });

  const loadData = useCallback(async () => {
    if (!serverId) {
      navigate("/mcp-servers/view", { replace: true });
      return;
    }
    setLoading(true);
    setErrors({});
    try {
      const [serverResponse, profileResponse] = await Promise.all([
        api.get<{ server: McpServer }>(`/api/mcp/servers/${serverId}`),
        api.get<{ profiles: Profile[] }>("/api/profiles"),
      ]);
      const loadedServer = serverResponse.server;
      const loadedProfiles = profileResponse.profiles ?? [];
      const defaultProfile = loadedProfiles.find((profile) => profile.name === "default");
      setServer(loadedServer);
      setProfiles(loadedProfiles);
      setForm({
        profile_id: profileIdParam || defaultProfile?.id || "",
        name: nameParam || slugify(loadedServer.name),
        status: "active",
        allowed_tools: (loadedServer.allowed_tools ?? [])
          .filter((tool) => tool.enabled !== false)
          .map((tool) => ({ ...tool, enabled: true })),
      });
    } catch {
      setErrors({ general: "Failed to load server information" });
      setServer(null);
    } finally {
      setLoading(false);
    }
  }, [nameParam, navigate, profileIdParam, serverId]);

  useEffect(() => {
    void loadData();
  }, [loadData]);

  useEffect(() => {
    if (!form.profile_id) {
      setProfileDetail(null);
      return;
    }
    let cancelled = false;
    void api
      .get<{ profile: Profile }>(`/api/profiles/${form.profile_id}`)
      .then((data) => {
        if (!cancelled) setProfileDetail(data.profile);
      })
      .catch(() => {
        if (!cancelled) setProfileDetail(null);
      });
    return () => {
      cancelled = true;
    };
  }, [form.profile_id]);

  const existingInstallations = useMemo(() => {
    if (!server || !profileDetail?.servers) return [];
    return profileDetail.servers.filter(
      (installation) =>
        (installation as ProfileServer & { server_id?: string }).server_id === server.id,
    );
  }, [profileDetail, server]);

  function validate(): InstallErrors {
    const next: InstallErrors = {};
    if (!form.profile_id) next.profile_id = "Please select a profile";
    const name = form.name.trim();
    if (!name) {
      next.name = "Installation name is required";
    } else if (name.length < 2) {
      next.name = "Installation name must be at least 2 characters";
    } else if (!INSTALL_NAME_PATTERN.test(name)) {
      next.name = "Installation name can only contain lowercase letters, numbers, and hyphens";
    } else if (
      existingInstallations.some(
        (installation) => installation.name.toLowerCase() === name.toLowerCase(),
      )
    ) {
      next.name = `Installation name "${name}" already exists in this profile`;
    }
    return next;
  }

  async function handleSubmit() {
    if (!server) return;
    const validation = validate();
    if (Object.keys(validation).length > 0) {
      setErrors(validation);
      return;
    }
    setSubmitting(true);
    setErrors({});
    try {
      const response = await api.post<{ installation: ProfileServer }>(
        `/api/profiles/${form.profile_id}/servers`,
        {
          server_id: server.id,
          name: form.name,
          status: server.auth_type === "oauth" ? "draft" : form.status,
          allowed_tools: form.allowed_tools.map((tool) => ({
            name: tool.name,
            description: tool.description,
            inputSchema: tool.inputSchema,
            enabled: tool.enabled !== false,
          })),
        },
      );

      if (server.auth_type === "oauth") {
        const next = `/profiles/${form.profile_id}?install_success=true&server=${encodeURIComponent(server.name)}&final_status=${form.status}`;
        window.location.href = `${window.location.origin}/api/oauth/login/installation/${response.installation.id}?next=${encodeURIComponent(next)}`;
        return;
      }

      navigate(
        `/profiles/${form.profile_id}?install_success=true&server=${encodeURIComponent(server.name)}`,
      );
    } catch (err) {
      const message = parseError(err);
      if (message.toLowerCase().includes("already exists")) {
        setErrors({
          name: "An installation with this name already exists in the selected profile",
        });
      } else {
        setErrors({ general: `Failed to install server: ${message}` });
      }
    } finally {
      setSubmitting(false);
    }
  }

  if (loading) {
    return (
      <PageContainer>
        <div className="flex h-64 items-center justify-center">
          <Loader2 className="size-8 animate-spin" />
        </div>
      </PageContainer>
    );
  }

  if (!server) {
    return (
      <PageContainer>
        <div className="flex flex-col items-center gap-4 py-16">
          <p className="text-destructive text-sm">Server not found</p>
          {errors.general ? (
            <p className="text-muted-foreground text-sm">{errors.general}</p>
          ) : null}
          <Button variant="outline" asChild>
            <a href="/mcp-servers/view">
              <ArrowLeft />
              Back to Servers
            </a>
          </Button>
        </div>
      </PageContainer>
    );
  }

  return (
    <PageContainer>
      <PageHeader
        title="Install MCP Server"
        description={`Install "${server.name}" to one of your profiles`}
      />

      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2">
            <ServerLogo src={serverLogoUrl(server)} name={server.name} className="h-6 w-10" />
            {server.name}
          </CardTitle>
          <CardDescription className="space-y-2">
            {server.description ? <span className="block">{server.description}</span> : null}
            <span className="flex flex-wrap gap-2">
              <Badge variant="outline">{server.transport?.toUpperCase()}</Badge>
              <Badge variant="outline">{server.auth_type?.toUpperCase()}</Badge>
            </span>
          </CardDescription>
        </CardHeader>
        <CardContent className="space-y-5">
          {server.auth_type === "oauth" ? (
            <div className="rounded-md border border-blue-200 bg-blue-50 p-4">
              <p className="flex items-center gap-2 text-sm font-medium text-blue-800">
                <Shield className="size-4" />
                OAuth Authentication Required
              </p>
              <p className="mt-1 text-sm text-blue-700">
                This server requires OAuth authentication. When you click &quot;Install &amp;
                Authenticate&quot; below, we&apos;ll install the server and then redirect you to
                authenticate. Each installation has its own separate authentication.
              </p>
            </div>
          ) : null}

          {errors.general ? (
            <div
              role="alert"
              className="flex items-center gap-2 rounded-md border border-red-200 bg-red-50 p-3 text-sm text-red-700"
            >
              <TriangleAlert className="size-4" />
              {errors.general}
            </div>
          ) : null}

          <div className="space-y-2">
            <Label htmlFor="profile-select">Install to Profile</Label>
            <Select
              id="profile-select"
              value={form.profile_id}
              className={errors.profile_id ? "border-destructive" : undefined}
              onChange={(event) => setForm((prev) => ({ ...prev, profile_id: event.target.value }))}
            >
              <option value="">Choose a profile...</option>
              {profiles.map((profile) => {
                const installedCount =
                  profileDetail?.id === profile.id ? existingInstallations.length : 0;
                return (
                  <option key={profile.id} value={profile.id}>
                    {profile.name}
                    {installedCount > 0 ? ` — ${installedCount} installed` : ""}
                  </option>
                );
              })}
            </Select>
            {errors.profile_id ? (
              <p className="text-destructive text-sm">{errors.profile_id}</p>
            ) : null}
          </div>

          <div className="space-y-2">
            <Label htmlFor="install-name">Installation Name</Label>
            <Input
              id="install-name"
              value={form.name}
              placeholder="e.g., my-weather-service"
              aria-invalid={Boolean(errors.name)}
              className={errors.name ? "border-destructive" : undefined}
              onChange={(event) => setForm((prev) => ({ ...prev, name: event.target.value }))}
            />
            {errors.name ? <p className="text-destructive text-sm">{errors.name}</p> : null}
            <p className="text-muted-foreground text-sm">
              A unique name for this server installation in your profile.{" "}
              {server.auth_type === "oauth"
                ? "Each installation will have its own authentication."
                : ""}
            </p>
          </div>

          {form.allowed_tools.length > 0 ? (
            <div className="space-y-2">
              <Label>Available Tools</Label>
              <p className="text-muted-foreground text-sm">
                Select which tools you want to enable for this installation.
              </p>
              <ToolSelector
                tools={form.allowed_tools}
                onToolToggle={(name, enabled) =>
                  setForm((prev) => ({
                    ...prev,
                    allowed_tools: prev.allowed_tools.map((tool) =>
                      tool.name === name ? { ...tool, enabled } : tool,
                    ),
                  }))
                }
                onToggleAll={(enabled) =>
                  setForm((prev) => ({
                    ...prev,
                    allowed_tools: prev.allowed_tools.map((tool) => ({ ...tool, enabled })),
                  }))
                }
              />
            </div>
          ) : null}

          <div className="flex items-start justify-between gap-4 rounded-md border p-4">
            <div className="space-y-1">
              <Label htmlFor="install-active">Activate immediately</Label>
              <p className="text-muted-foreground text-sm">
                The installation is available to your agents as soon as it is created.
              </p>
            </div>
            <Switch
              id="install-active"
              checked={form.status === "active"}
              onCheckedChange={(checked) =>
                setForm((prev) => ({ ...prev, status: checked ? "active" : "installed" }))
              }
            />
          </div>

          {existingInstallations.length > 0 ? (
            <div className="rounded-md border border-blue-200 bg-blue-50 p-4">
              <p className="flex items-center gap-2 text-sm font-medium text-blue-800">
                <Plug className="size-4" />
                Existing Installations ({existingInstallations.length})
              </p>
              <div className="mt-2 space-y-1">
                {existingInstallations.map((installation) => (
                  <div key={installation.id} className="flex items-center gap-2 text-sm">
                    <span>{installation.name}</span>
                    {server.auth_type === "oauth" ? <Badge variant="outline">OAuth</Badge> : null}
                    <Badge variant={installation.status === "active" ? "default" : "secondary"}>
                      {installation.status === "active" ? "Active" : "Installed"}
                    </Badge>
                  </div>
                ))}
              </div>
              <p className="mt-2 text-sm text-blue-700">
                You can install the same server multiple times with different names and
                configurations.
              </p>
            </div>
          ) : null}

          <div className="flex items-center gap-3">
            <Button
              disabled={submitting || !form.profile_id || !form.name}
              onClick={() => void handleSubmit()}
            >
              {submitting ? (
                <Loader2 className="animate-spin" />
              ) : server.auth_type === "oauth" ? (
                <KeyRound />
              ) : (
                <Plug />
              )}
              {server.auth_type === "oauth" ? "Install & Authenticate" : "Install Server"}
            </Button>
            <Button variant="outline" onClick={() => navigate("/mcp-servers/view")}>
              Cancel
            </Button>
          </div>
        </CardContent>
      </Card>
    </PageContainer>
  );
}
