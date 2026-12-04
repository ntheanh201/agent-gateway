import type { TraceSpan } from "@/lib/types";

/**
 * Indented span tree from a flat span list ordered by start time.
 * Spans whose parent is missing (the caller's own span, or one this viewer
 * cannot see) become roots, as the backend documents.
 */
export interface SpanNode {
  span: TraceSpan;
  children: SpanNode[];
}

export function buildSpanTree(spans: TraceSpan[]): SpanNode[] {
  const byId = new Map<string, SpanNode>();
  for (const span of spans) byId.set(span.span_id, { span, children: [] });
  const roots: SpanNode[] = [];
  for (const span of spans) {
    const node = byId.get(span.span_id);
    if (!node) continue;
    const parent = span.parent_span_id ? byId.get(span.parent_span_id) : undefined;
    if (parent && parent !== node) parent.children.push(node);
    else roots.push(node);
  }
  return roots;
}

/** Flatten a tree to rows with a depth, keeping start order per level. */
export function flattenSpanTree(roots: SpanNode[]): { node: SpanNode; depth: number }[] {
  const rows: { node: SpanNode; depth: number }[] = [];
  const walk = (nodes: SpanNode[], depth: number) => {
    for (const node of nodes) {
      rows.push({ node, depth });
      walk(node.children, depth + 1);
    }
  };
  walk(roots, 0);
  return rows;
}

export const SPAN_KIND_GLYPH: Record<string, string> = {
  a2a: "⇄",
  tool: "⚒",
  proposal: "✋",
  approval: "✓",
  execution: "▶",
  llm: "✦",
  agent: "🤖",
};

export const SPAN_KIND_LABEL: Record<string, string> = {
  a2a: "A2A call",
  tool: "Tool call",
  proposal: "Proposal",
  approval: "Approval",
  execution: "Execution",
  llm: "LLM call",
  agent: "Agent span",
};

export const DECISION_CHIP: Record<string, string> = {
  allowed: "bg-green-100 text-green-800 dark:bg-green-900/40 dark:text-green-200",
  executed: "bg-green-100 text-green-800 dark:bg-green-900/40 dark:text-green-200",
  approved: "bg-sky-100 text-sky-900 dark:bg-sky-900/40 dark:text-sky-200",
  success: "bg-green-100 text-green-800 dark:bg-green-900/40 dark:text-green-200",
  proposal: "bg-amber-100 text-amber-900 dark:bg-amber-900/40 dark:text-amber-200",
  pending: "bg-amber-100 text-amber-900 dark:bg-amber-900/40 dark:text-amber-200",
  blocked: "bg-red-100 text-red-800 dark:bg-red-900/40 dark:text-red-200",
  rejected: "bg-red-100 text-red-800 dark:bg-red-900/40 dark:text-red-200",
  rate_limited: "bg-orange-100 text-orange-900 dark:bg-orange-900/40 dark:text-orange-200",
  error: "bg-zinc-100 text-zinc-800 dark:bg-zinc-800 dark:text-zinc-200",
  failure: "bg-red-100 text-red-800 dark:bg-red-900/40 dark:text-red-200",
  expired: "bg-zinc-100 text-zinc-800 dark:bg-zinc-800 dark:text-zinc-200",
};

export function decisionChipClass(decision?: string | null): string {
  if (!decision) return "bg-zinc-100 text-zinc-800 dark:bg-zinc-800 dark:text-zinc-200";
  return DECISION_CHIP[decision] ?? "bg-zinc-100 text-zinc-800 dark:bg-zinc-800 dark:text-zinc-200";
}

export function formatDuration(ms: number): string {
  if (ms >= 60_000) return `${(ms / 60_000).toFixed(1)} min`;
  if (ms >= 1000) return `${(ms / 1000).toFixed(2)} s`;
  return `${ms} ms`;
}
