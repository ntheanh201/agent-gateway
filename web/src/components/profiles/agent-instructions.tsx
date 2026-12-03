import type { ReactNode } from "react";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Button } from "@/components/ui/button";

export interface AgentInstructionContext {
  mcpUrl: string;
  profileName: string;
  encodedConfig: string;
}

export interface AgentDefinition {
  key: string;
  name: string;
  content: (context: AgentInstructionContext) => ReactNode;
}

function Step({ title, children }: { title: string; children: ReactNode }) {
  return (
    <div className="modal-step">
      <h4>{title}</h4>
      {children}
    </div>
  );
}

function Code({ children }: { children: ReactNode }) {
  return <pre className="modal-code">{children}</pre>;
}

export const AGENTS: AgentDefinition[] = [
  {
    key: "claude",
    name: "Claude Code",
    content: ({ mcpUrl, profileName }) => (
      <>
        <Step title="1. Add MCP Server">
          <p>
            In a terminal where <code>claude</code> isn&apos;t running, add the MCP server:
          </p>
          <Code>{`claude mcp add -t http ${profileName} ${mcpUrl} -s user`}</Code>
        </Step>
        <Step title="2. Restart Claude">
          <p>Restart Claude to load the new MCP server configuration:</p>
          <Code>claude</Code>
        </Step>
        <Step title="3. Verify Installation">
          <p>Verify the MCP server is installed by running one of these commands:</p>
          <Code>claude mcp list</Code>
          <p>Or from within a running Claude session:</p>
          <Code>/mcp</Code>
        </Step>
        <Step title="4. Authenticate with MCP Relay">
          <p>
            Once the server is added, you&apos;ll need to authenticate with MCP Relay. In your
            Claude session, use:
          </p>
          <Code>/mcp</Code>
          <p>Then follow the authentication prompts to connect to your MCP Relay account.</p>
        </Step>
      </>
    ),
  },
  {
    key: "openai",
    name: "Codex",
    content: ({ mcpUrl, profileName }) => (
      <>
        <Step title="1. Locate Configuration File">
          <p>Open or create the Codex configuration file:</p>
          <Code>~/.codex/config.toml</Code>
        </Step>
        <Step title="2. Add MCP Server Configuration">
          <p>
            Add the following to your config.toml file (note: use <code>mcp_servers</code> not{" "}
            <code>mcpServers</code>):
          </p>
          <Code>{`[mcp_servers.${profileName}]
command = "npx"
args = ["mcp-remote", "${mcpUrl}"]`}</Code>
        </Step>
        <Step title="3. Restart Codex">
          <p>Restart the Codex CLI to load the new MCP server configuration.</p>
        </Step>
        <Step title="4. Verify Configuration">
          <p>The MCP server should now be available in your Codex sessions.</p>
        </Step>
      </>
    ),
  },
  {
    key: "cursor",
    name: "Cursor",
    content: ({ mcpUrl, profileName, encodedConfig }) => (
      <>
        <Step title="Option 1: One-Click Install (Recommended)">
          <p>Click the button below to automatically install the MCP server in Cursor:</p>
          <p>
            <a
              href={`cursor://anysphere.cursor-deeplink/mcp/install?name=${encodeURIComponent(profileName)}&config=${encodedConfig}`}
            >
              <img
                src="https://cursor.com/deeplink/mcp-install-dark.png"
                alt="Install MCP Server in Cursor"
              />
            </a>
          </p>
          <p>This will open Cursor and automatically configure the MCP server.</p>
        </Step>
        <Step title="Option 2: Manual Configuration">
          <p>Alternatively, you can manually configure the MCP server:</p>
        </Step>
        <Step title="1. Open Cursor Settings">
          <p>In Cursor, go to Settings → Cursor Settings → Tools &amp; Integrations.</p>
        </Step>
        <Step title="2. Add New MCP Server">
          <p>Add the server configuration to your Cursor MCP settings:</p>
          <Code>{`{
  "mcpServers": {
      "${profileName}": {
          "url": "${mcpUrl}"
      }
  }
}`}</Code>
        </Step>
        <Step title="3. Verify Tools">
          <p>Ensure the toggle is enabled and see the tools listed.</p>
        </Step>
      </>
    ),
  },
  {
    key: "vscode",
    name: "VS Code",
    content: ({ mcpUrl }) => (
      <>
        <Step title="1. Open Command Palette">
          <p>Open the command palette in VS Code:</p>
          <Code>{`Mac: Shift + Cmd + P
Windows: Ctrl + Shift + P
Linux: Ctrl + Shift + P`}</Code>
        </Step>
        <Step title="2. Add MCP Server">
          <p>Start typing &quot;MCP: Add Server&quot; and select this option from the list.</p>
        </Step>
        <Step title="3. Select HTTP Transport">
          <p>When prompted to select a transport type, choose &quot;HTTP&quot; from the list.</p>
        </Step>
        <Step title="4. Enter Server URL">
          <p>Enter the MCP Server URL when prompted:</p>
          <Code>{mcpUrl}</Code>
        </Step>
        <Step title="5. Verify Connection">
          <p>The MCP server should now be connected and available in VS Code.</p>
        </Step>
      </>
    ),
  },
  {
    key: "cline",
    name: "Cline",
    content: ({ mcpUrl, profileName }) => (
      <>
        <Step title="1. Open Configuration File">
          <p>
            Open your <code>cline_mcp_settings.json</code> configuration file.
          </p>
        </Step>
        <Step title="2. Add MCP Server Configuration">
          <p>Add the following configuration to your settings file:</p>
          <Code>{`{
  "mcpServers": {
    "${profileName}": {
      "url": "${mcpUrl}"
    }
  }
}`}</Code>
        </Step>
        <Step title="3. Save and Restart">
          <p>Save the configuration file and restart Cline to connect to the new MCP server.</p>
        </Step>
      </>
    ),
  },
  {
    key: "windsurf",
    name: "Windsurf",
    content: ({ mcpUrl, profileName }) => (
      <>
        <Step title="1. Open Configuration File">
          <p>Open the MCP configuration file:</p>
          <Code>~/.codeium/windsurf/mcp_config.json</Code>
        </Step>
        <Step title="2. Add MCP Server Configuration">
          <p>Add the following configuration to your settings file:</p>
          <Code>{`{
  "mcpServers": {
    "${profileName}": {
      "serverUrl": "${mcpUrl}"
    }
  }
}`}</Code>
        </Step>
        <Step title="3. Save and Restart">
          <p>Save the configuration file and restart Windsurf to connect to the new MCP server.</p>
        </Step>
        <Step title="Enterprise Users">
          <p>
            <strong>Note:</strong> Windsurf Enterprise users may need to work with their Admin to
            have new MCP servers approved before they can be used.
          </p>
        </Step>
      </>
    ),
  },
  {
    key: "goose",
    name: "Goose",
    content: ({ mcpUrl, profileName }) => (
      <>
        <Step title="1. Open Settings">
          <p>
            Click <strong>Goose → Settings</strong> from the menu.
          </p>
        </Step>
        <Step title="2. Add New Extension">
          <p>
            Find the <strong>+ Add New Extension</strong> button and click it.
          </p>
        </Step>
        <Step title="3. Enter Extension Information">
          <p>Fill in the following details:</p>
          <Code>{`Name = ${profileName}
Type = STDIO
Description = "MCP server for ${profileName}"
Command = npx mcp-remote ${mcpUrl}
Timeout = 300`}</Code>
        </Step>
        <Step title="4. Save and Enable">
          <p>
            Click <strong>Save Changes</strong>, then verify that the extension toggle is enabled.
          </p>
        </Step>
      </>
    ),
  },
  {
    key: "amp",
    name: "Amp",
    content: ({ mcpUrl, profileName }) => (
      <>
        <Step title="1. Locate Configuration File">
          <p>Find your Amp configuration file based on your operating system:</p>
          <Code>{`Windows: %APPDATA%\\amp\\settings.json
macOS: ~/.config/amp/settings.json
Linux: ~/.config/amp/settings.json`}</Code>
        </Step>
        <Step title="2. Add MCP Server Configuration">
          <p>Add the following to your settings.json file:</p>
          <Code>{`{
  "amp.mcpServers": {
    "${profileName}": {
      "url": "${mcpUrl}"
    }
  }
}`}</Code>
        </Step>
        <Step title="3. Alternative - VS Code Extension">
          <p>If using the VS Code extension, add to .vscode/settings.json:</p>
          <Code>{`{
  "amp.mcpServers": {
    "${profileName}": {
      "url": "${mcpUrl}"
    }
  }
}`}</Code>
        </Step>
        <Step title="4. Restart Amp">
          <p>Restart Amp to load the new MCP server configuration.</p>
        </Step>
      </>
    ),
  },
  {
    key: "opencode",
    name: "opencode",
    content: ({ mcpUrl, profileName }) => (
      <>
        <Step title="1. Open opencode Configuration">
          <p>Open your opencode config file at:</p>
          <Code>~/.config/opencode/opencode.json</Code>
        </Step>
        <Step title="2. Add MCP Server Configuration">
          <p>Add the following configuration to your opencode.json file:</p>
          <Code>{`{
  "$schema": "https://opencode.ai/config.json",
  "mcp": {
    "${profileName}": {
      "type": "remote",
      "url": "${mcpUrl}",
      "enabled": true
    }
  }
}`}</Code>
        </Step>
        <Step title="3. Restart OpenCode">
          <p>Restart OpenCode to load the new MCP server configuration.</p>
        </Step>
        <Step title="For Latest Information">
          <p>
            Refer to the latest opencode MCP server documentation:{" "}
            <a href="https://opencode.ai/docs/mcp-servers" target="_blank" rel="noreferrer">
              https://opencode.ai/docs/mcp-servers
            </a>
          </p>
        </Step>
      </>
    ),
  },
  {
    key: "gemini",
    name: "Gemini CLI",
    content: ({ mcpUrl, profileName }) => (
      <>
        <Step title="1. Open Gemini Settings">
          <p>Open your Gemini settings JSON file:</p>
          <Code>~/.gemini/settings.json</Code>
        </Step>
        <Step title="2. Add MCP Server Configuration">
          <p>Add the remote MCP server configuration to your settings.json file:</p>
          <Code>{`{
  "mcpServers": {
    "${profileName}": {
      "command": "npx",
      "args": ["mcp-remote", "${mcpUrl}"]
    }
  }
}`}</Code>
        </Step>
        <Step title="3. Restart Gemini CLI">
          <p>Restart Gemini CLI to load the new MCP server configuration.</p>
        </Step>
      </>
    ),
  },
  {
    key: "mcp",
    name: "Generic MCP",
    content: ({ mcpUrl, profileName }) => (
      <>
        <Step title="1. MCP Server URL">
          <p>Use the following URL in your MCP client configuration:</p>
          <Code>{mcpUrl}</Code>
        </Step>
        <Step title="2. Transport Type">
          <p>
            Configure your MCP client to use <strong>Streamable HTTP</strong> as the transport type.
          </p>
        </Step>
        <Step title="3. Configuration">
          <p>Add this server to your MCP client&apos;s configuration file with the name:</p>
          <Code>{profileName}</Code>
        </Step>
        <Step title="4. Restart Client">
          <p>Restart your MCP client application to load the new server configuration.</p>
        </Step>
      </>
    ),
  },
];

export function getAgent(key: string): AgentDefinition {
  return AGENTS.find((agent) => agent.key === key) ?? AGENTS[AGENTS.length - 1];
}

export function AgentInstructionsDialog({
  open,
  onOpenChange,
  agentKey,
  mcpUrl,
  profileName,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  agentKey: string | null;
  mcpUrl: string;
  profileName: string;
}) {
  const agent = getAgent(agentKey ?? "mcp");
  const encodedConfig = btoa(JSON.stringify({ url: mcpUrl }));
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="max-h-[80vh] max-w-2xl overflow-y-auto">
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2">
            <img
              src={`/agents/${agent.key}.svg`}
              alt=""
              className="size-6"
              onError={(event) => {
                event.currentTarget.src = "/agents/mcp.svg";
              }}
            />
            Install MCP Server in {agent.name}
          </DialogTitle>
          <DialogDescription>
            Follow these steps to add this profile as an MCP server in {agent.name}
          </DialogDescription>
        </DialogHeader>
        <div className="modal-instructions">
          {agent.content({ mcpUrl, profileName, encodedConfig })}
        </div>
        <DialogFooter>
          <Button variant="outline" onClick={() => onOpenChange(false)}>
            Close
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export const INSTRUCTIONS_CSS = `
.modal-instructions .modal-step {
  margin-bottom: 1rem;
  padding: 1rem;
  border-radius: 0.5rem;
  background: #f8fafc;
  border: 1px solid #e2e8f0;
}
.modal-instructions .modal-step h4 {
  font-weight: 600;
  margin-bottom: 0.5rem;
  color: #0f172a;
}
.modal-instructions .modal-step p {
  font-size: 0.875rem;
  color: #475569;
  margin-bottom: 0.5rem;
}
.modal-instructions .modal-code {
  display: block;
  padding: 0.75rem;
  border-radius: 0.375rem;
  background: #0f172a;
  color: #e2e8f0;
  font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
  font-size: 0.8125rem;
  white-space: pre-wrap;
  word-break: break-word;
  overflow-x: auto;
}
.modal-instructions .modal-code a {
  color: #60a5fa;
  text-decoration: underline;
}
`;
