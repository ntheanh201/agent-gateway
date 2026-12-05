import { useEffect, useState } from "react";
import { Check, Copy } from "lucide-react";
import { ErrorAlert, LoadingState } from "@/components/common/page-header";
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
import { MaxRiskBadge } from "@/components/agents/agent-badges";
import { grantsError } from "@/components/grants/grants-api";
import { api } from "@/lib/api";
import { copyToClipboard, formatDateTime } from "@/lib/utils";
import type { Agent, AgentAppDescriptor, AgentAudience, Grant } from "@/lib/types";

/** Grants of a users-audience agent (owner/admin view). */
export function AgentGrantsSection({ agent }: { agent: Agent }) {
  const [grants, setGrants] = useState<Grant[] | null>(null);
  const [error, setError] = useState("");

  useEffect(() => {
    let cancelled = false;
    api
      .get<{ grants?: Grant[] }>(`/api/agents/${encodeURIComponent(agent.id)}/grants`)
      .then((data) => !cancelled && setGrants(data.grants ?? []))
      .catch((err) => !cancelled && setError(grantsError(err)));
    return () => {
      cancelled = true;
    };
  }, [agent.id]);

  const live = (grants ?? []).filter((grant) => !grant.revoked_at);

  return (
    <Card>
      <CardHeader>
        <CardTitle>Grants</CardTitle>
        <CardDescription>
          {agent.audience === "users"
            ? "Users who let this agent act for them."
            : "This agent acts only for its owner; no user grants exist."}
        </CardDescription>
      </CardHeader>
      <CardContent className="space-y-3">
        {error ? <ErrorAlert message={error} /> : null}
        {!grants ? (
          !error ? (
            <LoadingState label="Loading grants…" />
          ) : null
        ) : live.length === 0 ? (
          <p className="text-muted-foreground text-sm">
            {agent.audience === "users"
              ? "No user has granted this agent yet."
              : "Owner access is implicit; nothing to show."}
          </p>
        ) : (
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>User</TableHead>
                <TableHead>Profile</TableHead>
                <TableHead>Max risk</TableHead>
                <TableHead>Tools</TableHead>
                <TableHead>Last used</TableHead>
                <TableHead>Status</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {live.map((grant) => (
                <TableRow key={grant.id} data-testid={`agent-grant-${grant.id}`}>
                  <TableCell className="text-sm">{grant.user_email || grant.user_id}</TableCell>
                  <TableCell className="text-sm">
                    {grant.profile_name || grant.profile_id}
                  </TableCell>
                  <TableCell>
                    <MaxRiskBadge risk={grant.max_risk} />
                  </TableCell>
                  <TableCell className="text-muted-foreground text-sm">
                    {grant.allowed_tools?.length ? `${grant.allowed_tools.length} selected` : "All"}
                  </TableCell>
                  <TableCell className="text-muted-foreground text-sm whitespace-nowrap">
                    {grant.last_used_at ? formatDateTime(grant.last_used_at) : "Never"}
                  </TableCell>
                  <TableCell>
                    {grant.expires_at && new Date(grant.expires_at).getTime() < Date.now() ? (
                      <Badge variant="outline">Expired</Badge>
                    ) : (
                      <Badge variant="secondary">Active</Badge>
                    )}
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        )}
        {grants && grants.some((grant) => grant.revoked_at) ? (
          <p className="text-muted-foreground text-sm">
            {grants.filter((grant) => grant.revoked_at).length} revoked grant(s) in the history.
          </p>
        ) : null}
      </CardContent>
    </Card>
  );
}

/** The agent's AAP endpoints with copy buttons (agent-app.json, mcp_url, events_url). */
export function AgentEndpointsCard({ audience }: { audience?: AgentAudience }) {
  const [doc, setDoc] = useState<AgentAppDescriptor | null>(null);
  const [error, setError] = useState("");

  useEffect(() => {
    let cancelled = false;
    api
      .get<AgentAppDescriptor>("/.well-known/agent-app.json")
      .then((data) => !cancelled && setDoc(data))
      .catch(
        (err) => !cancelled && setError(err instanceof Error ? err.message : "Failed to load"),
      );
    return () => {
      cancelled = true;
    };
  }, []);

  const origin = window.location.origin;
  // The descriptor may return absolute URLs; prefix the origin only for paths.
  const absolute = (url: string) =>
    url.startsWith("http://") || url.startsWith("https://") ? url : `${origin}${url}`;
  const mcpUrl = absolute(doc?.mcp_url ?? "/agent/v1/mcp");
  const eventsUrl = absolute(doc?.events_url ?? "/agent/v1/events/stream");
  const descriptorUrl = absolute("/.well-known/agent-app.json");
  const rows = [
    { label: "Agent app descriptor", value: descriptorUrl },
    { label: "MCP endpoint", value: mcpUrl },
    { label: "Event stream", value: eventsUrl },
  ];

  return (
    <Card>
      <CardHeader>
        <CardTitle>AAP endpoints</CardTitle>
        <CardDescription>
          {audience === "users"
            ? "Give these to the agent; users grant access on the Connected agents page."
            : "Point the agent at these URLs with its agent key."}
        </CardDescription>
      </CardHeader>
      <CardContent className="space-y-3">
        {error ? <ErrorAlert message={error} /> : null}
        {!doc && !error ? <LoadingState label="Loading descriptor…" /> : null}
        {rows.map((row) => (
          <CopyRow key={row.label} label={row.label} value={row.value} />
        ))}
      </CardContent>
    </Card>
  );
}

function CopyRow({ label, value }: { label: string; value: string }) {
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
