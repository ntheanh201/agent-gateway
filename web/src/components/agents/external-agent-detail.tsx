import { useEffect, useState } from "react";
import { Link } from "react-router-dom";
import { RefreshCw } from "lucide-react";
import { ErrorAlert, LoadingState } from "@/components/common/page-header";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Label } from "@/components/ui/label";
import { Select } from "@/components/ui/select";
import { CopyBox } from "@/components/agents/keys-section";
import { CardPreview } from "@/components/agents/external-agent-section";
import { agentError, agentPath } from "@/components/agents/agent-api";
import { api } from "@/lib/api";
import { formatDuration } from "@/components/traces/span-tree";
import type {
  Agent,
  AgentA2a,
  AgentA2aInput,
  AgentCallers,
  TraceList,
  TraceSummary,
} from "@/lib/types";

const STATUS_VARIANT: Record<string, "secondary" | "outline" | "destructive" | "default"> = {
  active: "secondary",
  pending: "outline",
  suspended: "outline",
  revoked: "destructive",
};

/** Skills etc. of the agent's own card. */
export function AgentCardSection({ agent }: { agent: Agent }) {
  const card = agent.agent_card;
  return (
    <Card>
      <CardHeader>
        <CardTitle>Agent card</CardTitle>
        <CardDescription>
          {agent.card_fetched_at
            ? `Fetched ${new Date(agent.card_fetched_at).toLocaleString()} from ${agent.card_url || `${agent.endpoint_url}/.well-known/agent-card.json`}`
            : "Not fetched yet."}
        </CardDescription>
      </CardHeader>
      <CardContent className="space-y-3">
        {agent.card_error ? (
          <ErrorAlert message={`Last fetch failed: ${agent.card_error}`} />
        ) : null}
        {card ? (
          <CardPreview card={card} error="" />
        ) : !agent.card_error ? (
          <p className="text-muted-foreground text-sm">
            Fetch the card to show the agent's skills and interfaces.
          </p>
        ) : null}
        <RefreshCardButton agentId={agent.id} />
      </CardContent>
    </Card>
  );
}

export function RefreshCardButton({ agentId }: { agentId: string }) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  return (
    <div className="space-y-2">
      <Button
        type="button"
        variant="outline"
        size="sm"
        disabled={busy}
        onClick={async () => {
          setBusy(true);
          setError("");
          try {
            await api.post(`${agentPath(agentId)}/card/refresh`);
            window.location.reload();
          } catch (err) {
            setError(agentError(err));
          } finally {
            setBusy(false);
          }
        }}
      >
        <RefreshCw className="size-4" />
        {busy ? "Fetching…" : "Fetch card now"}
      </Button>
      {error ? <ErrorAlert message={error} /> : null}
    </div>
  );
}

/** Gateway A2A URL to give callers, and who may call this agent. */
export function A2aSection({ agent }: { agent: Agent }) {
  const [a2a, setA2a] = useState<AgentA2a | null>(null);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [callers, setCallers] = useState<AgentCallers>(agent.a2a_callers ?? "allowlist");
  const [allow, setAllow] = useState<string[]>([]);

  useEffect(() => {
    let cancelled = false;
    api
      .get<AgentA2a>(`${agentPath(agent.id)}/a2a`)
      .then((data) => {
        if (cancelled) return;
        setA2a(data);
        setCallers(data.callers);
        setAllow(data.allow.map((a) => a.id));
      })
      .catch((err) => !cancelled && setError(agentError(err)));
    return () => {
      cancelled = true;
    };
  }, [agent.id]);

  async function save(input: AgentA2aInput) {
    setBusy(true);
    setError("");
    try {
      const data = await api.put<AgentA2a>(`${agentPath(agent.id)}/a2a`, input);
      setA2a(data);
      setCallers(data.callers);
      setAllow(data.allow.map((a) => a.id));
    } catch (err) {
      setError(agentError(err));
    } finally {
      setBusy(false);
    }
  }

  if (!a2a && !error) {
    return (
      <Card>
        <CardContent>
          <LoadingState label="Loading A2A settings…" />
        </CardContent>
      </Card>
    );
  }

  const candidates = (a2a?.candidates ?? []).filter((c) => !allow.includes(c.id));

  return (
    <Card>
      <CardHeader>
        <CardTitle>Gateway A2A</CardTitle>
        <CardDescription>
          Callers send their requests to the gateway, which checks who may call, limits, guard and
          audit before forwarding to the agent.
        </CardDescription>
      </CardHeader>
      <CardContent className="space-y-4">
        {error ? <ErrorAlert message={error} /> : null}
        {a2a ? <CopyBox label="Gateway A2A URL for callers" value={a2a.gateway_url} /> : null}

        <div className="space-y-2">
          <Label htmlFor="a2a-callers">Who may call this agent</Label>
          <Select
            id="a2a-callers"
            value={callers}
            disabled={busy}
            onChange={(e) => void save({ callers: e.target.value as AgentCallers })}
          >
            <option value="allowlist">Only agents on the allowlist</option>
            <option value="registered">Any registered, active agent</option>
          </Select>
        </div>

        {callers === "allowlist" ? (
          <div className="space-y-2">
            <div className="text-sm font-medium">Allowlist</div>
            {(a2a?.allow ?? []).length === 0 ? (
              <p className="text-muted-foreground text-sm">
                No callers allowed yet: add the agents that may call this one.
              </p>
            ) : (
              <ul className="divide-y rounded-md border">
                {(a2a?.allow ?? []).map((caller) => (
                  <li
                    key={caller.id}
                    className="flex items-center justify-between gap-3 px-3 py-2 text-sm"
                  >
                    <span className="flex items-center gap-2">
                      <Link to={`/agents/${caller.id}`} className="underline underline-offset-4">
                        {caller.name}
                      </Link>
                      <Badge variant={STATUS_VARIANT[caller.status] ?? "outline"}>
                        {caller.status}
                      </Badge>
                    </span>
                    <Button
                      type="button"
                      variant="ghost"
                      size="sm"
                      disabled={busy}
                      aria-label={`Remove ${caller.name}`}
                      onClick={() => void save({ allow: allow.filter((id) => id !== caller.id) })}
                    >
                      ✕
                    </Button>
                  </li>
                ))}
              </ul>
            )}
            {candidates.length > 0 ? (
              <div className="space-y-1">
                <Label htmlFor="a2a-add-caller">Add a caller</Label>
                <Select
                  id="a2a-add-caller"
                  value=""
                  disabled={busy}
                  onChange={(e) => {
                    const id = e.target.value;
                    if (id) void save({ allow: [...allow, id] });
                  }}
                >
                  <option value="">Choose an agent…</option>
                  {candidates.map((c) => (
                    <option key={c.id} value={c.id}>
                      {c.name}
                      {c.team ? ` (${c.team})` : ""}
                    </option>
                  ))}
                </Select>
              </div>
            ) : null}
          </div>
        ) : null}
      </CardContent>
    </Card>
  );
}

/** Recent A2A calls of this agent, read from the traces list (one A2A call is
 * the root of its trace: "caller → target"), with decisions from the summary. */
export function A2aCallsSection({ agent }: { agent: Agent }) {
  const [traces, setTraces] = useState<TraceSummary[] | null>(null);
  const [error, setError] = useState("");

  useEffect(() => {
    let cancelled = false;
    api
      .get<TraceList>("/api/gateway/traces", { window: "7d", agent: agent.id, limit: 30 })
      .then((data) => !cancelled && setTraces((data.traces ?? []).filter((t) => t.a2a_calls > 0)))
      .catch((err) => !cancelled && setError(agentError(err)));
    return () => {
      cancelled = true;
    };
  }, [agent.id]);

  return (
    <Card>
      <CardHeader>
        <CardTitle>Recent A2A calls</CardTitle>
        <CardDescription>
          Agent-to-agent calls through the gateway involving this agent in the last 7 days. Open a
          trace for per-call detail.
        </CardDescription>
      </CardHeader>
      <CardContent>
        {error ? <ErrorAlert message={error} /> : null}
        {!traces && !error ? <LoadingState label="Loading calls…" /> : null}
        {traces && traces.length === 0 ? (
          <p className="text-muted-foreground text-sm">
            No A2A calls recorded yet. They appear when callers reach this agent through its gateway
            URL, or when it calls other agents through the gateway.
          </p>
        ) : null}
        {traces && traces.length > 0 ? (
          <ul className="divide-y rounded-md border">
            {traces.map((trace) => (
              <li
                key={trace.trace_id}
                className="flex flex-wrap items-center justify-between gap-2 px-3 py-2 text-sm"
              >
                <span className="min-w-0 flex-1">
                  <Link
                    to={`/gateway/traces/${trace.trace_id}`}
                    className="text-primary underline-offset-4 hover:underline"
                  >
                    {trace.root.name}
                  </Link>
                  <span className="text-muted-foreground ml-2 text-xs">
                    {new Date(trace.started_at).toLocaleString()}
                  </span>
                </span>
                <span className="flex items-center gap-1">
                  {trace.blocked > 0 ? (
                    <Badge variant="destructive">{trace.blocked} blocked</Badge>
                  ) : null}
                  {trace.errors > 0 ? (
                    <Badge variant="secondary">{trace.errors} errors</Badge>
                  ) : null}
                  {trace.blocked === 0 && trace.errors === 0 ? (
                    <Badge variant="secondary">ok</Badge>
                  ) : null}
                  <span className="text-muted-foreground ml-2 text-xs tabular-nums">
                    {formatDuration(trace.duration_ms)}
                  </span>
                </span>
              </li>
            ))}
          </ul>
        ) : null}
      </CardContent>
    </Card>
  );
}

/** Declared routes that bypass the gateway, called out on the detail page. */
export function UngovernedSection({ agent }: { agent: Agent }) {
  const declared = agent.declared;
  if (!declared) return null;
  const ungovernedLlm = (declared.llm ?? []).filter((l) => l.via !== "aigw");
  const ungovernedMcp = (declared.mcp ?? []).filter((m) => m.via !== "gateway");
  if (ungovernedLlm.length === 0 && ungovernedMcp.length === 0) return null;
  return (
    <Card>
      <CardHeader>
        <CardTitle>Declared, not governed</CardTitle>
        <CardDescription>
          These dependencies are declared by the owner but do not go through the gateway: no
          decisions, limits or audit apply to them.
        </CardDescription>
      </CardHeader>
      <CardContent className="space-y-2 text-sm">
        {ungovernedLlm.map((llm, i) => (
          <div key={`llm-${i}`} className="flex flex-wrap items-center gap-2">
            <Badge variant="outline">LLM</Badge>
            <span className="font-medium">{llm.name || llm.model}</span>
            {llm.model ? <code className="text-xs">{llm.model}</code> : null}
            {llm.endpoint ? (
              <span className="text-muted-foreground text-xs">{llm.endpoint}</span>
            ) : null}
          </div>
        ))}
        {ungovernedMcp.map((mcp, i) => (
          <div key={`mcp-${i}`} className="flex flex-wrap items-center gap-2">
            <Badge variant="outline">MCP</Badge>
            <span className="font-medium">{mcp.name || mcp.url}</span>
            {mcp.url ? <span className="text-muted-foreground text-xs">{mcp.url}</span> : null}
          </div>
        ))}
      </CardContent>
    </Card>
  );
}
