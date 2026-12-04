import { api } from "@/lib/api";
import type { GatewayGraph } from "@/lib/types";

export type GraphWindow = "1h" | "6h" | "24h" | "7d";

export const GRAPH_WINDOWS: { value: GraphWindow; label: string }[] = [
  { value: "1h", label: "Last hour" },
  { value: "6h", label: "Last 6 hours" },
  { value: "24h", label: "Last 24 hours" },
  { value: "7d", label: "Last 7 days" },
];

export function loadGraph(window: GraphWindow): Promise<GatewayGraph> {
  return api.get<GatewayGraph>("/api/gateway/graph", { window });
}

/** Link target for an edge: the traces list filtered to what the edge joins. */
export function edgeTraceHref(edge: { source: string; target: string; kind: string }): string {
  const agent = edge.source.startsWith("agent:") ? edge.source.slice(6) : edge.target.slice(6);
  const params = new URLSearchParams({ agent });
  if (edge.kind === "a2a") params.set("has", "a2a");
  return `/gateway/traces?${params}`;
}
