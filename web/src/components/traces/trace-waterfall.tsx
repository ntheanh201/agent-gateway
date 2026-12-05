import { Badge } from "@/components/ui/badge";
import type { GatewayTrace, TraceSpan } from "@/lib/types";
import {
  SPAN_KIND_GLYPH,
  SPAN_KIND_LABEL,
  buildSpanTree,
  decisionChipClass,
  flattenSpanTree,
  formatDuration,
} from "./span-tree";

/** Absolute time of the oldest span; everything is offset from it. */
function traceOrigin(spans: TraceSpan[]): number {
  return Math.min(...spans.map((s) => new Date(s.started_at).getTime()));
}

/** Rows of the waterfall: the span tree flattened with depths. */
export function useRows(spans: TraceSpan[]) {
  return flattenSpanTree(buildSpanTree(spans));
}

function SpanRow({
  row,
  origin,
  total,
  selected,
  onSelect,
}: {
  row: { node: { span: TraceSpan; children: unknown[] }; depth: number };
  origin: number;
  total: number;
  selected: boolean;
  onSelect: (span: TraceSpan) => void;
}) {
  const span = row.node.span;
  const start = new Date(span.started_at).getTime();
  const left = total > 0 ? ((start - origin) / total) * 100 : 0;
  const width = total > 0 ? Math.max((span.duration_ms / total) * 100, 0.5) : 1;
  const decision = span.decision ?? span.status;
  const worst =
    span.decision === "blocked" || span.decision === "rate_limited" || span.decision === "error"
      ? "border-l-red-500"
      : span.decision === "proposal"
        ? "border-l-amber-500"
        : "border-l-zinc-400";
  return (
    <tr
      className={`border-b last:border-b-0 hover:bg-muted/50 cursor-pointer ${selected ? "bg-muted" : ""}`}
      onClick={() => onSelect(span)}
      data-testid={`trace-span-${span.span_id}`}
    >
      <td className="max-w-[36ch] py-1.5 pl-2 pr-2 align-middle">
        <div className="flex items-center gap-1.5" style={{ paddingLeft: row.depth * 16 }}>
          <span aria-hidden className="w-3 text-center text-xs">
            {SPAN_KIND_GLYPH[span.kind] ?? "•"}
          </span>
          <span
            className="truncate text-xs font-medium"
            title={`${SPAN_KIND_LABEL[span.kind]}: ${span.name}`}
          >
            {span.name || SPAN_KIND_LABEL[span.kind] || span.kind}
          </span>
        </div>
        <div className="text-muted-foreground pl-[18px] text-[11px]">
          {span.caller ? `${span.caller}` : ""}
          {span.caller && span.target ? " → " : ""}
          {span.target}
          {span.kind === "agent" && span.service_name ? ` · ${span.service_name}` : ""}
        </div>
      </td>
      <td className="px-1 align-middle">
        <div className={`border-l-2 ${worst}`}>
          <div className="bg-muted relative h-4 w-full min-w-24">
            <div
              className="bg-sky-500/70 absolute inset-y-0 rounded-sm"
              style={{ left: `${left}%`, width: `${width}%` }}
              title={`${formatDuration(span.duration_ms)} at ${new Date(span.started_at).toLocaleTimeString()}`}
            />
          </div>
        </div>
      </td>
      <td className="text-muted-foreground whitespace-nowrap px-2 text-right text-xs tabular-nums">
        {formatDuration(span.duration_ms)}
      </td>
      <td className="px-2 align-middle">
        <span
          className={`inline-block rounded px-1.5 py-0.5 text-[11px] font-medium ${decisionChipClass(decision)}`}
        >
          {decision || "—"}
        </span>
        {span.risk ? (
          <Badge variant="outline" className="ml-1 uppercase">
            {span.risk}
          </Badge>
        ) : null}
      </td>
      <td className="text-muted-foreground whitespace-nowrap px-2 text-right text-xs tabular-nums">
        {span.tokens != null ? span.tokens.toLocaleString() : ""}
        {span.spend_usd != null && span.spend_usd > 0 ? (
          <span className="ml-1">${span.spend_usd.toFixed(4)}</span>
        ) : null}
      </td>
      <td className="px-2 align-middle">
        {span.findings?.length ? (
          <div className="flex flex-wrap gap-1">
            {span.findings.slice(0, 3).map((f, i) => (
              <Badge key={i} variant="outline" title={f.detail}>
                {f.kind}
                {f.count && f.count > 1 ? ` ×${f.count}` : ""}
              </Badge>
            ))}
          </div>
        ) : null}
      </td>
    </tr>
  );
}

/** Indented waterfall of one trace. Click a span for its details. */
export function TraceWaterfall({
  trace,
  selected,
  onSelect,
}: {
  trace: GatewayTrace;
  selected: string | null;
  onSelect: (span: TraceSpan) => void;
}) {
  const rows = useRows(trace.spans);
  const origin = traceOrigin(trace.spans);
  const total =
    Math.max(
      ...trace.spans.map((s) => new Date(s.started_at).getTime() + s.duration_ms),
      origin + 1,
    ) - origin;
  return (
    <div className="border-border overflow-x-auto rounded-md border" data-testid="trace-waterfall">
      <table className="w-full min-w-[720px] border-collapse text-sm">
        <thead>
          <tr className="text-muted-foreground border-b text-left text-xs uppercase">
            <th className="py-2 pl-2 font-medium">Span</th>
            <th className="px-1 font-medium">Time</th>
            <th className="px-2 text-right font-medium">Duration</th>
            <th className="px-2 font-medium">Decision</th>
            <th className="px-2 text-right font-medium">Tokens</th>
            <th className="px-2 font-medium">Findings</th>
          </tr>
        </thead>
        <tbody>
          {rows.map(({ node, depth }) => (
            <SpanRow
              key={node.span.span_id}
              row={{ node, depth }}
              origin={origin}
              total={total}
              selected={selected === node.span.span_id}
              onSelect={onSelect}
            />
          ))}
        </tbody>
      </table>
    </div>
  );
}
