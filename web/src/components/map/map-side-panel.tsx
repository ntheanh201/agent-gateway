import { Link } from "react-router-dom";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import type { GraphEdge, GraphNode } from "@/lib/types";
import type { PlacedEdge } from "./layout";
import { DECISION_COLOR, worstDecision } from "./layout";
import { edgeTraceHref } from "./graph-api";

function Row({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div className="flex items-baseline justify-between gap-3">
      <span className="text-muted-foreground text-xs">{label}</span>
      <span className="text-right text-sm font-medium">{children}</span>
    </div>
  );
}

function counts(edge: GraphEdge) {
  return (
    <>
      <Row label="Calls">{edge.calls}</Row>
      {edge.allowed > 0 ? <Row label="Allowed">{edge.allowed}</Row> : null}
      {edge.proposals > 0 ? <Row label="Proposals">{edge.proposals}</Row> : null}
      {edge.blocked > 0 ? <Row label="Blocked">{edge.blocked}</Row> : null}
      {edge.rate_limited > 0 ? <Row label="Rate limited">{edge.rate_limited}</Row> : null}
      {edge.errors > 0 ? <Row label="Errors">{edge.errors}</Row> : null}
      {edge.p50_ms != null ? <Row label="p50 latency">{Math.round(edge.p50_ms)} ms</Row> : null}
      {edge.tokens > 0 ? <Row label="Tokens">{edge.tokens.toLocaleString()}</Row> : null}
      {edge.spend_usd > 0 ? <Row label="Spend">${edge.spend_usd.toFixed(4)}</Row> : null}
    </>
  );
}

const nodeKindLabel: Record<string, string> = {
  agent: "Hosted agent",
  external_agent: "External agent",
  mcp_server: "MCP server",
  tool: "MCP tool",
  aigw: "AIGW connection",
  model: "Model",
  llm_endpoint: "LLM endpoint",
};

const edgeKindLabel: Record<string, string> = {
  a2a: "Agent → agent (A2A)",
  mcp: "MCP tool call",
  llm: "LLM call",
  declared: "Declared route",
};

/** Details of a clicked node or edge, with a link to the traces. */
export function MapSidePanel({
  node,
  edge,
  nodesById,
  onClose,
}: {
  node: GraphNode | null;
  edge: PlacedEdge | null;
  nodesById: Map<string, GraphNode>;
  onClose: () => void;
}) {
  if (node) {
    const meta = node.meta ?? {};
    return (
      <aside
        className="bg-background border-border space-y-3 rounded-md border p-4"
        data-testid="map-side-panel"
      >
        <div className="flex items-start justify-between gap-2">
          <div>
            <div className="text-muted-foreground text-xs font-medium uppercase">
              {nodeKindLabel[node.kind] ?? node.kind}
            </div>
            <h3 className="text-base font-semibold">{node.label}</h3>
          </div>
          <Button variant="ghost" size="sm" onClick={onClose} aria-label="Close panel">
            ✕
          </Button>
        </div>
        <div className="flex flex-wrap gap-1">
          <Badge variant={node.governed ? "secondary" : "outline"}>
            {node.governed ? "governed" : "declared, not governed"}
          </Badge>
          {node.status ? <Badge variant="outline">{node.status}</Badge> : null}
          {node.team ? <Badge variant="outline">team: {node.team}</Badge> : null}
          {node.kind === "external_agent" ? <Badge variant="outline">external</Badge> : null}
        </div>
        <div className="space-y-1">
          {meta.description ? (
            <p className="text-muted-foreground text-sm">{String(meta.description)}</p>
          ) : null}
          {meta.owner_email ? <Row label="Owner">{String(meta.owner_email)}</Row> : null}
          {meta.framework ? <Row label="Framework">{String(meta.framework)}</Row> : null}
          {meta.audience ? <Row label="Audience">{String(meta.audience)}</Row> : null}
          {meta.max_risk ? <Row label="Max risk">{String(meta.max_risk)}</Row> : null}
          {meta.endpoint_url ? <Row label="Endpoint">{String(meta.endpoint_url)}</Row> : null}
          {meta.base_url ? <Row label="Base URL">{String(meta.base_url)}</Row> : null}
          {meta.endpoint ? <Row label="Endpoint">{String(meta.endpoint)}</Row> : null}
          {meta.server ? <Row label="Server">{String(meta.server)}</Row> : null}
        </div>
        {meta.agent_id ? (
          <Button asChild size="sm" variant="outline">
            <Link to={`/agents/${String(meta.agent_id)}`}>Open agent</Link>
          </Button>
        ) : null}
      </aside>
    );
  }
  if (edge) {
    const source = nodesById.get(edge.source);
    const target = nodesById.get(edge.target);
    const worst = worstDecision(edge);
    const href = edge.kind === "declared" ? null : edgeTraceHref(edge);
    return (
      <aside
        className="bg-background border-border space-y-3 rounded-md border p-4"
        data-testid="map-side-panel"
      >
        <div className="flex items-start justify-between gap-2">
          <div>
            <div className="text-muted-foreground text-xs font-medium uppercase">
              {edgeKindLabel[edge.kind] ?? edge.kind}
            </div>
            <h3 className="text-sm font-semibold">
              {source?.label ?? edge.source} → {target?.label ?? edge.target}
            </h3>
          </div>
          <Button variant="ghost" size="sm" onClick={onClose} aria-label="Close panel">
            ✕
          </Button>
        </div>
        <div className="flex flex-wrap gap-1">
          <Badge
            className="border-transparent text-white"
            style={{ backgroundColor: DECISION_COLOR[worst] }}
          >
            {edge.governed ? worst.replace("_", " ") : "declared, not governed"}
          </Badge>
          {edge.meta?.via ? <Badge variant="outline">via {String(edge.meta.via)}</Badge> : null}
          {edge.meta?.model ? <Badge variant="outline">{String(edge.meta.model)}</Badge> : null}
        </div>
        <div className="space-y-1">
          {edge.kind === "declared" ? (
            <p className="text-muted-foreground text-sm">
              The owner declared this route. Nothing is measured here: calls bypass the gateway, so
              they carry no decisions, limits or audit.
            </p>
          ) : (
            counts(edge)
          )}
          {edge.meta?.url ? <Row label="URL">{String(edge.meta.url)}</Row> : null}
        </div>
        {href ? (
          <Button asChild size="sm" variant="outline">
            <Link to={href}>View traces</Link>
          </Button>
        ) : null}
      </aside>
    );
  }
  return null;
}
