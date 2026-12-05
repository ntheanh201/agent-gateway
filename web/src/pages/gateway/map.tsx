import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { RefreshCw } from "lucide-react";
import {
  EmptyState,
  ErrorAlert,
  LoadingState,
  PageContainer,
  PageHeader,
} from "@/components/common/page-header";
import { Select } from "@/components/ui/select";
import { Checkbox } from "@/components/ui/checkbox";
import { GraphWindow, GRAPH_WINDOWS, loadGraph } from "@/components/map/graph-api";
import { MapSidePanel } from "@/components/map/map-side-panel";
import { MapEdgeLabels, MapEdges, MapLegend, MapNode } from "@/components/map/map-svg";
import { layoutMap, type PlacedEdge } from "@/components/map/layout";
import type { GatewayGraph, GraphEdge, GraphNode } from "@/lib/types";

/** Empty graph placeholder text depends on the filters. */
function EmptyMap({ governedOnly }: { governedOnly: boolean }) {
  return (
    <EmptyState
      title="Nothing on the map yet"
      description={
        governedOnly
          ? "No governed activity in this window. Turn off “only governed” to see declared routes too."
          : "Register agents and let them call tools, LLMs or each other; measured routes appear here."
      }
    />
  );
}

export default function GatewayMapPage() {
  const [window, setWindow] = useState<GraphWindow>("24h");
  const [team, setTeam] = useState("");
  const [governedOnly, setGovernedOnly] = useState(false);
  const [graph, setGraph] = useState<GatewayGraph | null>(null);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(true);
  const [hoverNodeId, setHoverNodeId] = useState<string | null>(null);
  const [hoverEdge, setHoverEdge] = useState<PlacedEdge | null>(null);
  const [selectedNode, setSelectedNode] = useState<string | null>(null);
  const [selectedEdge, setSelectedEdge] = useState<string | null>(null);
  // MCP servers whose tools are shown; collapsed by default so the map stays readable.
  const [expanded, setExpanded] = useState<Set<string>>(() => new Set());
  const frameRef = useRef<HTMLDivElement | null>(null);
  const [frameWidth, setFrameWidth] = useState(0);

  useEffect(() => {
    const el = frameRef.current;
    if (!el || typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(([entry]) =>
      setFrameWidth(Math.floor(entry.contentRect.width)),
    );
    observer.observe(el);
    return () => observer.disconnect();
  });

  const load = useCallback(async (showLoading: boolean, w: GraphWindow) => {
    if (showLoading) setLoading(true);
    setError("");
    try {
      setGraph(await loadGraph(w));
    } catch (caught) {
      setError(caught instanceof Error ? caught.message : "Failed to load the map");
    } finally {
      if (showLoading) setLoading(false);
    }
  }, []);

  useEffect(() => {
    void load(true, window);
  }, [load, window]);

  const teams = useMemo(() => {
    const set = new Set<string>();
    for (const node of graph?.nodes ?? []) if (node.team) set.add(node.team);
    return [...set].sort();
  }, [graph]);

  const toolCounts = useMemo(() => {
    const counts = new Map<string, number>();
    for (const node of graph?.nodes ?? []) {
      if (node.kind !== "tool") continue;
      const server = `server:${String(node.meta?.server ?? "")}`;
      counts.set(server, (counts.get(server) ?? 0) + 1);
    }
    return counts;
  }, [graph]);

  const layout = useMemo(() => {
    if (!graph) return null;
    let nodes: GraphNode[] = graph.nodes.filter(
      (n) => n.kind !== "tool" || expanded.has(`server:${String(n.meta?.server ?? "")}`),
    );
    const visible = new Set(nodes.map((n) => n.id));
    let edges: GraphEdge[] = graph.edges.filter(
      (e) => visible.has(e.source) && visible.has(e.target),
    );
    if (governedOnly) {
      nodes = nodes.filter((n) => n.governed);
      edges = edges.filter(
        (e) =>
          e.governed &&
          nodes.some((n) => n.id === e.source) &&
          nodes.some((n) => n.id === e.target),
      );
    }
    if (team) {
      const inTeam = new Set(nodes.filter((n) => n.team === team).map((n) => n.id));
      // Keep the team's agents and their direct neighbours.
      const keep = new Set(inTeam);
      for (const e of edges) {
        if (inTeam.has(e.source)) keep.add(e.target);
        if (inTeam.has(e.target)) keep.add(e.source);
      }
      nodes = nodes.filter((n) => keep.has(n.id));
      edges = edges.filter((e) => keep.has(e.source) && keep.has(e.target));
    }
    return layoutMap(nodes, edges, { width: frameWidth });
  }, [graph, governedOnly, team, expanded, frameWidth]);

  const layoutNodes = layout?.nodes ?? [];
  const layoutEdges = layout?.edges ?? [];
  const nodesById = useMemo(() => new Map(layoutNodes.map((n) => [n.id, n])), [layoutNodes]);

  // Hover/selection focuses: keep only edges touching the node (or the edge itself).
  const focusNodeId = hoverNodeId ?? selectedNode;
  const focusEdge = hoverEdge ?? layoutEdges.find((e) => e.id === selectedEdge) ?? null;
  const dimmedEdgeIds = useMemo(() => {
    if (focusEdge) return new Set([focusEdge.id]);
    if (!focusNodeId) return null;
    const keep = new Set<string>();
    for (const e of layoutEdges) {
      if (e.source === focusNodeId || e.target === focusNodeId) keep.add(e.id);
    }
    return keep;
  }, [focusEdge, focusNodeId, layoutEdges]);

  const touches = useCallback(
    (id: string) =>
      layoutEdges.some(
        (e) =>
          (e.source === id || e.target === id) && (dimmedEdgeIds ? dimmedEdgeIds.has(e.id) : true),
      ),
    [layoutEdges, dimmedEdgeIds],
  );

  // Call counts only where the eye is: the focused edge, or the focused node's edges.
  const labelIds = useMemo(() => {
    if (focusEdge) return new Set([focusEdge.id]);
    return dimmedEdgeIds ?? new Set<string>();
  }, [focusEdge, dimmedEdgeIds]);

  const selectedPanelNode = selectedNode ? (nodesById.get(selectedNode) ?? null) : null;
  const selectedPanelEdge = selectedEdge
    ? (layoutEdges.find((e) => e.id === selectedEdge) ?? null)
    : null;

  const clearSelection = useCallback(() => {
    setSelectedNode(null);
    setSelectedEdge(null);
  }, []);

  return (
    <PageContainer>
      <PageHeader
        title="Agent map"
        description="Who calls what: agents, the MCP servers and tools they use, the models they reach through AI Gateway, and agent-to-agent calls through the gateway. Dashed grey routes are declared by the agent owner but do not pass through the gateway."
        actions={
          <>
            <Select
              aria-label="Window"
              value={window}
              onChange={(e) => setWindow(e.target.value as GraphWindow)}
              className="h-9 w-36"
            >
              {GRAPH_WINDOWS.map((w) => (
                <option key={w.value} value={w.value}>
                  {w.label}
                </option>
              ))}
            </Select>
            <Select
              aria-label="Team filter"
              value={team}
              onChange={(e) => setTeam(e.target.value)}
              className="h-9 w-40"
            >
              <option value="">All teams</option>
              {teams.map((t) => (
                <option key={t} value={t}>
                  {t}
                </option>
              ))}
            </Select>
            <label className="flex items-center gap-2 text-sm">
              <Checkbox
                aria-label="Only governed routes"
                checked={governedOnly}
                onCheckedChange={(checked) => setGovernedOnly(checked === true)}
              />
              Only governed
            </label>
            <button
              type="button"
              className="border-input bg-background hover:bg-accent inline-flex h-9 items-center gap-2 rounded-md border px-3 text-sm"
              onClick={() => void load(false, window)}
            >
              <RefreshCw className="size-4" /> Refresh
            </button>
          </>
        }
      />

      {error ? <ErrorAlert message={error} onRetry={() => void load(true, window)} /> : null}
      {loading && !error ? <LoadingState label="Building the map…" /> : null}

      {!loading && layout ? (
        layout.nodes.length === 0 ? (
          <EmptyMap governedOnly={governedOnly} />
        ) : (
          <>
            <div className="text-muted-foreground mb-2 flex flex-wrap items-center justify-between gap-2 text-xs">
              <MapLegend />
              <span>
                {layoutNodes.length} nodes · {layoutEdges.length} routes · hover to focus, click for
                details, click an MCP server to show its tools
              </span>
            </div>
            <div className="relative">
              <div
                ref={frameRef}
                className="border-border bg-muted/30 min-w-0 overflow-x-auto rounded-lg border"
              >
                <svg
                  width={layout.width}
                  height={layout.height}
                  viewBox={`0 0 ${layout.width} ${layout.height}`}
                  role="img"
                  aria-label="Gateway map"
                  className="block"
                  data-testid="agent-map-svg"
                  onClick={(e) => {
                    if (e.target === e.currentTarget) clearSelection();
                  }}
                >
                  {layout.columns.map((column) => (
                    <text
                      key={column.x}
                      x={column.x}
                      y={22}
                      fontSize={10.5}
                      fontWeight={600}
                      letterSpacing={0.6}
                      fill="var(--muted-foreground)"
                      className="select-none uppercase"
                    >
                      {column.label}
                    </text>
                  ))}
                  <MapEdges
                    edges={layoutEdges}
                    dimmedIds={dimmedEdgeIds}
                    selectedId={selectedEdge}
                    onHover={setHoverEdge}
                    onClick={(edge) => {
                      setSelectedEdge(edge.id === selectedEdge ? null : edge.id);
                      setSelectedNode(null);
                    }}
                  />
                  {layoutNodes.map((node) => (
                    <MapNode
                      key={node.id}
                      node={node}
                      dimmed={Boolean(focusNodeId && focusNodeId !== node.id && !touches(node.id))}
                      selected={selectedNode === node.id}
                      toolCount={node.kind === "mcp_server" ? toolCounts.get(node.id) : undefined}
                      expanded={expanded.has(node.id)}
                      onHover={(id) => {
                        setHoverNodeId(id);
                        if (!id) setHoverEdge(null);
                      }}
                      onClick={(n) => {
                        if (n.kind === "mcp_server" && toolCounts.get(n.id)) {
                          setExpanded((prev) => {
                            const next = new Set(prev);
                            if (next.has(n.id)) next.delete(n.id);
                            else next.add(n.id);
                            return next;
                          });
                        }
                        setSelectedNode(n.id === selectedNode ? null : n.id);
                        setSelectedEdge(null);
                      }}
                    />
                  ))}
                  <MapEdgeLabels edges={layoutEdges} labelIds={labelIds} />
                </svg>
              </div>
              {selectedPanelNode || selectedPanelEdge ? (
                <div className="absolute top-3 right-3 z-10 max-h-[calc(100%-1.5rem)] w-80 overflow-y-auto rounded-lg shadow-lg">
                  <MapSidePanel
                    node={selectedPanelNode}
                    edge={selectedPanelEdge}
                    nodesById={nodesById}
                    onClose={clearSelection}
                  />
                </div>
              ) : null}
            </div>
          </>
        )
      ) : null}
    </PageContainer>
  );
}
