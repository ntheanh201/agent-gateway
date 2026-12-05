import { useCallback, useEffect, useState } from "react";
import { Link } from "react-router-dom";
import { Copy, Radio, RefreshCw } from "lucide-react";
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
import {
  PageContainer,
  PageHeader,
  ErrorAlert,
  LoadingState,
} from "@/components/common/page-header";
import { api } from "@/lib/api";
import { humanize } from "@/lib/utils";
import type { PolicyHit, RiskClass } from "@/lib/types";

/** Round 6: shape of GET /api/gateway/stats the overview page consumes. */
export interface GatewayStats {
  by_decision: Record<string, number>;
  by_risk: Record<string, number>;
  top_tools: { tool_name: string; count: number }[];
  proposals: Record<string, number>;
  findings: Record<string, number>;
  by_agent: {
    agent_id: string | null;
    agent_name: string;
    calls: number;
    allowed: number;
    proposals: number;
    blocked: number;
    rate_limited: number;
    llm_requests?: number | null;
    llm_tokens?: number | null;
    llm_spend_usd?: number | null;
  }[];
  hourly: { hour: string; decision: string; count: number }[];
}

type GatewayDecision = "allowed" | "proposal" | "blocked" | "error" | "executed" | "rate_limited";

interface GatewayFinding {
  kind: string;
  detail?: string;
  count?: number;
}

interface GatewayEvent {
  id: number;
  ts: string;
  profile_id: string | null;
  user_id: string | null;
  client: string | null;
  agent_id: string | null;
  agent_name: string | null;
  tool_name: string;
  server_id: string | null;
  risk: RiskClass;
  decision: GatewayDecision;
  proposal_id: string | null;
  latency_ms: number | null;
  findings: GatewayFinding[];
  args_preview?: unknown;
  result_preview: string | null;
  /** The policy that decided the call, when one did. */
  policy_id?: string | null;
  policy_name?: string | null;
  policy_effect?: string | null;
  /** What log-only (audit) policies would have done on this call. */
  policy_audit?: PolicyHit[] | null;
}

const RISK_VARIANT: Record<RiskClass, "secondary" | "outline" | "destructive" | "default"> = {
  read: "secondary",
  write: "outline",
  destructive: "destructive",
  blocked: "default",
};

const DECISION_VARIANT: Record<
  GatewayDecision,
  "secondary" | "outline" | "destructive" | "default"
> = {
  allowed: "secondary",
  proposal: "outline",
  blocked: "destructive",
  error: "destructive",
  executed: "default",
  rate_limited: "outline",
};

function riskBadge(risk: RiskClass) {
  return (
    <Badge variant={RISK_VARIANT[risk] ?? "outline"} className="uppercase">
      {risk}
    </Badge>
  );
}

function decisionBadge(decision: GatewayDecision) {
  return <Badge variant={DECISION_VARIANT[decision] ?? "outline"}>{decision}</Badge>;
}

function formatTime(ts: string): string {
  const d = new Date(ts);
  if (Number.isNaN(d.getTime())) return ts;
  return d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", second: "2-digit" });
}

function shortClient(client: string | null): string {
  if (!client) return "—";
  if (client.startsWith("oauth:")) return `oauth:${client.slice(6, 18)}`;
  if (client.startsWith("apikey:")) return `key:${client.slice(7, 15)}…`;
  return client;
}

/** Stacked per-hour bars of decisions, plain divs. */
function DecisionHourChart({ hourly }: { hourly: GatewayStats["hourly"] }) {
  if (hourly.length === 0) {
    return <p className="text-muted-foreground text-sm">No activity in the selected window.</p>;
  }
  const byHour = new Map<string, Record<string, number>>();
  for (const row of hourly) {
    const bucket = byHour.get(row.hour) ?? {};
    bucket[row.decision] = (bucket[row.decision] ?? 0) + row.count;
    byHour.set(row.hour, bucket);
  }
  const hours = [...byHour.keys()].sort();
  const decisions = ["allowed", "executed", "proposal", "blocked", "rate_limited", "error"];
  const colors: Record<string, string> = {
    allowed: "bg-emerald-500/70",
    executed: "bg-sky-500/70",
    proposal: "bg-amber-500/70",
    blocked: "bg-red-500/70",
    rate_limited: "bg-orange-500/70",
    error: "bg-zinc-500/70",
  };
  const max = Math.max(
    1,
    ...hours.map((h) => Object.values(byHour.get(h) ?? {}).reduce((a, b) => a + b, 0)),
  );

  return (
    <div>
      <div className="flex h-28 items-end gap-1">
        {hours.map((hour) => {
          const bucket = byHour.get(hour) ?? {};
          const total = Object.values(bucket).reduce((a, b) => a + b, 0);
          return (
            <div
              key={hour}
              className="flex h-full flex-1 flex-col justify-end gap-px"
              title={`${new Date(hour).toLocaleString()}: ${total}`}
            >
              {decisions
                .filter((d) => bucket[d])
                .map((d) => (
                  <div
                    key={d}
                    className={colors[d]}
                    style={{ height: `${(bucket[d] / max) * 100}%` }}
                  />
                ))}
            </div>
          );
        })}
      </div>
      <div className="text-muted-foreground mt-2 flex flex-wrap items-center gap-3 text-xs">
        {decisions.map((d) => (
          <span key={d} className="flex items-center gap-1">
            <span className={`inline-block size-2 rounded-sm ${colors[d]}`} />
            {d}
          </span>
        ))}
      </div>
    </div>
  );
}

function KpiTile({ label, value, hint }: { label: string; value: number | string; hint?: string }) {
  return (
    <Card>
      <CardContent className="pt-6">
        <div className="text-muted-foreground text-xs font-medium uppercase tracking-wide">
          {label}
        </div>
        <div className="mt-1 text-2xl font-semibold tabular-nums">{value}</div>
        {hint ? <div className="text-muted-foreground mt-1 text-xs">{hint}</div> : null}
      </CardContent>
    </Card>
  );
}

export function GatewayOverviewPage() {
  const [events, setEvents] = useState<GatewayEvent[]>([]);
  const [stats, setStats] = useState<GatewayStats | null>(null);
  const [hours, setHours] = useState(24);
  const [agentFilter, setAgentFilter] = useState("");
  const [expanded, setExpanded] = useState<number | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [loading, setLoading] = useState(true);

  const load = useCallback(
    async (showLoading: boolean) => {
      if (showLoading) setLoading(true);
      setError(null);
      try {
        const [eventsRes, statsRes] = await Promise.all([
          api.get<{ events: GatewayEvent[] }>("/api/gateway/events", {
            limit: 50,
            ...(agentFilter ? { agent_id: agentFilter } : {}),
          }),
          api.get<GatewayStats>("/api/gateway/stats", { hours }),
        ]);
        setEvents(eventsRes.events ?? []);
        setStats(statsRes);
      } catch (caught) {
        setError(caught instanceof Error ? caught.message : "Failed to load gateway data");
      } finally {
        if (showLoading) setLoading(false);
      }
    },
    [hours, agentFilter],
  );

  useEffect(() => {
    void load(true);
  }, [load]);

  useEffect(() => {
    const timer = setInterval(() => void load(false), 5000);
    return () => clearInterval(timer);
  }, [load]);

  const byDecision = stats?.by_decision ?? {};
  const proposals = stats?.proposals ?? {};
  const findingKinds = Object.entries(stats?.findings ?? {});
  const byAgent = stats?.by_agent ?? [];
  const origin = window.location.origin;

  return (
    <PageContainer>
      <PageHeader
        title="Gateway Overview"
        description="What AI agents did through this gateway: decisions, risk, latency and guard findings."
        actions={
          <>
            <select
              value={hours}
              onChange={(e) => setHours(Number(e.target.value))}
              className="border-input bg-background h-9 rounded-md border px-3 text-sm"
              aria-label="Stats window"
            >
              <option value={1}>Last hour</option>
              <option value={6}>Last 6 hours</option>
              <option value={24}>Last 24 hours</option>
              <option value={168}>Last 7 days</option>
            </select>
            <Button variant="outline" size="sm" onClick={() => void load(true)}>
              <RefreshCw className="size-4" />
              Refresh
            </Button>
          </>
        }
      />

      {error ? <ErrorAlert message={error} onRetry={() => void load(true)} /> : null}
      {loading && !error ? <LoadingState /> : null}

      {!loading && !error ? (
        <>
          <div className="grid grid-cols-2 gap-4 md:grid-cols-6">
            <KpiTile
              label="Tool calls"
              value={Object.values(byDecision).reduce((a, b) => a + b, 0)}
            />
            <KpiTile
              label="Allowed"
              value={(byDecision.allowed ?? 0) + (byDecision.executed ?? 0)}
              hint="ran without approval"
            />
            <KpiTile
              label="Proposals pending"
              value={proposals.pending ?? 0}
              hint={
                (
                  <Link className="underline" to="/approvals">
                    review
                  </Link>
                ) as unknown as string
              }
            />
            <KpiTile label="Blocked" value={byDecision.blocked ?? 0} hint="policy or guard" />
            <KpiTile
              label="Rate limited"
              value={byDecision.rate_limited ?? 0}
              hint="agent quotas"
            />
            <KpiTile
              label="Guard findings"
              value={findingKinds.reduce((a, [, n]) => a + n, 0)}
              hint={findingKinds.length + " kinds"}
            />
          </div>

          <div className="grid gap-4 lg:grid-cols-2">
            <Card>
              <CardHeader>
                <CardTitle>Decisions by hour</CardTitle>
                <CardDescription>Stacked tool-call outcomes per hour.</CardDescription>
              </CardHeader>
              <CardContent>
                <DecisionHourChart hourly={stats?.hourly ?? []} />
              </CardContent>
            </Card>

            <Card>
              <CardHeader>
                <CardTitle>Top tools</CardTitle>
                <CardDescription>Most-called tools in the window, by risk class.</CardDescription>
              </CardHeader>
              <CardContent>
                {(stats?.top_tools ?? []).length === 0 ? (
                  <p className="text-muted-foreground text-sm">No tool calls yet.</p>
                ) : (
                  <Table>
                    <TableHeader>
                      <TableRow>
                        <TableHead>Tool</TableHead>
                        <TableHead className="text-right">Calls</TableHead>
                      </TableRow>
                    </TableHeader>
                    <TableBody>
                      {(stats?.top_tools ?? []).map((t) => {
                        const risk = events.find((e) => e.tool_name === t.tool_name)?.risk;
                        return (
                          <TableRow key={t.tool_name}>
                            <TableCell className="flex items-center gap-2 font-medium">
                              {t.tool_name}
                              {risk ? riskBadge(risk) : null}
                            </TableCell>
                            <TableCell className="text-right tabular-nums">{t.count}</TableCell>
                          </TableRow>
                        );
                      })}
                    </TableBody>
                  </Table>
                )}
              </CardContent>
            </Card>
          </div>

          <Card>
            <CardHeader>
              <CardTitle>Agents</CardTitle>
              <CardDescription>
                Tool calls per agent in the window, plus their LLM calls through the AI Gateway.
                Unregistered callers use personal keys or sessions.
              </CardDescription>
            </CardHeader>
            <CardContent>
              {byAgent.length === 0 ? (
                <p className="text-muted-foreground text-sm">
                  No agent activity in the selected window.
                </p>
              ) : (
                <Table>
                  <TableHeader>
                    <TableRow>
                      <TableHead>Agent</TableHead>
                      <TableHead className="text-right">Calls</TableHead>
                      <TableHead className="text-right">Allowed</TableHead>
                      <TableHead className="text-right">Proposals</TableHead>
                      <TableHead className="text-right">Blocked</TableHead>
                      <TableHead className="text-right">Rate limited</TableHead>
                      <TableHead className="text-right">LLM req</TableHead>
                      <TableHead className="text-right">LLM tokens</TableHead>
                      <TableHead className="text-right">LLM spend</TableHead>
                    </TableRow>
                  </TableHeader>
                  <TableBody>
                    {byAgent.map((a) => (
                      <TableRow key={a.agent_id ?? "unregistered"}>
                        <TableCell className="font-medium">
                          {a.agent_id ? (
                            <Link
                              className="underline underline-offset-4"
                              to={`/agents/${a.agent_id}`}
                            >
                              {a.agent_name}
                            </Link>
                          ) : (
                            a.agent_name
                          )}
                        </TableCell>
                        <TableCell className="text-right tabular-nums">{a.calls}</TableCell>
                        <TableCell className="text-right tabular-nums">{a.allowed}</TableCell>
                        <TableCell className="text-right tabular-nums">{a.proposals}</TableCell>
                        <TableCell className="text-right tabular-nums">{a.blocked}</TableCell>
                        <TableCell className="text-right tabular-nums">{a.rate_limited}</TableCell>
                        <TableCell className="text-right tabular-nums">
                          {a.llm_requests == null ? "—" : a.llm_requests}
                        </TableCell>
                        <TableCell className="text-right tabular-nums">
                          {a.llm_tokens == null ? "—" : a.llm_tokens.toLocaleString()}
                        </TableCell>
                        <TableCell className="text-right tabular-nums">
                          {a.llm_spend_usd == null ? "—" : `$${a.llm_spend_usd.toFixed(4)}`}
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
              <CardTitle>Live event stream</CardTitle>
              <CardDescription>
                Most recent tool calls, refreshed every 5 seconds. Click a row for details.
              </CardDescription>
            </CardHeader>
            <CardContent>
              {events.length === 0 ? (
                <p className="text-muted-foreground py-6 text-center text-sm">
                  No gateway events yet. Connect an agent below.
                </p>
              ) : (
                <>
                  <div className="mb-3 flex items-center gap-2">
                    <span className="text-muted-foreground text-xs font-medium uppercase">
                      Filter
                    </span>
                    <select
                      value={agentFilter}
                      onChange={(e) => setAgentFilter(e.target.value)}
                      className="border-input bg-background h-8 max-w-56 rounded-md border px-2 text-sm"
                      aria-label="Filter events by agent"
                    >
                      <option value="">All agents</option>
                      <option value="unregistered">Unregistered</option>
                      {byAgent
                        .filter((a) => a.agent_id)
                        .map((a) => (
                          <option key={a.agent_id} value={a.agent_id as string}>
                            {a.agent_name}
                          </option>
                        ))}
                    </select>
                  </div>
                  <Table>
                    <TableHeader>
                      <TableRow>
                        <TableHead>Time</TableHead>
                        <TableHead>Agent</TableHead>
                        <TableHead>Tool</TableHead>
                        <TableHead>Risk</TableHead>
                        <TableHead>Decision</TableHead>
                        <TableHead className="text-right">Latency</TableHead>
                        <TableHead>Findings</TableHead>
                        <TableHead>Proposal</TableHead>
                      </TableRow>
                    </TableHeader>
                    <TableBody>
                      {events.map((e) => (
                        <>
                          <TableRow
                            key={e.id}
                            className="cursor-pointer"
                            onClick={() => setExpanded(expanded === e.id ? null : e.id)}
                          >
                            <TableCell className="whitespace-nowrap tabular-nums">
                              {formatTime(e.ts)}
                            </TableCell>
                            <TableCell className="max-w-40">
                              {e.agent_id ? (
                                <Link
                                  className="underline underline-offset-4"
                                  to={`/agents/${e.agent_id}`}
                                  title={e.client ?? undefined}
                                >
                                  {e.agent_name ?? e.agent_id}
                                </Link>
                              ) : (
                                <div className="flex flex-col">
                                  <span>Unregistered</span>
                                  <span
                                    className="text-muted-foreground max-w-32 truncate text-xs"
                                    title={e.client ?? undefined}
                                  >
                                    {shortClient(e.client)}
                                  </span>
                                </div>
                              )}
                            </TableCell>
                            <TableCell
                              className="max-w-56 truncate font-medium"
                              title={e.tool_name}
                            >
                              {e.tool_name}
                            </TableCell>
                            <TableCell>{riskBadge(e.risk)}</TableCell>
                            <TableCell>{decisionBadge(e.decision)}</TableCell>
                            <TableCell className="text-right tabular-nums">
                              {e.latency_ms != null ? `${e.latency_ms} ms` : "—"}
                            </TableCell>
                            <TableCell>
                              <div className="flex flex-wrap gap-1">
                                {(e.findings ?? []).map((f, i) => (
                                  <Badge key={i} variant="outline" title={f.detail}>
                                    {f.kind}
                                    {f.count && f.count > 1 ? ` ×${f.count}` : ""}
                                  </Badge>
                                ))}
                              </div>
                            </TableCell>
                            <TableCell>
                              {e.proposal_id ? (
                                <Link
                                  className="text-primary underline"
                                  to={`/approvals/${e.proposal_id}`}
                                >
                                  view
                                </Link>
                              ) : (
                                "—"
                              )}
                            </TableCell>
                          </TableRow>
                          {expanded === e.id ? (
                            <TableRow key={`${e.id}-detail`}>
                              <TableCell colSpan={8}>
                                <div className="grid gap-2 md:grid-cols-2">
                                  <div>
                                    <div className="text-muted-foreground mb-1 text-xs font-medium uppercase">
                                      Arguments preview
                                    </div>
                                    <pre className="bg-muted max-h-40 overflow-auto rounded p-2 text-xs">
                                      {JSON.stringify(e.args_preview ?? {}, null, 2)}
                                    </pre>
                                  </div>
                                  <div>
                                    <div className="text-muted-foreground mb-1 text-xs font-medium uppercase">
                                      Result preview
                                    </div>
                                    <pre className="bg-muted max-h-40 overflow-auto rounded p-2 text-xs">
                                      {e.result_preview ?? "—"}
                                    </pre>
                                  </div>
                                  {e.policy_name ||
                                  (e.policy_audit && e.policy_audit.length > 0) ? (
                                    <div className="md:col-span-2">
                                      <div className="text-muted-foreground mb-1 text-xs font-medium uppercase">
                                        Access policies
                                      </div>
                                      <div className="space-y-1 text-sm">
                                        {e.policy_name ? (
                                          <p data-testid="event-policy">
                                            Decided by policy{" "}
                                            <span className="font-medium">{e.policy_name}</span>
                                            {e.policy_effect
                                              ? ` (${humanize(e.policy_effect)})`
                                              : ""}
                                          </p>
                                        ) : null}
                                        {(e.policy_audit ?? []).map((hit, i) => (
                                          <p
                                            key={i}
                                            data-testid="event-policy-audit"
                                            className="text-muted-foreground"
                                          >
                                            Policy{" "}
                                            <span className="font-medium">{hit.policy_name}</span>{" "}
                                            would have {humanize(hit.effect)} (log only, no effect
                                            on this call)
                                            {hit.error
                                              ? ` — its condition failed here: ${hit.error}`
                                              : ""}
                                          </p>
                                        ))}
                                      </div>
                                    </div>
                                  ) : null}
                                </div>
                              </TableCell>
                            </TableRow>
                          ) : null}
                        </>
                      ))}
                    </TableBody>
                  </Table>
                </>
              )}
            </CardContent>
          </Card>

          <Card>
            <CardHeader>
              <CardTitle className="flex items-center gap-2">
                <Radio className="size-4" />
                Connect an agent
              </CardTitle>
              <CardDescription>
                Point any MCP-compatible agent at your profile endpoint. Tool calls flow through the
                policy gate and show up in the stream above.
              </CardDescription>
            </CardHeader>
            <CardContent className="space-y-3 text-sm">
              <div>
                <div className="text-muted-foreground mb-1 text-xs font-medium uppercase">
                  Profile MCP URL
                </div>
                <code className="bg-muted block overflow-auto rounded p-2 text-xs">
                  {origin}/api/mcp/&lt;profile-id&gt;
                </code>
              </div>
              <div>
                <div className="text-muted-foreground mb-1 text-xs font-medium uppercase">
                  Claude Code
                </div>
                <div className="flex items-start gap-2">
                  <code className="bg-muted flex-1 overflow-auto rounded p-2 text-xs">
                    claude mcp add --transport http &lt;name&gt; {origin}/api/mcp/&lt;profile-id&gt;
                  </code>
                  <Button
                    variant="outline"
                    size="sm"
                    onClick={() => {
                      void navigator.clipboard.writeText(
                        `claude mcp add --transport http <name> ${origin}/api/mcp/<profile-id>`,
                      );
                    }}
                  >
                    <Copy className="size-4" />
                  </Button>
                </div>
              </div>
              <p className="text-muted-foreground">
                Discovery manifests:{" "}
                <a
                  className="text-primary underline"
                  href="/.well-known/ard.json"
                  target="_blank"
                  rel="noreferrer"
                >
                  /.well-known/ard.json
                </a>{" "}
                ·{" "}
                <a
                  className="text-primary underline"
                  href="/.well-known/agent-app.json"
                  target="_blank"
                  rel="noreferrer"
                >
                  /.well-known/agent-app.json
                </a>
              </p>
            </CardContent>
          </Card>
        </>
      ) : null}
    </PageContainer>
  );
}

export default GatewayOverviewPage;
