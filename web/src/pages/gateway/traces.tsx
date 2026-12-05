import { useCallback, useEffect, useState } from "react";
import { Link, useSearchParams } from "react-router-dom";
import { api } from "@/lib/api";
import type { Agent, TraceList, TraceSummary } from "@/lib/types";
import { formatDuration } from "@/components/traces/span-tree";
import { GRAPH_WINDOWS, type GraphWindow } from "@/components/map/graph-api";
import {
  EmptyState,
  ErrorAlert,
  LoadingState,
  PageContainer,
  PageHeader,
} from "@/components/common/page-header";
import { Badge } from "@/components/ui/badge";
import { Card, CardContent } from "@/components/ui/card";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";

function formatTime(ts: string): string {
  const d = new Date(ts);
  return Number.isNaN(d.getTime()) ? ts : d.toLocaleString();
}

export default function TraceListPage() {
  const [searchParams, setSearchParams] = useSearchParams();
  const [window, setWindow] = useState<GraphWindow>(
    (searchParams.get("window") as GraphWindow) || "24h",
  );
  const [agent, setAgent] = useState(searchParams.get("agent") ?? "");
  const [has, setHas] = useState(searchParams.get("has") ?? "");
  const [agents, setAgents] = useState<Agent[]>([]);
  const [traces, setTraces] = useState<TraceSummary[] | null>(null);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(true);

  // The map links here with an agent id; the select needs the same value.
  useEffect(() => {
    let cancelled = false;
    api
      .get<{ agents?: Agent[] }>("/api/agents?scope=all")
      .then((data) => !cancelled && setAgents(data.agents ?? []))
      .catch(() => undefined);
    return () => {
      cancelled = true;
    };
  }, []);

  const load = useCallback(
    async (showLoading: boolean) => {
      if (showLoading) setLoading(true);
      setError("");
      try {
        const data = await api.get<TraceList>("/api/gateway/traces", {
          window,
          ...(agent ? { agent } : {}),
          limit: 100,
        });
        let list = data.traces ?? [];
        if (has === "blocked") list = list.filter((t) => t.blocked > 0);
        if (has === "proposal") list = list.filter((t) => t.proposals > 0);
        setTraces(list);
      } catch (caught) {
        setError(caught instanceof Error ? caught.message : "Failed to load traces");
      } finally {
        if (showLoading) setLoading(false);
      }
    },
    [window, agent, has],
  );

  useEffect(() => {
    void load(true);
    const next = new URLSearchParams();
    if (window !== "24h") next.set("window", window);
    if (agent) next.set("agent", agent);
    if (has) next.set("has", has);
    setSearchParams(next, { replace: true });
  }, [load, window, agent, has, setSearchParams]);

  return (
    <PageContainer>
      <PageHeader
        title="Traces"
        description="One trace is one piece of work stitched across A2A calls, MCP tools, proposals and LLM calls by W3C traceparent."
        actions={
          <>
            <select
              aria-label="Window"
              value={window}
              onChange={(e) => setWindow(e.target.value as GraphWindow)}
              className="border-input bg-background h-9 rounded-md border px-3 text-sm"
            >
              {GRAPH_WINDOWS.map((w) => (
                <option key={w.value} value={w.value}>
                  {w.label}
                </option>
              ))}
            </select>
            <select
              aria-label="Agent filter"
              value={agent}
              onChange={(e) => setAgent(e.target.value)}
              className="border-input bg-background h-9 max-w-52 rounded-md border px-3 text-sm"
            >
              <option value="">All agents</option>
              {agents.map((a) => (
                <option key={a.id} value={a.name}>
                  {a.name}
                </option>
              ))}
            </select>
            <select
              aria-label="Only traces with"
              value={has}
              onChange={(e) => setHas(e.target.value)}
              className="border-input bg-background h-9 rounded-md border px-3 text-sm"
            >
              <option value="">All outcomes</option>
              <option value="blocked">Has blocked / rate limited</option>
              <option value="proposal">Has proposals</option>
            </select>
          </>
        }
      />

      {error ? <ErrorAlert message={error} onRetry={() => void load(true)} /> : null}
      {loading && !error ? <LoadingState label="Loading traces…" /> : null}

      {!loading && !error ? (
        !traces || traces.length === 0 ? (
          <EmptyState
            title="No traces in this window"
            description="Traces appear when agents act through the gateway with a traceparent header (the gateway's MCP and A2A endpoints create them)."
          />
        ) : (
          <Card>
            <CardContent>
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>Started</TableHead>
                    <TableHead>Root</TableHead>
                    <TableHead>Agents</TableHead>
                    <TableHead className="text-right">Spans</TableHead>
                    <TableHead className="text-right">Duration</TableHead>
                    <TableHead>Outcomes</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {traces.map((trace) => (
                    <TableRow key={trace.trace_id}>
                      <TableCell className="whitespace-nowrap text-sm">
                        <Link
                          to={`/gateway/traces/${trace.trace_id}`}
                          className="text-primary underline-offset-4 hover:underline"
                        >
                          {formatTime(trace.started_at)}
                        </Link>
                      </TableCell>
                      <TableCell className="text-sm">
                        {trace.root.name || trace.root.kind}
                      </TableCell>
                      <TableCell
                        className="text-muted-foreground max-w-56 truncate text-sm"
                        title={trace.agents.join(", ")}
                      >
                        {trace.agents.join(", ") || "—"}
                      </TableCell>
                      <TableCell className="text-right text-sm tabular-nums">
                        {trace.spans}
                        <span className="text-muted-foreground ml-1 text-xs">
                          ({trace.a2a_calls} a2a · {trace.tool_calls} tool · {trace.llm_calls} llm)
                        </span>
                      </TableCell>
                      <TableCell className="text-right text-sm tabular-nums">
                        {formatDuration(trace.duration_ms)}
                      </TableCell>
                      <TableCell>
                        <div className="flex flex-wrap gap-1">
                          {trace.blocked > 0 ? (
                            <Badge variant="destructive">{trace.blocked} blocked</Badge>
                          ) : null}
                          {trace.proposals > 0 ? (
                            <Badge variant="outline">{trace.proposals} proposals</Badge>
                          ) : null}
                          {trace.errors > 0 ? (
                            <Badge variant="secondary">{trace.errors} errors</Badge>
                          ) : null}
                          {trace.blocked === 0 && trace.proposals === 0 && trace.errors === 0 ? (
                            <Badge variant="secondary">clean</Badge>
                          ) : null}
                        </div>
                      </TableCell>
                    </TableRow>
                  ))}
                </TableBody>
              </Table>
            </CardContent>
          </Card>
        )
      ) : null}
    </PageContainer>
  );
}
