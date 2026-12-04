import { Link } from "react-router-dom";
import { ErrorAlert, LoadingState } from "@/components/common/page-header";
import { Badge } from "@/components/ui/badge";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { usePolled } from "@/components/gateway/proposals";
import { RiskBadge, StateBadge } from "@/components/gateway/risk-badge";
import { cn, formatDateTime, humanize } from "@/lib/utils";
import type { Proposal, RiskClass } from "@/lib/types";

interface AgentEvent {
  id: number;
  ts: string;
  tool_name: string;
  risk: RiskClass;
  decision: string;
  proposal_id: string | null;
  agent_id?: string | null;
}

const DECISION_CLASSES: Record<string, string> = {
  allowed: "bg-emerald-100 text-emerald-900 dark:bg-emerald-900/40 dark:text-emerald-200",
  executed: "bg-sky-100 text-sky-900 dark:bg-sky-900/40 dark:text-sky-200",
  proposal: "bg-amber-100 text-amber-900 dark:bg-amber-900/40 dark:text-amber-200",
  blocked: "bg-red-100 text-red-800 dark:bg-red-900/40 dark:text-red-200",
  error: "bg-red-100 text-red-800 dark:bg-red-900/40 dark:text-red-200",
  rate_limited: "bg-orange-100 text-orange-900 dark:bg-orange-900/40 dark:text-orange-200",
};

export function ActivitySection({ agentId }: { agentId: string }) {
  const events = usePolled<{ events?: AgentEvent[] }>(
    `/api/gateway/events?agent_id=${encodeURIComponent(agentId)}&limit=20`,
  );
  const proposals = usePolled<{ proposals?: Proposal[] }>("/api/gateway/proposals?state=all");
  const rows = events.data?.events ?? [];
  const own = (proposals.data?.proposals ?? []).filter((p) => p.agent_id === agentId);

  return (
    <>
      <Card>
        <CardHeader>
          <CardTitle>Recent activity</CardTitle>
          <CardDescription>The last 20 tool calls of this agent.</CardDescription>
        </CardHeader>
        <CardContent>
          {events.error ? (
            <ErrorAlert message={events.error} onRetry={() => void events.reload()} />
          ) : null}
          {!events.data ? (
            events.error ? null : (
              <LoadingState label="Loading activity…" />
            )
          ) : rows.length === 0 ? (
            <p className="text-muted-foreground text-sm">No tool calls yet.</p>
          ) : (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>Time</TableHead>
                  <TableHead>Tool</TableHead>
                  <TableHead>Risk</TableHead>
                  <TableHead>Decision</TableHead>
                  <TableHead>Proposal</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {rows.map((event) => (
                  <TableRow key={event.id}>
                    <TableCell className="whitespace-nowrap">{formatDateTime(event.ts)}</TableCell>
                    <TableCell>
                      <code className="text-xs break-all">{event.tool_name}</code>
                    </TableCell>
                    <TableCell>
                      <RiskBadge risk={event.risk} />
                    </TableCell>
                    <TableCell>
                      <Badge className={cn("border-transparent", DECISION_CLASSES[event.decision])}>
                        {humanize(event.decision)}
                      </Badge>
                    </TableCell>
                    <TableCell>
                      {event.proposal_id ? (
                        <Link
                          to={`/approvals/${event.proposal_id}`}
                          className="underline underline-offset-4"
                        >
                          View
                        </Link>
                      ) : (
                        "—"
                      )}
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          )}
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle>Proposals</CardTitle>
          <CardDescription>
            Actions this agent asked to run, among the proposals visible to you.
          </CardDescription>
        </CardHeader>
        <CardContent>
          {proposals.error ? (
            <ErrorAlert message={proposals.error} onRetry={() => void proposals.reload()} />
          ) : null}
          {!proposals.data ? (
            proposals.error ? null : (
              <LoadingState label="Loading proposals…" />
            )
          ) : own.length === 0 ? (
            <p className="text-muted-foreground text-sm">No proposals from this agent.</p>
          ) : (
            <ul className="divide-y rounded-md border">
              {own.map((proposal) => (
                <li key={proposal.id} className="flex flex-wrap items-center gap-3 px-3 py-2">
                  <RiskBadge risk={proposal.risk} />
                  <StateBadge state={proposal.state} />
                  <Link
                    to={`/approvals/${proposal.id}`}
                    className="min-w-0 flex-1 text-sm break-words underline-offset-4 hover:underline"
                  >
                    {proposal.effect}
                  </Link>
                  <span className="text-muted-foreground text-xs">
                    {formatDateTime(proposal.created_at)}
                  </span>
                </li>
              ))}
            </ul>
          )}
        </CardContent>
      </Card>
    </>
  );
}
