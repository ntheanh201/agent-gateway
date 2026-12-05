import type { PlacedEdge, PlacedNode } from "./layout";
import { DECISION_COLOR, edgeColor, edgeWidth, formatCount } from "./layout";

/** Icon glyph per node kind, drawn as tiny SVG paths (no icon font in SVG). */
export const KIND_GLYPH: Record<string, string> = {
  agent:
    "M8 1.5a2 2 0 1 1 0 4 2 2 0 0 1 0-4Zm-4 6a1.5 1.5 0 0 1 1.5-1.5h5A1.5 1.5 0 0 1 12 7.5V10H8v4.5H4V7.5Z",
  external_agent:
    "M8 1.5a2 2 0 1 1 0 4 2 2 0 0 1 0-4Zm-4 6a1.5 1.5 0 0 1 1.5-1.5h5A1.5 1.5 0 0 1 12 7.5V10H9.5v4.5h-3V10H4V7.5Zm9-5 2 2-2 2",
  mcp_server: "M2 3h12v3.5H2V3Zm0 5h12v3.5H2V8Zm1 1.7h1.5M3 4.7h1.5",
  tool: "M4 2l4 4-2 2-4-4V2h2Zm5 5 4 4-1.5 1.5-4-4L9 7Z",
  aigw: "M8 2a6 6 0 1 0 0 12A6 6 0 0 0 8 2Zm0 3a3 3 0 1 1 0 6 3 3 0 0 1 0-6Z",
  model: "M8 2.5 13 5v6l-5 2.5L3 11V5l5-2.5Zm0 3.5a2 2 0 1 0 0 4 2 2 0 0 0 0-4Z",
  llm_endpoint: "M3 4h10v2H3V4Zm0 6h10v2H3v-2Z",
};

const NODE_KIND_COLOR: Record<string, string> = {
  agent: "#7c3aed", // violet-600
  external_agent: "#c026d3", // fuchsia-600
  mcp_server: "#059669", // emerald-600
  tool: "#0d9488", // teal-600
  aigw: "#4f46e5", // indigo-600
  model: "#2563eb", // blue-600
  llm_endpoint: "#64748b", // slate-500
};

const STATUS_DOT: Record<string, string> = {
  active: "#22c55e",
  pending: "#f59e0b",
  suspended: "#a1a1aa",
  revoked: "#ef4444",
  enabled: "#22c55e",
  disabled: "#a1a1aa",
  error: "#ef4444",
};

function statusColor(status?: string | null): string | null {
  if (!status) return null;
  return STATUS_DOT[status] ?? null;
}

const KIND_LABEL: Record<string, string> = {
  agent: "Agent",
  external_agent: "External agent",
  mcp_server: "MCP server",
  tool: "Tool",
  aigw: "AI Gateway",
  model: "Model",
  llm_endpoint: "Direct LLM endpoint",
};

function subtitle(node: PlacedNode, toolCount?: number): string {
  const parts: string[] = [];
  if (node.kind === "external_agent") parts.push("External");
  if (node.team) parts.push(node.team);
  if (node.kind === "mcp_server" && toolCount)
    parts.push(`${toolCount} tool${toolCount === 1 ? "" : "s"}`);
  if (parts.length === 0 && node.kind !== "tool" && node.kind !== "agent")
    parts.push(KIND_LABEL[node.kind] ?? "");
  return parts.join(" · ");
}

function truncate(text: string, max: number): string {
  return text.length > max ? `${text.slice(0, max - 1)}…` : text;
}

export function MapNode({
  node,
  dimmed,
  selected,
  toolCount,
  expanded,
  onHover,
  onClick,
}: {
  node: PlacedNode;
  dimmed: boolean;
  selected: boolean;
  /** Tools behind an MCP server; shows the expand control. */
  toolCount?: number;
  expanded?: boolean;
  onHover: (id: string | null) => void;
  onClick: (node: PlacedNode) => void;
}) {
  const color = NODE_KIND_COLOR[node.kind] ?? "#52525b";
  const dot = statusColor(node.status);
  const tool = node.kind === "tool";
  const label = node.label === "(unresolved)" ? "No matching server" : node.label;
  const sub = tool ? "" : subtitle(node, toolCount);
  const maxChars = Math.floor((node.w - 46) / 7);
  return (
    <g
      transform={`translate(${node.x}, ${node.y})`}
      opacity={dimmed ? 0.35 : 1}
      onMouseEnter={() => onHover(node.id)}
      onMouseLeave={() => onHover(null)}
      onClick={() => onClick(node)}
      className="cursor-pointer"
      data-testid={`map-node-${node.id}`}
      aria-label={label}
    >
      <rect
        width={node.w}
        height={node.h}
        rx={tool ? 6 : 8}
        fill="var(--card)"
        stroke={selected ? color : "var(--border)"}
        strokeWidth={selected ? 2 : 1}
        strokeDasharray={node.governed ? undefined : "4 3"}
      />
      {tool ? null : <rect x={0} y={8} width={3} height={node.h - 16} rx={1.5} fill={color} />}
      <g
        transform={`translate(${tool ? 9 : 12}, ${tool ? 7 : 9}) scale(${tool ? 0.85 : 1})`}
        fill={color}
      >
        <path d={KIND_GLYPH[node.kind] ?? KIND_GLYPH.agent} />
      </g>
      <text
        x={tool ? 28 : 34}
        y={tool ? node.h / 2 + 4 : sub ? 20 : node.h / 2 + 4}
        fontSize={tool ? 11.5 : 12.5}
        fontWeight={tool ? 500 : 600}
        fill="var(--foreground)"
      >
        {truncate(label, maxChars)}
      </text>
      {sub ? (
        <text x={34} y={35} fontSize={10.5} fill="var(--muted-foreground)">
          {truncate(sub, maxChars + 2)}
        </text>
      ) : null}
      {dot ? <circle cx={node.w - 11} cy={tool ? node.h / 2 : 12} r={3.5} fill={dot} /> : null}
      {toolCount ? (
        <text
          x={node.w - 11}
          y={node.h - 9}
          fontSize={11}
          textAnchor="middle"
          fill="var(--muted-foreground)"
          aria-label={expanded ? "Hide tools" : "Show tools"}
        >
          {expanded ? "▾" : "▸"}
        </text>
      ) : null}
      {!node.governed ? (
        <title>Declared by an agent owner; calls do not pass through the gateway</title>
      ) : null}
    </g>
  );
}

export function MapEdges({
  edges,
  dimmedIds,
  selectedId,
  onHover,
  onClick,
}: {
  edges: PlacedEdge[];
  /** Edge ids kept bright (the ones touching the hovered/selected node); null = all. */
  dimmedIds: Set<string> | null;
  selectedId: string | null;
  onHover: (edge: PlacedEdge | null) => void;
  onClick: (edge: PlacedEdge) => void;
}) {
  // Thin routes first, so busy ones are drawn on top.
  const ordered = [...edges].sort((a, b) => a.calls - b.calls);
  return (
    <g data-testid="map-edges">
      {ordered.map((edge) => {
        const dim = dimmedIds ? !dimmedIds.has(edge.id) : false;
        const selected = selectedId === edge.id;
        // Server → tool brackets stay thin: the server edge already shows the volume.
        const bracket = edge.path.includes(" V ");
        const width = bracket ? 1.5 : edgeWidth(edge.calls);
        const color = edgeColor(edge);
        return (
          <g key={edge.id} opacity={dim ? 0.08 : dimmedIds ? 1 : 0.7}>
            {/* Wide invisible hit area first; carries the testid for tests. */}
            <path
              d={edge.path}
              fill="none"
              stroke="transparent"
              strokeWidth={12}
              className="cursor-pointer"
              data-testid={`map-edge-${edge.id}`}
              onMouseEnter={() => onHover(edge)}
              onMouseLeave={() => onHover(null)}
              onClick={() => onClick(edge)}
            />
            <path
              d={edge.path}
              fill="none"
              stroke={color}
              strokeWidth={selected ? width + 1.5 : width}
              strokeDasharray={edge.governed ? undefined : "6 4"}
              strokeLinecap="round"
              className="pointer-events-none"
            />
          </g>
        );
      })}
    </g>
  );
}

/** Call counts of the focused edges, drawn above the nodes so cards never hide them. */
export function MapEdgeLabels({ edges, labelIds }: { edges: PlacedEdge[]; labelIds: Set<string> }) {
  return (
    <g className="pointer-events-none select-none" data-testid="map-edge-labels">
      {edges
        .filter((edge) => edge.calls > 0 && labelIds.has(edge.id))
        .map((edge) => {
          const color = edgeColor(edge);
          const text = formatCount(edge.calls);
          const w = 14 + text.length * 6;
          return (
            <g key={edge.id}>
              <rect
                x={edge.mx - w / 2}
                y={edge.my - 9}
                width={w}
                height={18}
                rx={9}
                fill="var(--card)"
                stroke={color}
                strokeWidth={1}
              />
              <text x={edge.mx} y={edge.my + 4} fontSize={10.5} textAnchor="middle" fill={color}>
                {text}
              </text>
            </g>
          );
        })}
    </g>
  );
}

/** Legend: edge colours, dash meaning and node badges. */
export function MapLegend() {
  const entries: [string, string][] = [
    [DECISION_COLOR.allowed, "allowed"],
    [DECISION_COLOR.proposal, "proposals"],
    [DECISION_COLOR.rate_limited, "rate limited"],
    [DECISION_COLOR.blocked, "blocked"],
    [DECISION_COLOR.error, "errors"],
  ];
  return (
    <div className="text-muted-foreground flex flex-wrap items-center gap-x-4 gap-y-1 text-xs">
      {entries.map(([color, label]) => (
        <span key={label} className="flex items-center gap-1">
          <svg width="18" height="6" aria-hidden>
            <line
              x1="0"
              y1="3"
              x2="18"
              y2="3"
              stroke={color}
              strokeWidth="2.5"
              strokeLinecap="round"
            />
          </svg>
          {label}
        </span>
      ))}
      <span className="flex items-center gap-1">
        <svg width="18" height="6" aria-hidden>
          <line
            x1="0"
            y1="3"
            x2="18"
            y2="3"
            stroke={DECISION_COLOR.declared}
            strokeWidth="2.5"
            strokeDasharray="5 3"
            strokeLinecap="round"
          />
        </svg>
        declared, not governed
      </span>
      <span className="flex items-center gap-1">
        <svg width="12" height="12" aria-hidden>
          <rect
            x={1}
            y={2}
            width={10}
            height={8}
            rx={2}
            fill="none"
            stroke="#a1a1aa"
            strokeDasharray="2 1.5"
          />
        </svg>
        not governed
      </span>
      <span>colour = what most calls got · width = calls</span>
    </div>
  );
}
