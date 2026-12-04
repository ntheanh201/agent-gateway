import { useEffect, useState } from "react";
import { Link } from "react-router-dom";
import { ConfirmButton } from "@/components/common/confirm-dialog";
import { ErrorAlert } from "@/components/common/page-header";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Select } from "@/components/ui/select";
import { agentError, agentPath } from "@/components/agents/agent-api";
import { api } from "@/lib/api";
import type { Agent } from "@/lib/types";

interface AuthorizedClient {
  clientId: string;
  name?: string;
}

export function OAuthSection({
  agent,
  isOwner,
  canManage,
  onChanged,
}: {
  agent: Agent;
  /** Only the owner can bind: the list holds the signed-in user's own authorizations. */
  isOwner: boolean;
  canManage: boolean;
  onChanged: () => void | Promise<void>;
}) {
  const [clients, setClients] = useState<AuthorizedClient[]>([]);
  const [choice, setChoice] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const bound = agent.oauth_client_ids ?? [];
  const canBind = isOwner && agent.status !== "revoked";

  useEffect(() => {
    if (!isOwner) return;
    let cancelled = false;
    api
      .get<{ clients?: AuthorizedClient[] }>("/api/oauth/clients")
      .then((data) => {
        if (cancelled) return;
        // One row per authorized resource; keep one per client.
        const unique = new Map((data.clients ?? []).map((c) => [c.clientId, c]));
        setClients([...unique.values()]);
      })
      .catch((err) => !cancelled && setError(agentError(err)));
    return () => {
      cancelled = true;
    };
  }, [isOwner]);

  const available = clients.filter((client) => !bound.includes(client.clientId));

  async function bind() {
    setBusy(true);
    setError("");
    try {
      await api.post(`${agentPath(agent.id)}/oauth-clients`, { client_id: choice });
      setChoice("");
      await onChanged();
    } catch (err) {
      setError(agentError(err));
    } finally {
      setBusy(false);
    }
  }

  async function unbind(clientId: string) {
    setError("");
    try {
      await api.del(`${agentPath(agent.id)}/oauth-clients/${encodeURIComponent(clientId)}`);
      await onChanged();
    } catch (err) {
      setError(agentError(err));
    }
  }

  return (
    <Card>
      <CardHeader>
        <CardTitle>OAuth clients</CardTitle>
        <CardDescription>
          Tokens of a bound client, such as Claude Code signed in with OAuth, act as this agent.
        </CardDescription>
      </CardHeader>
      <CardContent className="space-y-4">
        {error ? <ErrorAlert message={error} /> : null}
        {bound.length === 0 ? (
          <p className="text-muted-foreground text-sm">No OAuth client is bound.</p>
        ) : (
          <ul className="divide-y rounded-md border">
            {bound.map((clientId) => (
              <li key={clientId} className="flex flex-wrap items-center gap-3 px-3 py-2 text-sm">
                <span className="font-medium">
                  {clients.find((c) => c.clientId === clientId)?.name ?? "OAuth client"}
                </span>
                <code className="text-muted-foreground text-xs break-all">{clientId}</code>
                {canManage ? (
                  <span className="ml-auto">
                    <ConfirmButton
                      title="Unbind this OAuth client?"
                      description="Its tokens stop acting as this agent and count as an unregistered caller."
                      confirmLabel="Unbind"
                      onConfirm={() => unbind(clientId)}
                    >
                      Unbind
                    </ConfirmButton>
                  </span>
                ) : null}
              </li>
            ))}
          </ul>
        )}
        {canBind ? (
          available.length > 0 ? (
            <div className="flex flex-wrap items-center gap-2">
              <div className="min-w-64 flex-1">
                <Select
                  aria-label="Authorized OAuth client"
                  value={choice}
                  onChange={(e) => setChoice(e.target.value)}
                >
                  <option value="">Choose an authorized client</option>
                  {available.map((client) => (
                    <option key={client.clientId} value={client.clientId}>
                      {client.name || "Unnamed Application"} ({client.clientId.slice(0, 12)})
                    </option>
                  ))}
                </Select>
              </div>
              <Button disabled={!choice || busy} onClick={() => void bind()}>
                {busy ? "Binding…" : "Bind client"}
              </Button>
            </div>
          ) : (
            <p className="text-muted-foreground text-sm">
              No other authorized client to bind. Connect one first, then find it under{" "}
              <Link to="/client-apps/manage" className="underline underline-offset-4">
                Client Apps
              </Link>
              .
            </p>
          )
        ) : !isOwner ? (
          <p className="text-muted-foreground text-sm">
            Only the owner can bind a client they have authorized.
          </p>
        ) : null}
      </CardContent>
    </Card>
  );
}
