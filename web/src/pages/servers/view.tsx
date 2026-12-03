import { useCallback, useEffect, useMemo, useState } from "react";
import { useNavigate } from "react-router-dom";
import { CheckCircle2, Loader2, Pencil, Plug, Plus, RefreshCw, Search, X } from "lucide-react";
import { api } from "@/lib/api";
import { formatDate, parseError, slugify } from "@/lib/utils";
import { PageContainer, PageHeader } from "@/components/common/page-header";
import { Button } from "@/components/ui/button";
import { Badge } from "@/components/ui/badge";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import type { McpServer, Profile } from "@/lib/types";
import { ServerLogo, serverLogoUrl } from "@/components/servers/server-logo";

function serverDescription(server: McpServer): string | null {
  const proposed = server.proposed_config?.description;
  const value = server.description || (typeof proposed === "string" ? proposed : "");
  return value.trim() ? value : null;
}

export default function ServersViewPage() {
  const navigate = useNavigate();
  const [servers, setServers] = useState<McpServer[]>([]);
  const [profiles, setProfiles] = useState<Profile[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [query, setQuery] = useState("");
  const [banner, setBanner] = useState(() => {
    if (typeof window === "undefined") return "";
    const params = new URLSearchParams(window.location.search);
    if (params.get("install_success") !== "true") return "";
    const server = params.get("server");
    return server ? `Successfully installed "${server}"!` : "Server installed successfully!";
  });

  const loadData = useCallback(async () => {
    setLoading(true);
    setError("");
    try {
      const [serverResponse, profileResponse] = await Promise.all([
        api.get<{ servers: McpServer[] }>("/api/mcp/servers", { status: "published" }),
        api.get<{ profiles: Profile[] }>("/api/profiles"),
      ]);
      setServers(serverResponse.servers ?? []);
      setProfiles(profileResponse.profiles ?? []);
    } catch (err) {
      setError(parseError(err) || "Unknown error");
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void loadData();
  }, [loadData]);

  useEffect(() => {
    if (!banner) return;
    const params = new URLSearchParams(window.location.search);
    if (params.has("install_success")) {
      window.history.replaceState({}, "", window.location.pathname);
    }
    const timer = window.setTimeout(() => setBanner(""), 5000);
    return () => window.clearTimeout(timer);
  }, [banner]);

  const defaultProfile = profiles.find((profile) => profile.name === "default");
  const filteredServers = useMemo(() => {
    const needle = query.trim().toLowerCase();
    if (!needle) return servers;
    return servers.filter(
      (server) =>
        server.name.toLowerCase().includes(needle) ||
        (server.description ?? "").toLowerCase().includes(needle),
    );
  }, [servers, query]);

  function installServer(server: McpServer) {
    const params = new URLSearchParams({
      server_id: server.id,
      ...(defaultProfile ? { profile_id: defaultProfile.id } : {}),
      name: slugify(server.name),
      status: "active",
    });
    navigate(`/mcp-servers/install?${params.toString()}`);
  }

  return (
    <PageContainer>
      <PageHeader
        title="MCP Server Registry"
        description="Browse and install published MCP servers to your profiles."
        actions={
          <>
            <Button variant="outline" onClick={() => void loadData()} disabled={loading}>
              <RefreshCw />
              Refresh
            </Button>
            <Button onClick={() => navigate("/mcp-servers/register")}>
              <Plus />
              Register Server
            </Button>
          </>
        }
      />

      {banner ? (
        <div className="flex items-center justify-between gap-3 rounded-md border border-green-200 bg-green-50 p-3">
          <div className="flex items-center gap-2 text-sm font-medium text-green-800">
            <CheckCircle2 className="size-4" />
            {banner}
          </div>
          <Button
            variant="ghost"
            size="icon"
            className="size-7"
            aria-label="Dismiss"
            onClick={() => setBanner("")}
          >
            <X className="size-4" />
          </Button>
        </div>
      ) : null}

      {loading ? (
        <div className="flex h-64 items-center justify-center">
          <Loader2 className="size-8 animate-spin" />
        </div>
      ) : error ? (
        <div className="flex flex-col items-center gap-3 py-16">
          <p className="text-destructive text-sm">{error}</p>
          <Button variant="outline" onClick={() => void loadData()}>
            Try Again
          </Button>
        </div>
      ) : (
        <>
          <div className="relative max-w-md">
            <Search className="text-muted-foreground absolute top-1/2 left-3 size-4 -translate-y-1/2" />
            <Input
              value={query}
              placeholder="Search servers..."
              aria-label="Search servers"
              className="pl-9"
              onChange={(event) => setQuery(event.target.value)}
            />
          </div>

          {servers.length === 0 ? (
            <Card>
              <CardContent className="flex flex-col items-center gap-4 py-12 text-center">
                <Plug className="text-muted-foreground h-12 w-12" />
                <div className="space-y-1">
                  <h3 className="font-semibold">No published servers</h3>
                  <p className="text-muted-foreground text-sm">
                    There are no published MCP servers available for installation yet.
                  </p>
                </div>
                <Button onClick={() => navigate("/mcp-servers/register")}>
                  <Plus />
                  Register First Server
                </Button>
              </CardContent>
            </Card>
          ) : filteredServers.length === 0 ? (
            <Card>
              <CardContent className="text-muted-foreground py-12 text-center text-sm">
                No servers match your search.
              </CardContent>
            </Card>
          ) : (
            <div className="grid gap-4 md:grid-cols-2 lg:grid-cols-3">
              {filteredServers.map((server) => {
                const description = serverDescription(server);
                return (
                  <Card key={server.id} className="h-fit">
                    <CardHeader>
                      <div className="flex min-w-0 items-start gap-3">
                        <ServerLogo
                          src={serverLogoUrl(server)}
                          name={server.name}
                          className="h-12 w-12 rounded-md"
                        />
                        <div className="min-w-0 flex-1">
                          <CardTitle className="truncate">{server.name}</CardTitle>
                          {description ? (
                            <CardDescription className="mt-1 line-clamp-3">
                              {description}
                            </CardDescription>
                          ) : null}
                        </div>
                      </div>
                    </CardHeader>
                    <CardContent className="space-y-3">
                      <div className="flex flex-wrap items-center gap-2">
                        <Badge variant="outline">{server.transport?.toUpperCase()}</Badge>
                        <Badge variant="outline">{server.auth_type?.toUpperCase()}</Badge>
                      </div>
                      <p className="text-muted-foreground text-xs">
                        Created: {formatDate(server.created_at)}
                      </p>
                      <div className="flex items-center gap-2">
                        <Button
                          className="flex-1"
                          disabled={profiles.length === 0}
                          onClick={() => installServer(server)}
                        >
                          <Plug />
                          Install Server
                        </Button>
                        <Button
                          variant="outline"
                          size="icon"
                          aria-label={`Edit ${server.name}`}
                          onClick={() => navigate(`/mcp-servers/register?edit=${server.id}`)}
                        >
                          <Pencil />
                        </Button>
                      </div>
                      {profiles.length === 0 ? (
                        <p className="text-muted-foreground text-center text-xs">
                          Create a profile first to install servers
                        </p>
                      ) : null}
                    </CardContent>
                  </Card>
                );
              })}
            </div>
          )}
        </>
      )}
    </PageContainer>
  );
}
