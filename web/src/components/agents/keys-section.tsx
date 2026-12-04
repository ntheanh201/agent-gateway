import { useState } from "react";
import { Check, Copy, KeyRound } from "lucide-react";
import { ConfirmButton } from "@/components/common/confirm-dialog";
import { ErrorAlert } from "@/components/common/page-header";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { agentError, agentPath, isKeyActive } from "@/components/agents/agent-api";
import { api } from "@/lib/api";
import { copyToClipboard, formatDateTime, slugify } from "@/lib/utils";
import type { Agent, CreatedAgentKey } from "@/lib/types";

const MAX_ACTIVE_KEYS = 2;

export function claudeCommand(agent: Pick<Agent, "name" | "profile">, key: string): string {
  const name = slugify(agent.name) || "mcp-relay";
  return `claude mcp add --transport http ${name} ${window.location.origin}/api/mcp/${agent.profile?.id ?? ""} --header "Authorization: Bearer ${key}"`;
}

/** Copyable one-line value with a copy button; used for one-time keys. */
export function CopyBox({ label, value }: { label: string; value: string }) {
  const [status, setStatus] = useState<"idle" | "copied" | "failed">("idle");
  return (
    <div className="space-y-1">
      <div className="text-xs font-medium uppercase">{label}</div>
      <div className="flex items-start gap-2">
        <code
          aria-label={label}
          className="bg-muted text-foreground min-w-0 flex-1 rounded p-2 text-xs break-all select-all"
        >
          {value}
        </code>
        <Button
          variant="outline"
          size="sm"
          aria-label={`Copy ${label.toLowerCase()}`}
          onClick={() =>
            copyToClipboard(value).then(
              () => setStatus("copied"),
              () => setStatus("failed"),
            )
          }
        >
          {status === "copied" ? <Check /> : <Copy />}
        </Button>
      </div>
      {status === "failed" ? (
        <p className="text-destructive text-xs">Copy failed. Select the text and copy it.</p>
      ) : null}
    </div>
  );
}

export function KeysSection({
  agent,
  isOwner,
  canManage,
  onChanged,
}: {
  agent: Agent;
  /** Only the owner may create keys; owners and admins may revoke them. */
  isOwner: boolean;
  canManage: boolean;
  onChanged: () => void | Promise<void>;
}) {
  // The full key lives only in this state; it is gone after "Done" or navigation.
  const [created, setCreated] = useState<CreatedAgentKey | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const keys = agent.keys ?? [];
  const atLimit = keys.filter(isKeyActive).length >= MAX_ACTIVE_KEYS;
  const revoked = agent.status === "revoked";

  async function create() {
    setBusy(true);
    setError("");
    try {
      setCreated(await api.post<CreatedAgentKey>(`${agentPath(agent.id)}/keys`));
      await onChanged();
    } catch (err) {
      setError(agentError(err));
    } finally {
      setBusy(false);
    }
  }

  async function revoke(keyId: string) {
    setError("");
    try {
      await api.del(`${agentPath(agent.id)}/keys/${encodeURIComponent(keyId)}`);
      if (created?.id === keyId) setCreated(null);
      await onChanged();
    } catch (err) {
      setError(agentError(err));
    }
  }

  return (
    <Card>
      <CardHeader>
        <CardTitle>Keys</CardTitle>
        <CardDescription>
          The agent authenticates with one of these. Two can be active at once, so you can rotate
          without downtime.
        </CardDescription>
      </CardHeader>
      <CardContent className="space-y-4">
        {error ? <ErrorAlert message={error} /> : null}

        {created ? (
          <div className="space-y-3 rounded-md border border-amber-400 bg-amber-50 p-4 dark:bg-amber-950/40">
            <p className="text-sm font-medium">Copy this key now. It will not be shown again.</p>
            <CopyBox label="Agent key" value={created.key} />
            <CopyBox label="Claude Code command" value={claudeCommand(agent, created.key)} />
            {agent.status !== "active" ? (
              <p className="text-sm">
                The agent is {agent.status}: this key is refused until the agent is active.
              </p>
            ) : null}
            <Button size="sm" onClick={() => setCreated(null)}>
              Done, I saved it
            </Button>
          </div>
        ) : null}

        {keys.length === 0 ? (
          <p className="text-muted-foreground text-sm">No keys yet.</p>
        ) : (
          <ul className="divide-y rounded-md border">
            {keys.map((key) => (
              <li key={key.id} className="flex flex-wrap items-center gap-3 px-3 py-2 text-sm">
                <code className="text-xs">{key.prefix}…</code>
                <Badge variant={isKeyActive(key) ? "secondary" : "outline"}>
                  {key.revoked_at ? "Revoked" : isKeyActive(key) ? "Active" : "Expired"}
                </Badge>
                <span className="text-muted-foreground text-xs">
                  Created {formatDateTime(key.created_at)}
                  {key.expires_at ? ` · expires ${formatDateTime(key.expires_at)}` : ""}
                </span>
                {canManage && !key.revoked_at ? (
                  <span className="ml-auto">
                    <ConfirmButton
                      title={`Revoke key ${key.prefix}…?`}
                      description="Anything using this key stops working immediately. This cannot be undone."
                      confirmLabel="Revoke key"
                      onConfirm={() => revoke(key.id)}
                    >
                      Revoke
                    </ConfirmButton>
                  </span>
                ) : null}
              </li>
            ))}
          </ul>
        )}

        {isOwner && !revoked ? (
          <div className="flex flex-wrap items-center gap-3">
            <Button onClick={() => void create()} disabled={busy || atLimit}>
              <KeyRound />
              {busy ? "Creating…" : "Create key"}
            </Button>
            {atLimit ? (
              <span className="text-muted-foreground text-sm">
                Two keys are active. Revoke one to create another.
              </span>
            ) : null}
          </div>
        ) : null}
      </CardContent>
    </Card>
  );
}
