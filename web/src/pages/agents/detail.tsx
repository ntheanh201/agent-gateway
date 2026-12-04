import { useState } from "react";
import { Link, useParams } from "react-router-dom";
import { Check, Pause, Pencil, Play, Ban } from "lucide-react";
import { ConfirmDialog } from "@/components/common/confirm-dialog";
import {
  ErrorAlert,
  LoadingState,
  PageContainer,
  PageHeader,
} from "@/components/common/page-header";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { ActivitySection } from "@/components/agents/activity-section";
import {
  agentError,
  agentPath,
  needsApproval,
  runAgentAction,
  type AgentAction,
} from "@/components/agents/agent-api";
import { AgentStatusBadge, MaxRiskBadge } from "@/components/agents/agent-badges";
import { AgentForm } from "@/components/agents/agent-form";
import { AgentGrantsSection, AgentEndpointsCard } from "@/components/agents/agent-grants-section";
import { KeysSection } from "@/components/agents/keys-section";
import { LlmAccessCard } from "@/components/agents/llm-access-card";
import { OAuthSection } from "@/components/agents/oauth-section";
import {
  A2aCallsSection,
  A2aSection,
  AgentCardSection,
  UngovernedSection,
} from "@/components/agents/external-agent-detail";
import { PresenceChip } from "@/components/agents/presence-chip";
import { UsageBar } from "@/components/agents/usage-bar";
import { usePolled } from "@/components/gateway/proposals";
import { useAuth } from "@/contexts/auth";
import { CAPABILITIES, useRBAC } from "@/contexts/rbac";
import { api } from "@/lib/api";
import { formatDateTime } from "@/lib/utils";
import type { Agent, AgentInput, AgentPresence } from "@/lib/types";

const CONFIRMATIONS = {
  suspend: {
    title: "Suspend this agent?",
    description: "Its calls are refused until someone resumes it.",
    label: "Suspend",
  },
  resume: {
    title: "Resume this agent?",
    description: "It can call tools again, within its permissions and limits.",
    label: "Resume",
  },
  revoke: {
    title: "Revoke this agent?",
    description: "This is permanent. The agent is refused forever and cannot be resumed.",
    label: "Revoke agent",
  },
} as const;

type ConfirmedAction = keyof typeof CONFIRMATIONS;

export default function AgentDetailPage() {
  const { agentId = "" } = useParams<{ agentId: string }>();
  // Keyed so no state (such as a revealed key) survives a switch to another agent.
  return <AgentDetail key={agentId} agentId={agentId} />;
}

function AgentDetail({ agentId }: { agentId: string }) {
  const { user } = useAuth();
  const { hasCapability } = useRBAC();
  const isAdmin = hasCapability(CAPABILITIES.MANAGE_REGISTRY);
  const { data: agent, error, reload } = usePolled<Agent>(agentPath(agentId));
  const { data: presence, error: presenceError } = usePolled<AgentPresence>(
    `/api/agents/${encodeURIComponent(agentId)}/presence`,
  );
  const [editing, setEditing] = useState(false);
  const [confirm, setConfirm] = useState<ConfirmedAction | null>(null);
  const [busy, setBusy] = useState(false);
  const [actionError, setActionError] = useState("");

  async function run(action: AgentAction) {
    setBusy(true);
    setActionError("");
    try {
      await runAgentAction(agentId, action);
    } catch (err) {
      setActionError(agentError(err));
    } finally {
      await reload();
      setBusy(false);
    }
  }

  async function save(input: AgentInput) {
    // LLM access is its own endpoint (PUT /api/agents/{id}/llm); the agent PUT
    // must not receive the llm block.
    const { llm: _llm, ...agentInput } = input;
    await api.put(agentPath(agentId), agentInput);
    await reload();
    setEditing(false);
  }

  if (!agent) {
    return (
      <PageContainer className="max-w-4xl">
        {error ? (
          <ErrorAlert message={error} onRetry={() => void reload()} />
        ) : (
          <LoadingState label="Loading agent…" />
        )}
        <Link to="/agents" className="text-sm underline underline-offset-4">
          All agents
        </Link>
      </PageContainer>
    );
  }

  const isOwner = user?.id === agent.owner.id;
  const canManage = isOwner || isAdmin;
  const revoked = agent.status === "revoked";
  const tools = agent.allowed_tools ?? [];

  if (editing) {
    return (
      <PageContainer className="max-w-3xl">
        <PageHeader title={`Edit ${agent.name}`} />
        <AgentForm
          agent={agent}
          needsReapproval={!isAdmin}
          submitLabel="Save changes"
          onSubmit={save}
          onCancel={() => setEditing(false)}
        />
      </PageContainer>
    );
  }

  return (
    <PageContainer className="max-w-4xl">
      <PageHeader
        title={agent.name}
        description={agent.purpose ?? undefined}
        actions={
          <>
            {isAdmin && needsApproval(agent) ? (
              <Button disabled={busy} onClick={() => void run("approve")}>
                <Check />
                Approve
              </Button>
            ) : null}
            {canManage && agent.status === "active" ? (
              <Button variant="outline" disabled={busy} onClick={() => setConfirm("suspend")}>
                <Pause />
                Suspend
              </Button>
            ) : null}
            {canManage && agent.status === "suspended" ? (
              <Button
                variant="outline"
                disabled={busy || !agent.approved_at}
                title={agent.approved_at ? undefined : "Never approved: it needs approval first"}
                onClick={() => setConfirm("resume")}
              >
                <Play />
                Resume
              </Button>
            ) : null}
            {canManage && !revoked ? (
              <>
                <Button variant="outline" disabled={busy} onClick={() => setEditing(true)}>
                  <Pencil />
                  Edit
                </Button>
                <Button variant="destructive" disabled={busy} onClick={() => setConfirm("revoke")}>
                  <Ban />
                  Revoke
                </Button>
              </>
            ) : null}
          </>
        }
      />

      {error ? <ErrorAlert message={error} onRetry={() => void reload()} /> : null}
      {actionError ? <ErrorAlert message={actionError} /> : null}

      <Card>
        <CardHeader>
          <CardTitle>Identity</CardTitle>
          {agent.description ? <CardDescription>{agent.description}</CardDescription> : null}
        </CardHeader>
        <CardContent>
          <dl className="grid gap-4 text-sm sm:grid-cols-2">
            <Field label="Status">
              <AgentStatusBadge status={agent.status} />
            </Field>
            <Field label="Owner">{agent.owner.email}</Field>
            <Field label="Audience">
              {agent.audience === "users" ? "Users who grant it" : "Only me"}
              {agent.discoverable ? (
                <span className="text-muted-foreground ml-2 text-xs">listed in the catalog</span>
              ) : null}
            </Field>
            <Field label="Presence">
              {presenceError ? (
                <span className="text-muted-foreground text-sm">Unknown</span>
              ) : (
                <PresenceChip presence={presence ?? null} />
              )}
            </Field>
            <Field label="Profile">
              {agent.profile ? (
                <Link to={`/profiles/${agent.profile.id}`} className="underline underline-offset-4">
                  {agent.profile.name}
                </Link>
              ) : (
                <span className="text-muted-foreground">No profile (external agent)</span>
              )}
            </Field>
            <Field label="Approved">
              {agent.approved_at
                ? `${formatDateTime(agent.approved_at)}${
                    agent.approved_by
                      ? ` by ${agent.approved_by === user?.id ? "you" : agent.approved_by}`
                      : ""
                  }`
                : "Not yet"}
            </Field>
            <Field label="Registered">{formatDateTime(agent.created_at)}</Field>
            <Field label="Last used">
              {agent.usage?.last_used_at ? formatDateTime(agent.usage.last_used_at) : "Never"}
            </Field>
          </dl>
        </CardContent>
      </Card>

      <KeysSection agent={agent} isOwner={isOwner} canManage={canManage} onChanged={reload} />
      {agent.kind === "external" ? (
        <>
          <A2aSection agent={agent} />
          <AgentCardSection agent={agent} />
          <A2aCallsSection agent={agent} />
          <UngovernedSection agent={agent} />
        </>
      ) : null}
      {agent.audience === "users" && canManage ? <AgentGrantsSection agent={agent} /> : null}
      {isOwner || isAdmin ? <AgentEndpointsCard audience={agent.audience} /> : null}
      <LlmAccessCard
        agent={agent}
        canManage={canManage}
        isOwner={isOwner}
        onChanged={reload}
      />
      <OAuthSection agent={agent} isOwner={isOwner} canManage={canManage} onChanged={reload} />

      <Card>
        <CardHeader>
          <CardTitle>Permissions</CardTitle>
        </CardHeader>
        <CardContent className="space-y-3">
          <MaxRiskBadge risk={agent.max_risk} />
          {tools.length === 0 ? (
            <p className="text-sm">All tools of the profile, up to the maximum risk.</p>
          ) : (
            <ul className="flex flex-wrap gap-2">
              {tools.map((tool) => (
                <li key={tool}>
                  <code className="bg-muted rounded px-2 py-1 text-xs break-all">{tool}</code>
                </li>
              ))}
            </ul>
          )}
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle>Limits</CardTitle>
          <CardDescription>Blocked calls today: {agent.usage?.blocked_today ?? 0}</CardDescription>
        </CardHeader>
        <CardContent className="grid gap-4 sm:grid-cols-3">
          <UsageBar
            label="Calls this minute"
            used={agent.usage?.calls_last_minute ?? 0}
            limit={agent.rate_per_minute}
          />
          <UsageBar
            label="Calls today"
            used={agent.usage?.calls_today ?? 0}
            limit={agent.calls_per_day}
          />
          <UsageBar
            label="Proposals today"
            used={agent.usage?.proposals_today ?? 0}
            limit={agent.proposals_per_day}
          />
        </CardContent>
      </Card>

      <ActivitySection agentId={agent.id} />

      {confirm ? (
        <ConfirmDialog
          open
          onOpenChange={(open) => !open && setConfirm(null)}
          title={CONFIRMATIONS[confirm].title}
          description={CONFIRMATIONS[confirm].description}
          confirmLabel={CONFIRMATIONS[confirm].label}
          destructive={confirm !== "resume"}
          onConfirm={() => run(confirm)}
        />
      ) : null}
    </PageContainer>
  );
}

function Field({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div className="space-y-1">
      <dt className="text-muted-foreground text-xs uppercase">{label}</dt>
      <dd className="break-words">{children}</dd>
    </div>
  );
}
