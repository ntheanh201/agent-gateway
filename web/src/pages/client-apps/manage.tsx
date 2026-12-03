import { useCallback, useEffect, useState } from "react";
import { ExternalLink, Globe, Loader2, RefreshCw, Trash2 } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { ConfirmDialog } from "@/components/common/confirm-dialog";
import { PageContainer } from "@/components/common/page-header";
import { CodeBlock } from "@/components/tasks/ui";
import { api } from "@/lib/api";
import { cn } from "@/lib/utils";

interface AuthorizedClient {
  id: string;
  clientId: string;
  name?: string;
  clientUri?: string;
  logoUri?: string;
  authorizedAt?: string;
  lastUsed?: string | null;
  resourceUri?: string;
  scope?: string;
  hasActiveToken?: boolean | null;
  tokenExpiresAt?: string | null;
}

interface AgentStep {
  title: string;
  body?: string;
  code?: string;
  codeLabel?: string;
  link?: { label: string; href: string };
}

interface AgentInstall {
  key: string;
  name: string;
  steps: (context: { mcpUrl: string; profileName: string; encodedConfig: string }) => AgentStep[];
}

const AGENTS: AgentInstall[] = [
  {
    key: "claude",
    name: "Claude Code",
    steps: ({ mcpUrl, profileName }) => [
      {
        title: "1. Add MCP Server",
        body: "In a terminal where claude isn't running, add the MCP server:",
        code: `claude mcp add -t http ${profileName} ${mcpUrl} -s user`,
      },
      {
        title: "2. Restart Claude",
        body: "Restart Claude to load the new MCP server configuration:",
        code: "claude",
      },
      {
        title: "3. Verify Installation",
        body: "Verify the MCP server is installed by running one of these commands:",
        code: "claude mcp list",
      },
      {
        title: "4. Authenticate with MCP Relay",
        body: "Once the server is added, you'll need to authenticate with MCP Relay. In your Claude session, use /mcp, then follow the authentication prompts to connect to your MCP Relay account.",
      },
    ],
  },
  {
    key: "cursor",
    name: "Cursor",
    steps: ({ mcpUrl, profileName, encodedConfig }) => [
      {
        title: "1. One-Click Install (Recommended)",
        body: "Click the button below to automatically install the MCP server in Cursor.",
        link: {
          label: "Install MCP Server in Cursor",
          href: `cursor://anysphere.cursor-deeplink/mcp/install?name=${encodeURIComponent(profileName)}&config=${encodedConfig}`,
        },
      },
      {
        title: "2. Manual Configuration",
        body: "Alternatively, add the server configuration to your Cursor MCP settings:",
        code: JSON.stringify({ mcpServers: { [profileName]: { url: mcpUrl } } }, null, 2),
      },
      {
        title: "3. Verify Tools",
        body: "Ensure the toggle is enabled and see the tools listed.",
      },
    ],
  },
  {
    key: "vscode",
    name: "VS Code",
    steps: ({ mcpUrl }) => [
      {
        title: "1. Open Command Palette",
        body: "Open the command palette in VS Code: Mac: Shift + Cmd + P · Windows: Ctrl + Shift + P · Linux: Ctrl + Shift + P",
      },
      {
        title: "2. Add MCP Server",
        body: 'Start typing "MCP: Add Server" and select this option from the list.',
      },
      {
        title: "3. Select HTTP Transport",
        body: 'When prompted to select a transport type, choose "HTTP" from the list.',
      },
      {
        title: "4. Enter Server URL",
        body: "Enter the MCP Server URL when prompted:",
        code: mcpUrl,
      },
      {
        title: "5. Verify Connection",
        body: "The MCP server should now be connected and available in VS Code.",
      },
    ],
  },
  {
    key: "cline",
    name: "Cline",
    steps: ({ mcpUrl, profileName }) => [
      {
        title: "1. Open Configuration File",
        body: "Open your cline_mcp_settings.json configuration file.",
      },
      {
        title: "2. Add MCP Server Configuration",
        body: "Add the following configuration to your settings file:",
        code: JSON.stringify({ mcpServers: { [profileName]: { url: mcpUrl } } }, null, 2),
      },
      {
        title: "3. Save and Restart",
        body: "Save the configuration file and restart Cline to connect to the new MCP server.",
      },
    ],
  },
  {
    key: "windsurf",
    name: "Windsurf",
    steps: ({ mcpUrl, profileName }) => [
      {
        title: "1. Open Configuration File",
        body: "Open the MCP configuration file:",
        code: "~/.codeium/windsurf/mcp_config.json",
      },
      {
        title: "2. Add MCP Server Configuration",
        body: "Add the following configuration to your settings file:",
        code: JSON.stringify({ mcpServers: { [profileName]: { serverUrl: mcpUrl } } }, null, 2),
      },
      {
        title: "3. Save and Restart",
        body: "Save the configuration file and restart Windsurf to connect to the new MCP server.",
      },
      {
        title: "Enterprise Users",
        body: "Note: Windsurf Enterprise users may need to work with their Admin to have new MCP servers approved before they can be used.",
      },
    ],
  },
  {
    key: "goose",
    name: "Goose",
    steps: ({ mcpUrl, profileName }) => [
      { title: "1. Open Settings", body: "Click Goose → Settings from the menu." },
      { title: "2. Add New Extension", body: "Find the + Add New Extension button and click it." },
      {
        title: "3. Enter Extension Information",
        body: "Fill in the following details:",
        code: `Name = ${profileName}
Type = STDIO
Description = "MCP server for ${profileName}"
Command = npx mcp-remote ${mcpUrl}
Timeout = 300`,
      },
      {
        title: "4. Save and Enable",
        body: "Click Save Changes, then verify that the extension toggle is enabled.",
      },
    ],
  },
  {
    key: "openai",
    name: "Codex",
    steps: ({ mcpUrl, profileName }) => [
      {
        title: "1. Locate Configuration File",
        body: "Open or create the Codex configuration file:",
        code: "~/.codex/config.toml",
      },
      {
        title: "2. Add MCP Server Configuration",
        body: "Add the following to your config.toml file (note: use mcp_servers not mcpServers):",
        code: `[mcp_servers.${profileName}]
command = "npx"
args = ["mcp-remote", "${mcpUrl}"]`,
      },
      {
        title: "3. Restart Codex",
        body: "Restart the Codex CLI to load the new MCP server configuration.",
      },
      {
        title: "4. Verify Configuration",
        body: "The MCP server should now be available in your Codex sessions.",
      },
    ],
  },
  {
    key: "amp",
    name: "Amp",
    steps: ({ mcpUrl, profileName }) => [
      {
        title: "1. Locate Configuration File",
        body: "Find your Amp configuration file based on your operating system:",
        code: `Windows: %APPDATA%\\amp\\settings.json
macOS: ~/.config/amp/settings.json
Linux: ~/.config/amp/settings.json`,
      },
      {
        title: "2. Add MCP Server Configuration",
        body: "Add the following to your settings.json file:",
        code: JSON.stringify({ "amp.mcpServers": { [profileName]: { url: mcpUrl } } }, null, 2),
      },
      {
        title: "3. Alternative - VS Code Extension",
        body: "If using the VS Code extension, add the same configuration to .vscode/settings.json.",
      },
      {
        title: "4. Restart Amp",
        body: "Restart Amp to load the new MCP server configuration.",
      },
    ],
  },
  {
    key: "opencode",
    name: "opencode",
    steps: ({ mcpUrl, profileName }) => [
      {
        title: "1. Open opencode Configuration",
        body: "Open your opencode config file at:",
        code: "~/.config/opencode/opencode.json",
      },
      {
        title: "2. Add MCP Server Configuration",
        body: "Add the following configuration to your opencode.json file:",
        code: JSON.stringify(
          {
            $schema: "https://opencode.ai/config.json",
            mcp: {
              [profileName]: { type: "remote", url: mcpUrl, enabled: true },
            },
          },
          null,
          2,
        ),
      },
      {
        title: "3. Restart OpenCode",
        body: "Restart OpenCode to load the new MCP server configuration.",
      },
      {
        title: "For Latest Information",
        body: "Refer to the latest opencode MCP server documentation:",
        link: {
          label: "opencode.ai/docs/mcp-servers",
          href: "https://opencode.ai/docs/mcp-servers",
        },
      },
    ],
  },
  {
    key: "gemini",
    name: "Gemini CLI",
    steps: ({ mcpUrl, profileName }) => [
      {
        title: "1. Open Gemini Settings",
        body: "Open your Gemini settings JSON file:",
        code: "~/.gemini/settings.json",
      },
      {
        title: "2. Add MCP Server Configuration",
        body: "Add the remote MCP server configuration to your settings.json file:",
        code: JSON.stringify(
          { mcpServers: { [profileName]: { command: "npx", args: ["mcp-remote", mcpUrl] } } },
          null,
          2,
        ),
      },
      {
        title: "3. Restart Gemini CLI",
        body: "Restart Gemini CLI to load the new MCP server configuration.",
      },
    ],
  },
  {
    key: "mcp",
    name: "Generic MCP",
    steps: ({ mcpUrl, profileName }) => [
      {
        title: "1. MCP Server URL",
        body: "Use the following URL in your MCP client configuration:",
        code: mcpUrl,
      },
      {
        title: "2. Transport Type",
        body: "Configure your MCP client to use Streamable HTTP as the transport type.",
      },
      {
        title: "3. Configuration",
        body: "Add this server to your MCP client's configuration file with the name:",
        code: profileName,
      },
      {
        title: "4. Restart Client",
        body: "Restart your MCP client application to load the new server configuration.",
      },
    ],
  },
];

function formatClientDate(value?: string | null): string {
  if (!value) return "—";
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return "—";
  return date.toLocaleDateString("en-US", { year: "numeric", month: "short", day: "numeric" });
}

export default function ClientAppsManagePage() {
  const [clients, setClients] = useState<AuthorizedClient[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [revoking, setRevoking] = useState<Set<string>>(new Set());
  const [revokeTarget, setRevokeTarget] = useState<AuthorizedClient | null>(null);
  const [selectedAgent, setSelectedAgent] = useState<AgentInstall | null>(null);
  const [profileName, setProfileName] = useState("default");
  const [mcpUrl, setMcpUrl] = useState(
    () => `${window.location.origin}/api/profiles/<profile-id>/mcp`,
  );

  const fetchClients = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      const response = await api.get<{ clients: AuthorizedClient[] }>("/api/oauth/clients");
      setClients(response.clients ?? []);
    } catch (caught) {
      console.error("Failed to fetch OAuth clients:", caught);
      setError(caught instanceof Error ? caught.message : "Failed to load authorized clients");
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void fetchClients();
  }, [fetchClients]);

  const handleRevoke = async () => {
    if (!revokeTarget) return;
    const clientId = revokeTarget.clientId;
    setRevoking((previous) => new Set(previous).add(clientId));
    try {
      await api.del(`/api/oauth/clients/revoke?clientId=${encodeURIComponent(clientId)}`);
      setClients((previous) => previous.filter((client) => client.clientId !== clientId));
      setRevokeTarget(null);
    } catch (caught) {
      setError(caught instanceof Error ? caught.message : "Failed to revoke client authorization");
    } finally {
      setRevoking((previous) => {
        const next = new Set(previous);
        next.delete(clientId);
        return next;
      });
    }
  };

  const encodedConfig = (() => {
    try {
      return btoa(JSON.stringify({ url: mcpUrl }));
    } catch {
      return "";
    }
  })();

  return (
    <PageContainer>
      <div className="flex flex-wrap items-start justify-between gap-4">
        <div className="space-y-1">
          <h2 className="text-xl font-semibold">Authorizations</h2>
          <p className="text-muted-foreground text-sm">
            Manage applications authorized to access your MCP Relay account and connect MCP clients.
          </p>
        </div>
        <Button variant="outline" disabled={loading} onClick={() => void fetchClients()}>
          {loading ? <Loader2 className="size-4 animate-spin" /> : <RefreshCw className="size-4" />}
          Refresh
        </Button>
      </div>

      {error ? (
        <div className="border-destructive/20 bg-destructive/10 text-destructive rounded-md border p-4 text-sm">
          {error}
        </div>
      ) : null}

      {loading ? (
        <div className="text-muted-foreground flex items-center justify-center gap-2 py-10 text-sm">
          <Loader2 className="size-5 animate-spin" />
          Loading authorized applications...
        </div>
      ) : (
        <div className="grid grid-cols-1 gap-4">
          {clients.length === 0 ? (
            <p className="text-muted-foreground py-8 text-center text-sm">
              No authorizations found
            </p>
          ) : (
            clients.map((client) => {
              const isRevoking = revoking.has(client.clientId);
              return (
                <div
                  key={`${client.id}-${client.resourceUri ?? client.clientId}`}
                  className="hover:bg-muted/30 flex items-start justify-between gap-4 rounded-md border p-4 transition-colors"
                >
                  <div className="min-w-0 space-y-1 text-sm">
                    <h3 className="font-semibold">{client.name || "Unnamed Application"}</h3>
                    <p className="text-muted-foreground text-xs">Client ID: {client.clientId}</p>
                    {client.clientUri ? (
                      <a
                        href={client.clientUri}
                        target="_blank"
                        rel="noopener noreferrer"
                        className="text-primary flex items-center gap-1 text-xs hover:underline"
                      >
                        <Globe className="size-3.5" />
                        {client.clientUri}
                      </a>
                    ) : null}
                    <p className="text-muted-foreground text-xs">
                      Authorized: {formatClientDate(client.authorizedAt)}
                    </p>
                    {client.lastUsed ? (
                      <p className="text-muted-foreground text-xs">
                        Last used: {formatClientDate(client.lastUsed)}
                      </p>
                    ) : null}
                    {client.scope ? (
                      <p className="text-muted-foreground text-xs">Scope: {client.scope}</p>
                    ) : null}
                    {client.hasActiveToken ? <Badge variant="secondary">Active token</Badge> : null}
                  </div>

                  <div className="flex shrink-0 items-center gap-2">
                    <Button
                      variant="ghost"
                      size="sm"
                      aria-label="Revoke authorization"
                      disabled={isRevoking}
                      onClick={() => setRevokeTarget(client)}
                    >
                      {isRevoking ? (
                        <Loader2 className="size-4 animate-spin" />
                      ) : (
                        <Trash2 className="text-destructive size-4" />
                      )}
                      {isRevoking ? "Revoking..." : "Revoke"}
                    </Button>
                  </div>
                </div>
              );
            })
          )}
        </div>
      )}

      <Card>
        <CardHeader>
          <CardTitle>Client Applications</CardTitle>
          <CardDescription>
            Connect MCP client applications to your MCP Relay profile using the endpoint and
            configuration snippets below.
          </CardDescription>
        </CardHeader>
        <CardContent className="space-y-6">
          <div className="grid gap-4 md:grid-cols-2">
            <div className="space-y-2">
              <Label htmlFor="client-profile-name">Profile Name</Label>
              <Input
                id="client-profile-name"
                value={profileName}
                placeholder="default"
                onChange={(event) => setProfileName(event.target.value)}
              />
            </div>
            <div className="space-y-2">
              <Label htmlFor="client-mcp-url">MCP Endpoint URL</Label>
              <Input
                id="client-mcp-url"
                value={mcpUrl}
                placeholder="https://example.com/api/profiles/<profile-id>/mcp"
                onChange={(event) => setMcpUrl(event.target.value)}
              />
            </div>
          </div>

          <div className="space-y-2">
            <p className="text-sm font-medium">
              Pick your agent / AI app to learn how to add this profile:
            </p>
            <div className="grid grid-cols-4 gap-4 sm:grid-cols-6 md:grid-cols-8 lg:grid-cols-11">
              {AGENTS.map((agent) => (
                <button
                  key={agent.key}
                  type="button"
                  title={agent.name}
                  aria-label={agent.name}
                  className={cn(
                    "bg-background flex aspect-square items-center justify-center rounded-md border p-2 transition-shadow hover:shadow-md",
                  )}
                  onClick={() => setSelectedAgent(agent)}
                >
                  <img src={`/agents/${agent.key}.svg`} alt="" className="h-8 w-8 object-contain" />
                </button>
              ))}
            </div>
          </div>
        </CardContent>
      </Card>

      <ConfirmDialog
        open={revokeTarget !== null}
        onOpenChange={(open) => {
          if (!open) setRevokeTarget(null);
        }}
        title="Revoke Authorization"
        description="Are you sure you want to revoke this authorization?"
        confirmLabel="Revoke"
        destructive
        onConfirm={handleRevoke}
      />

      <Dialog
        open={selectedAgent !== null}
        onOpenChange={(open) => !open && setSelectedAgent(null)}
      >
        <DialogContent className="max-h-[80vh] max-w-2xl overflow-y-auto">
          {selectedAgent ? (
            <>
              <DialogHeader>
                <DialogTitle className="flex items-center gap-2">
                  <img src={`/agents/${selectedAgent.key}.svg`} alt="" className="size-6" />
                  Install MCP Server in {selectedAgent.name}
                </DialogTitle>
                <DialogDescription>
                  Follow these steps to add this profile as an MCP server in {selectedAgent.name}
                </DialogDescription>
              </DialogHeader>

              <div className="space-y-4">
                {selectedAgent
                  .steps({ mcpUrl, profileName: profileName || "default", encodedConfig })
                  .map((step) => (
                    <div key={step.title} className="bg-muted/40 space-y-2 rounded-md border p-4">
                      <h4 className="text-sm font-semibold">{step.title}</h4>
                      {step.body ? (
                        <p className="text-muted-foreground text-sm whitespace-pre-wrap">
                          {step.body}
                        </p>
                      ) : null}
                      {step.code ? <CodeBlock code={step.code} label={step.codeLabel} /> : null}
                      {step.link ? (
                        <a
                          href={step.link.href}
                          target="_blank"
                          rel="noopener noreferrer"
                          className="text-primary inline-flex items-center gap-1 text-sm hover:underline"
                        >
                          <ExternalLink className="size-3.5" />
                          {step.link.label}
                        </a>
                      ) : null}
                    </div>
                  ))}
              </div>

              <DialogFooter>
                <Button variant="outline" onClick={() => setSelectedAgent(null)}>
                  Close
                </Button>
              </DialogFooter>
            </>
          ) : null}
        </DialogContent>
      </Dialog>
    </PageContainer>
  );
}
