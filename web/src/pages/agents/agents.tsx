import { useState } from "react";
import { Link, useSearchParams } from "react-router-dom";
import { Bot, Check, Plus, RefreshCw } from "lucide-react";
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
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { agentError, needsApproval, runAgentAction } from "@/components/agents/agent-api";
import { AgentStatusBadge, MaxRiskBadge } from "@/components/agents/agent-badges";
import { GatewayControls } from "@/components/agents/gateway-controls";
import { UsageBar } from "@/components/agents/usage-bar";
import { usePolled } from "@/components/gateway/proposals";
import { CAPABILITIES, useRBAC } from "@/contexts/rbac";
import { formatDateTime, relativeTime } from "@/lib/utils";
import { agentProfileName, type Agent } from "@/lib/types";

const LLM_DOT: Record<string, string> = {
  active: "bg-emerald-500",
  blocked: "bg-amber-500",
  deleted: "bg-zinc-400",
  error: "bg-red-500",
};

/** Key-state dot + spend today, for the agents list "LLM" column. */
function LlmCell({ agent }: { agent: Agent }) {
  const llm = agent.llm;
  if (!llm) return <span className="text-muted-foreground text-sm">—</span>;
  if (!llm.enabled) {
    return (
      <span
        className="text-muted-foreground flex items-center gap-1.5 text-sm"
        title="LLM access off"
      >
        <span className="inline-block size-2 rounded-full bg-zinc-300 dark:bg-zinc-600" />
        Off
      </span>
    );
  }
  const dot = llm.key_state ? LLM_DOT[llm.key_state] : "bg-zinc-300 dark:bg-zinc-600";
  const label = llm.key_state
    ? llm.key_state.charAt(0).toUpperCase() + llm.key_state.slice(1)
    : "No key";
  return (
    <span className="flex items-center gap-1.5 text-sm" title={`LLM key ${label.toLowerCase()}`}>
      <span className={`inline-block size-2 rounded-full ${dot}`} aria-hidden />
      <span className="tabular-nums">${(llm.spend_today_usd ?? 0).toFixed(2)} today</span>
    </span>
  );
}

export default function AgentsPage() {
  const { hasCapability } = useRBAC();
  const isAdmin = hasCapability(CAPABILITIES.MANAGE_REGISTRY);
  const [searchParams, setSearchParams] = useSearchParams();
  const scope = isAdmin && searchParams.get("scope") === "all" ? "all" : "mine";
  const { data, error, reload } = usePolled<{ agents?: Agent[] }>(`/api/agents?scope=${scope}`);
  const [approving, setApproving] = useState("");
  const [actionError, setActionError] = useState("");
  const agents = data ? (data.agents ?? []) : undefined;

  async function approve(agent: Agent) {
    setApproving(agent.id);
    setActionError("");
    try {
      await runAgentAction(agent.id, "approve");
    } catch (err) {
      setActionError(`Could not approve ${agent.name}: ${agentError(err)}`);
    } finally {
      await reload();
      setApproving("");
    }
  }

  const list = (
    <div className="space-y-4">
      {error ? <ErrorAlert message={error} onRetry={() => void reload()} /> : null}
      {actionError ? <ErrorAlert message={actionError} /> : null}
      {!agents ? (
        error ? null : (
          <LoadingState label="Loading agents…" />
        )
      ) : agents.length === 0 ? (
        <EmptyState
          icon={Bot}
          title="No agents yet"
          description="Register an agent to give it its own identity, key, permissions and limits."
          action={
            <Button asChild>
              <Link to="/agents/new">Register an agent</Link>
            </Button>
          }
        />
      ) : (
        <Card>
          <CardContent>
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>Agent</TableHead>
                  <TableHead>Owner</TableHead>
                  <TableHead>Profile</TableHead>
                  <TableHead>Status</TableHead>
                  <TableHead>Max risk</TableHead>
                  <TableHead>LLM</TableHead>
                  <TableHead>Usage today</TableHead>
                  <TableHead>Last used</TableHead>
                  <TableHead />
                </TableRow>
              </TableHeader>
              <TableBody>
                {agents.map((agent) => (
                  <TableRow key={agent.id} data-testid={`agent-${agent.id}`}>
                    <TableCell className="max-w-72 whitespace-normal">
                      <Link
                        to={`/agents/${agent.id}`}
                        className="font-medium underline-offset-4 hover:underline"
                      >
                        {agent.name}
                      </Link>
                      {agent.purpose ? (
                        <p className="text-muted-foreground line-clamp-2 text-xs">
                          {agent.purpose}
                        </p>
                      ) : null}
                    </TableCell>
                    <TableCell className="text-sm">{agent.owner.email}</TableCell>
                    <TableCell className="text-sm">{agentProfileName(agent)}</TableCell>
                    <TableCell>
                      <AgentStatusBadge status={agent.status} />
                    </TableCell>
                    <TableCell>
                      <MaxRiskBadge risk={agent.max_risk} />
                    </TableCell>
                    <TableCell>
                      <LlmCell agent={agent} />
                    </TableCell>
                    <TableCell className="space-y-2">
                      <UsageBar
                        label="Calls"
                        used={agent.usage?.calls_today ?? 0}
                        limit={agent.calls_per_day}
                      />
                      <UsageBar
                        label="Proposals"
                        used={agent.usage?.proposals_today ?? 0}
                        limit={agent.proposals_per_day}
                      />
                    </TableCell>
                    <TableCell
                      className="text-muted-foreground text-sm whitespace-nowrap"
                      title={formatDateTime(agent.usage?.last_used_at)}
                    >
                      {agent.usage?.last_used_at ? relativeTime(agent.usage.last_used_at) : "Never"}
                    </TableCell>
                    <TableCell className="text-right">
                      {isAdmin && needsApproval(agent) ? (
                        <Button
                          size="sm"
                          disabled={approving !== ""}
                          onClick={() => void approve(agent)}
                        >
                          <Check />
                          {approving === agent.id ? "Approving…" : "Approve"}
                        </Button>
                      ) : null}
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          </CardContent>
        </Card>
      )}
    </div>
  );

  return (
    <PageContainer>
      <PageHeader
        title="Agents"
        description="Every agent has an owner, a purpose, maximum permissions and limits."
        actions={
          <>
            <Button variant="outline" onClick={() => void reload()}>
              <RefreshCw />
              Refresh
            </Button>
            <Button asChild>
              <Link to="/agents/new">
                <Plus />
                New agent
              </Link>
            </Button>
          </>
        }
      />

      {isAdmin ? <GatewayControls /> : null}

      {isAdmin ? (
        <Tabs
          value={scope}
          onValueChange={(value) => setSearchParams(value === "all" ? { scope: value } : {})}
          className="flex flex-col gap-4"
        >
          <TabsList>
            <TabsTrigger value="mine">My agents</TabsTrigger>
            <TabsTrigger value="all">All agents</TabsTrigger>
          </TabsList>
          <TabsContent value="mine">{list}</TabsContent>
          <TabsContent value="all">{list}</TabsContent>
        </Tabs>
      ) : (
        list
      )}
    </PageContainer>
  );
}
