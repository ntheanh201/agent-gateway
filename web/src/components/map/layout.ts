import type { EdgeDecision, GraphEdge, GraphNode } from "@/lib/types";

/**
 * Layered column layout for the agent map, left → right:
 *   agents (hosted + external) | MCP servers (+ tools when expanded) | AIGW | models, direct LLM endpoints
 *
 * Readability rules:
 * - Columns spread over the available width; empty columns are dropped.
 * - Rows are ordered by the barycentre of their neighbours (a few sweeps), and nodes right of
 *   the first column sit near the nodes that call them, so most edges run nearly straight.
 * - Each node spreads its edges over its side ("ports") instead of joining them in one point.
 * - A2A edges stay inside the agent column as arcs on its left side.
 * - Tools sit indented under their server, only when the caller expands that server.
 */

export const NODE_W = 184;
export const NODE_H = 46;
export const TOOL_H = 30;
const TOOL_INDENT = 18;
const ROW_GAP = 14;
const TOOL_GAP = 6;
const TOP = 36;
/** Room on the left of the agent column for A2A arcs. */
const LEFT = 64;
const RIGHT = 20;
const MIN_COLUMN_GAP = 96;
/** Space kept clear inside a node's side before the first and after the last port. */
const PORT_PAD = 9;

export const COLUMN_KINDS: Record<number, string> = {
  0: "Agents",
  1: "MCP servers & tools",
  2: "AI Gateway (AIGW)",
  3: "Models & LLM endpoints",
};

/** Column a node kind belongs to. */
export function columnOf(kind: GraphNode["kind"]): number {
  switch (kind) {
    case "agent":
    case "external_agent":
      return 0;
    case "mcp_server":
    case "tool":
      return 1;
    case "aigw":
      return 2;
    default:
      return 3; // model, llm_endpoint
  }
}

export interface PlacedNode extends GraphNode {
  x: number;
  y: number;
  /** Logical column (0–3), whatever the drawn position. */
  column: number;
  w: number;
  h: number;
}

export interface PlacedEdge extends GraphEdge {
  path: string;
  /** True when drawn as an arc inside the agent column (A2A). */
  a2a: boolean;
  /** Midpoint for labels. */
  mx: number;
  my: number;
}

export interface MapLayout {
  nodes: PlacedNode[];
  edges: PlacedEdge[];
  width: number;
  height: number;
  columns: { x: number; label: string }[];
}

export interface LayoutOptions {
  /** Width to spread the columns over; the layout grows past it when it must. */
  width?: number;
}

const serverIdOf = (tool: GraphNode) => `server:${String(tool.meta?.server ?? "")}`;

export function layoutMap(
  nodes: GraphNode[],
  edges: GraphEdge[],
  options: LayoutOptions = {},
): MapLayout {
  const byId = new Map<string, PlacedNode>();
  for (const node of nodes) {
    const column = columnOf(node.kind);
    const tool = node.kind === "tool";
    byId.set(node.id, {
      ...node,
      x: 0,
      y: 0,
      column,
      w: tool ? NODE_W - TOOL_INDENT : NODE_W,
      h: tool ? TOOL_H : NODE_H,
    });
  }
  const usable = edges.filter((e) => byId.has(e.source) && byId.has(e.target));

  // Neighbours across columns, weighted by calls so busy routes pull hardest.
  const neighbours = new Map<string, { id: string; w: number }[]>();
  const link = (a: string, b: string, w: number) => {
    const list = neighbours.get(a) ?? [];
    list.push({ id: b, w });
    neighbours.set(a, list);
  };
  for (const e of usable) {
    if (e.source === e.target) continue;
    const w = 1 + Math.log10(1 + e.calls);
    link(e.source, e.target, w);
    link(e.target, e.source, w);
  }

  // Logical columns; tools ride with their server and are not ordered on their own.
  const columns: PlacedNode[][] = [[], [], [], []];
  const toolsOf = new Map<string, PlacedNode[]>();
  for (const node of byId.values()) {
    if (node.kind === "tool" && byId.has(serverIdOf(node))) {
      const list = toolsOf.get(serverIdOf(node)) ?? [];
      list.push(node);
      toolsOf.set(serverIdOf(node), list);
    } else {
      columns[node.column].push(node);
    }
  }
  for (const list of toolsOf.values()) list.sort((a, b) => a.label.localeCompare(b.label));

  // Initial order: external agents first, then by team and name; others by name.
  columns[0].sort(
    (a, b) =>
      Number(b.kind === "external_agent") - Number(a.kind === "external_agent") ||
      (a.team ?? "~").localeCompare(b.team ?? "~") ||
      a.label.localeCompare(b.label),
  );
  for (let c = 1; c < 4; c++) columns[c].sort((a, b) => a.label.localeCompare(b.label));

  // Barycentre sweeps: order each column by the mean rank of its neighbours elsewhere.
  const rank = new Map<string, number>();
  const rerank = () => {
    for (const column of columns) {
      column.forEach((n, i) => {
        rank.set(n.id, i / Math.max(1, column.length - 1));
        for (const t of toolsOf.get(n.id) ?? []) rank.set(t.id, rank.get(n.id) ?? 0);
      });
    }
  };
  const barycentre = (n: PlacedNode, fromColumns: Set<number>): number | null => {
    let sum = 0;
    let weight = 0;
    const own = [n, ...(toolsOf.get(n.id) ?? [])];
    for (const member of own) {
      for (const { id, w } of neighbours.get(member.id) ?? []) {
        const other = byId.get(id);
        if (!other || !fromColumns.has(other.column) || other.column === n.column) continue;
        sum += (rank.get(id) ?? 0) * w;
        weight += w;
      }
    }
    return weight > 0 ? sum / weight : null;
  };
  const sortColumn = (c: number, from: Set<number>) => {
    const current = new Map(
      columns[c].map((n, i) => [n.id, i / Math.max(1, columns[c].length - 1)]),
    );
    const key = (n: PlacedNode) => barycentre(n, from) ?? current.get(n.id) ?? 0;
    const lastKind = (n: PlacedNode) => (n.kind === "llm_endpoint" ? 1 : 0);
    columns[c].sort((a, b) => lastKind(a) - lastKind(b) || key(a) - key(b));
    rerank();
  };
  rerank();
  const all = new Set([0, 1, 2, 3]);
  for (let sweep = 0; sweep < 4; sweep++) {
    for (let c = 1; c < 4; c++) sortColumn(c, all);
    for (let c = 2; c >= 0; c--) sortColumn(c, all);
  }

  // X: spread the non-empty columns over the width.
  const present = [0, 1, 2, 3].filter((c) => columns[c].length > 0);
  const target = Math.max(options.width ?? 0, 0);
  const span = present.length > 1 ? present.length - 1 : 1;
  const gap = Math.max(MIN_COLUMN_GAP, (target - LEFT - RIGHT - NODE_W * present.length) / span);
  const columnX = new Map<number, number>();
  present.forEach((c, i) => columnX.set(c, LEFT + i * (NODE_W + gap)));
  const width = Math.max(
    target,
    LEFT + present.length * NODE_W + (present.length - 1) * gap + RIGHT,
  );

  // Y: the agent column stacks; later columns sit near what they connect to, without overlaps.
  let height = TOP;
  const centre = (n: PlacedNode) => n.y + n.h / 2;
  const blockHeight = (n: PlacedNode) => {
    const tools = toolsOf.get(n.id) ?? [];
    return n.h + tools.reduce((s, t) => s + TOOL_GAP + t.h, 0);
  };
  for (const c of present) {
    let cursor = TOP;
    for (const n of columns[c]) {
      let y = cursor;
      if (c !== 0) {
        let sum = 0;
        let weight = 0;
        for (const { id, w } of neighbours.get(n.id) ?? []) {
          const other = byId.get(id);
          if (!other || other.column >= c) continue;
          sum += centre(other) * w;
          weight += w;
        }
        if (weight > 0) y = Math.max(cursor, sum / weight - n.h / 2);
      }
      n.x = columnX.get(c) ?? 0;
      n.y = y;
      let bottom = y + n.h;
      for (const t of toolsOf.get(n.id) ?? []) {
        t.x = n.x + TOOL_INDENT;
        t.y = bottom + TOOL_GAP;
        bottom = t.y + t.h;
      }
      cursor = y + blockHeight(n) + ROW_GAP;
      height = Math.max(height, bottom);
    }
  }

  // Ports: spread a node's edges over its side, ordered by where the other end is.
  type Side = "left" | "right";
  const ports = new Map<string, { edge: GraphEdge; side: Side; other: PlacedNode }[]>();
  const addPort = (node: PlacedNode, edge: GraphEdge, side: Side, other: PlacedNode) => {
    const list = ports.get(node.id) ?? [];
    list.push({ edge, side, other });
    ports.set(node.id, list);
  };
  const crossing: { edge: GraphEdge; left: PlacedNode; right: PlacedNode }[] = [];
  for (const edge of usable) {
    const s = byId.get(edge.source) as PlacedNode;
    const t = byId.get(edge.target) as PlacedNode;
    if (s.column === t.column) continue;
    const [left, right] = s.x < t.x ? [s, t] : [t, s];
    crossing.push({ edge, left, right });
    addPort(left, edge, "right", right);
    addPort(right, edge, "left", left);
  }
  const portY = new Map<string, number>(); // `${edge.id}|${node.id}` → y
  for (const [id, list] of ports) {
    const node = byId.get(id) as PlacedNode;
    for (const side of ["left", "right"] as Side[]) {
      const mine = list
        .filter((p) => p.side === side)
        .sort((a, b) => centre(a.other) - centre(b.other));
      const room = node.h - 2 * PORT_PAD;
      mine.forEach((p, i) => {
        const y =
          mine.length === 1 ? centre(node) : node.y + PORT_PAD + (room * i) / (mine.length - 1);
        portY.set(`${p.edge.id}|${id}`, y);
      });
    }
  }

  const placed: PlacedEdge[] = [];
  for (const { edge, left, right } of crossing) {
    const x1 = left.x + left.w;
    const y1 = portY.get(`${edge.id}|${left.id}`) ?? centre(left);
    const x2 = right.x;
    const y2 = portY.get(`${edge.id}|${right.id}`) ?? centre(right);
    const dx = Math.max((x2 - x1) * 0.5, 30);
    placed.push({
      ...edge,
      path: `M ${x1} ${y1} C ${x1 + dx} ${y1}, ${x2 - dx} ${y2}, ${x2} ${y2}`,
      a2a: false,
      mx: (x1 + x2) / 2,
      my: (y1 + y2) / 2,
    });
  }
  // Same column: A2A arcs on the left of the agents; anything else (server → its tools) as a short bracket.
  const arcs = usable.filter((e) => {
    const s = byId.get(e.source) as PlacedNode;
    const t = byId.get(e.target) as PlacedNode;
    return s.column === t.column;
  });
  arcs.forEach((edge, i) => {
    const s = byId.get(edge.source) as PlacedNode;
    const t = byId.get(edge.target) as PlacedNode;
    const sy = centre(s);
    const ty = centre(t);
    if (t.kind === "tool" && s.kind === "mcp_server") {
      // Server → its tool: a bracket down the server's left edge into the indented tool.
      const x = s.x + 8;
      placed.push({
        ...edge,
        path: `M ${x} ${s.y + s.h} V ${ty} H ${t.x}`,
        a2a: false,
        // The count sits inside the tool card, at its right end.
        mx: t.x + t.w - 24,
        my: ty,
      });
      return;
    }
    if (s === t) {
      const x = s.x;
      placed.push({
        ...edge,
        path: `M ${x} ${sy - 6} C ${x - 30} ${sy - 22}, ${x - 30} ${sy + 22}, ${x} ${sy + 6}`,
        a2a: edge.kind === "a2a",
        mx: x - 24,
        my: sy,
      });
      return;
    }
    // A2A: leave from the left side, slightly offset per direction so a pair of calls reads as two arcs.
    const offset = s.y < t.y ? -5 : 5;
    const x = Math.min(s.x, t.x);
    const bulge = Math.min(LEFT - 10, 22 + Math.abs(ty - sy) / 6 + (i % 3) * 6);
    placed.push({
      ...edge,
      path: `M ${x} ${sy + offset} C ${x - bulge} ${sy + offset}, ${x - bulge} ${ty + offset}, ${x} ${ty + offset}`,
      a2a: edge.kind === "a2a",
      mx: x - bulge * 0.75,
      my: (sy + ty) / 2,
    });
  });

  return {
    nodes: [...byId.values()],
    edges: placed,
    width,
    height: height + 24,
    columns: present.map((c) => ({ x: columnX.get(c) ?? 0, label: COLUMN_KINDS[c] })),
  };
}

/** Edge width from call count, log scale: 1 call ≈ 1.5 px, 1000 calls ≈ 5.5 px. */
export function edgeWidth(calls: number): number {
  if (calls <= 0) return 1.25;
  return Math.min(6, 1.5 + Math.log10(calls) * 1.3);
}

/** Worst decision an edge saw (side panel, tests). */
export function worstDecision(edge: GraphEdge): EdgeDecision | "declared" {
  if (edge.kind === "declared") return "declared";
  if (edge.blocked > 0) return "blocked";
  if (edge.rate_limited > 0) return "rate_limited";
  if (edge.errors > 0) return "error";
  if (edge.proposals > 0) return "proposal";
  return "allowed";
}

/**
 * The outcome most calls on the edge had: the colour of the edge. "Worst decision" painted
 * nearly every busy route red after a single refusal; the share is what an operator reads.
 */
export function dominantDecision(edge: GraphEdge): EdgeDecision | "declared" {
  if (edge.kind === "declared" || !edge.governed) return "declared";
  const allowed = Math.max(0, edge.allowed - edge.proposals);
  const shares: [EdgeDecision, number][] = [
    ["blocked", edge.blocked],
    ["rate_limited", edge.rate_limited],
    ["error", edge.errors],
    ["proposal", edge.proposals],
    ["allowed", allowed],
  ];
  const best = shares.reduce((a, b) => (b[1] > a[1] ? b : a));
  return best[1] > 0 ? best[0] : "allowed";
}

export const DECISION_COLOR: Record<string, string> = {
  blocked: "#dc2626", // red-600
  rate_limited: "#ea580c", // orange-600
  proposal: "#d97706", // amber-600
  allowed: "#16a34a", // green-600
  error: "#71717a", // zinc-500
  declared: "#a1a1aa", // zinc-400
};

export const DECISION_LABEL: Record<string, string> = {
  blocked: "blocked",
  rate_limited: "rate limited",
  proposal: "proposal",
  allowed: "allowed",
  error: "errors",
  declared: "declared, not governed",
};

export function edgeColor(edge: GraphEdge): string {
  return DECISION_COLOR[dominantDecision(edge)];
}

export function formatCount(n: number): string {
  if (n >= 1_000_000) return `${(n / 1_000_000).toFixed(1)}M`;
  if (n >= 1_000) return `${(n / 1_000).toFixed(1)}k`;
  return String(n);
}
