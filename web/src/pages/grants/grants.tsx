import { useCallback, useEffect, useState } from "react";
import { Link, useSearchParams } from "react-router-dom";
import { Bot, RefreshCw, ShieldCheck } from "lucide-react";
import {
  EmptyState,
  ErrorAlert,
  LoadingState,
  PageContainer,
  PageHeader,
} from "@/components/common/page-header";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { MaxRiskBadge } from "@/components/agents/agent-badges";
import { GrantDialog } from "@/components/grants/grant-dialog";
import { LinkIdentities } from "@/components/grants/link-identities";
import {
  fetchGrantableAgents,
  fetchMyGrants,
  grantsError,
  revokeGrant,
} from "@/components/grants/grants-api";
import { ConfirmButton } from "@/components/common/confirm-dialog";
import { formatDateTime, relativeTime } from "@/lib/utils";
import type { Grant, GrantableAgent } from "@/lib/types";

export default function GrantsPage() {
  const [searchParams] = useSearchParams();
  const [grants, setGrants] = useState<Grant[] | null>(null);
  const [agents, setAgents] = useState<GrantableAgent[] | null>(null);
  const [error, setError] = useState("");
  const [dialogAgent, setDialogAgent] = useState<GrantableAgent | null>(null);

  const reload = useCallback(async () => {
    setError("");
    try {
      const [myGrants, grantable] = await Promise.all([fetchMyGrants(), fetchGrantableAgents()]);
      setGrants(myGrants);
      setAgents(grantable);
    } catch (err) {
      setError(grantsError(err));
    }
  }, []);

  useEffect(() => {
    void reload();
  }, [reload]);

  // Deep link from an agent's grant_url: /grants?agent=<id> opens the dialog.
  const wanted = searchParams.get("agent");
  useEffect(() => {
    if (!agents || !wanted || dialogAgent) return;
    const match = agents.find((agent) => agent.id === wanted);
    if (match) setDialogAgent(match);
  }, [agents, wanted, dialogAgent]);

  async function revoke(id: string) {
    setError("");
    try {
      await revokeGrant(id);
      await reload();
    } catch (err) {
      setError(grantsError(err));
    }
  }

  const live = (grants ?? []).filter((grant) => !grant.revoked_at);
  const revoked = (grants ?? []).filter((grant) => grant.revoked_at);

  return (
    <PageContainer className="max-w-5xl">
      <PageHeader
        title="Connected agents"
        description="Agents that may act for you, and agents you can connect."
        actions={
          <Button variant="outline" onClick={() => void reload()}>
            <RefreshCw />
            Refresh
          </Button>
        }
      />

      {error ? <ErrorAlert message={error} onRetry={() => void reload()} /> : null}

      <Card>
        <CardContent>
          <h2 className="mb-3 text-lg font-semibold">My grants</h2>
          {!grants ? (
            !error ? (
              <LoadingState label="Loading grants…" />
            ) : null
          ) : live.length === 0 ? (
            <EmptyState
              icon={ShieldCheck}
              title="No agents connected"
              description="Connect an agent below. It can then read data for you; every write waits for your approval."
            />
          ) : (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>Agent</TableHead>
                  <TableHead>Profile</TableHead>
                  <TableHead>Max risk</TableHead>
                  <TableHead>Tools</TableHead>
                  <TableHead>Expires</TableHead>
                  <TableHead>Last used</TableHead>
                  <TableHead />
                </TableRow>
              </TableHeader>
              <TableBody>
                {live.map((grant) => (
                  <TableRow key={grant.id} data-testid={`grant-${grant.id}`}>
                    <TableCell className="whitespace-normal">
                      <Link
                        to={`/agents/${grant.agent_id}`}
                        className="font-medium underline-offset-4 hover:underline"
                      >
                        {grant.agent_name || grant.agent_id}
                      </Link>
                    </TableCell>
                    <TableCell className="text-sm">
                      {grant.profile_name || grant.profile_id}
                    </TableCell>
                    <TableCell>
                      <MaxRiskBadge risk={grant.max_risk} />
                    </TableCell>
                    <TableCell className="text-muted-foreground text-sm">
                      {grant.allowed_tools?.length
                        ? `${grant.allowed_tools.length} tool${grant.allowed_tools.length === 1 ? "" : "s"}`
                        : "All the agent may use"}
                    </TableCell>
                    <TableCell className="text-sm whitespace-nowrap">
                      {grant.expires_at ? formatDateTime(grant.expires_at) : "Never"}
                    </TableCell>
                    <TableCell
                      className="text-muted-foreground text-sm whitespace-nowrap"
                      title={formatDateTime(grant.last_used_at)}
                    >
                      {grant.last_used_at ? relativeTime(grant.last_used_at) : "Never"}
                    </TableCell>
                    <TableCell className="text-right">
                      <ConfirmButton
                        title="Revoke this grant?"
                        description="From the next request on, the agent cannot act for you anymore."
                        confirmLabel="Revoke"
                        destructive
                        onConfirm={() => revoke(grant.id)}
                      >
                        Revoke
                      </ConfirmButton>
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          )}
          {revoked.length > 0 ? (
            <p className="text-muted-foreground mt-3 text-sm">
              {revoked.length} revoked grant{revoked.length === 1 ? "" : "s"} kept in the history.
            </p>
          ) : null}
        </CardContent>
      </Card>

      <Card>
        <CardContent>
          <h2 className="mb-3 text-lg font-semibold">Agents you can connect</h2>
          {!agents ? (
            !error ? (
              <LoadingState label="Loading agents…" />
            ) : null
          ) : agents.length === 0 ? (
            <EmptyState
              icon={Bot}
              title="Nothing to connect"
              description="When an agent owner opens their agent to users, it appears here with a Grant button."
            />
          ) : (
            <ul className="divide-y rounded-md border">
              {agents.map((agent) => {
                const granted = live.some((grant) => grant.agent_id === agent.id);
                return (
                  <li
                    key={agent.id}
                    data-testid={`grantable-${agent.id}`}
                    className="flex flex-wrap items-center justify-between gap-3 px-3 py-3"
                  >
                    <div className="min-w-0">
                      <div className="flex items-center gap-2">
                        <Link
                          to={`/agents/${agent.id}`}
                          className="font-medium underline-offset-4 hover:underline"
                        >
                          {agent.name}
                        </Link>
                        <MaxRiskBadge risk={agent.max_risk} />
                        {granted ? (
                          <span className="text-xs font-medium text-green-700 dark:text-green-400">
                            Connected
                          </span>
                        ) : null}
                      </div>
                      {agent.purpose || agent.description ? (
                        <p className="text-muted-foreground line-clamp-2 text-sm">
                          {agent.purpose || agent.description}
                        </p>
                      ) : null}
                      <p className="text-muted-foreground text-xs">by {agent.owner.email}</p>
                    </div>
                    <Button onClick={() => setDialogAgent(agent)}>
                      {granted ? "Edit grant" : "Grant access"}
                    </Button>
                  </li>
                );
              })}
            </ul>
          )}
        </CardContent>
      </Card>

      <LinkIdentities />

      {dialogAgent ? (
        <GrantDialog
          agent={dialogAgent}
          open
          onOpenChange={(open) => {
            if (!open) {
              setDialogAgent(null);
              // Drop ?agent= so a refresh does not reopen the dialog.
              window.history.replaceState(null, "", "/grants");
            }
          }}
          onGranted={() => reload()}
        />
      ) : null}
    </PageContainer>
  );
}
