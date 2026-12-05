import { useState } from "react";
import { Link, useParams } from "react-router-dom";
import type { GatewayTrace, TraceSpan } from "@/lib/types";
import { TraceWaterfall } from "@/components/traces/trace-waterfall";
import { SPAN_KIND_LABEL, formatDuration } from "@/components/traces/span-tree";
import {
  ErrorAlert,
  LoadingState,
  PageContainer,
  PageHeader,
} from "@/components/common/page-header";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { usePolled } from "@/components/gateway/proposals";

function Field({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div>
      <div className="text-muted-foreground text-xs font-medium uppercase">{label}</div>
      <div className="mt-0.5 text-sm">{children}</div>
    </div>
  );
}

const REF_LINK: Record<string, (id: string) => string> = {
  proposal: (id) => `/approvals/${id}`,
  gateway_event: (id) => `/gateway?event=${id}`,
};

function refLink(type: string, id: string): { to: string; label: string } | null {
  const make = REF_LINK[type];
  if (!make) return null;
  return { to: make(id), label: type === "proposal" ? "Open approval" : "View event" };
}

/** Details of one clicked span. */
function SpanDetails({ span }: { span: TraceSpan }) {
  const link = refLink(span.ref.type, span.ref.id);
  return (
    <Card data-testid="span-details">
      <CardHeader>
        <CardTitle className="text-base">
          {SPAN_KIND_LABEL[span.kind] ?? span.kind}: {span.name}
        </CardTitle>
        {span.caller || span.target ? (
          <CardDescription>
            {span.caller}
            {span.caller && span.target ? " → " : ""}
            {span.target}
          </CardDescription>
        ) : null}
      </CardHeader>
      <CardContent className="space-y-3">
        <div className="grid grid-cols-2 gap-3 md:grid-cols-4">
          <Field label="Span">{span.span_id.slice(0, 16)}</Field>
          <Field label="Duration">{formatDuration(span.duration_ms)}</Field>
          <Field label="Started">{new Date(span.started_at).toLocaleTimeString()}</Field>
          <Field label="Status">{span.status}</Field>
          {span.decision ? <Field label="Decision">{span.decision}</Field> : null}
          {span.risk ? <Field label="Risk">{span.risk}</Field> : null}
          {span.tokens != null ? (
            <Field label="Tokens">{span.tokens.toLocaleString()}</Field>
          ) : null}
          {span.spend_usd != null ? (
            <Field label="Spend">${span.spend_usd.toFixed(4)}</Field>
          ) : null}
          {span.kind === "agent" && span.service_name ? (
            <Field label="Service">{span.service_name}</Field>
          ) : null}
          <Field label="Record">{span.ref.type}</Field>
        </div>
        {span.findings?.length ? (
          <div>
            <div className="text-muted-foreground mb-1 text-xs font-medium uppercase">Findings</div>
            <ul className="space-y-1">
              {span.findings.map((f, i) => (
                <li key={i} className="text-sm">
                  <Badge variant="outline" className="mr-2">
                    {f.kind}
                    {f.count && f.count > 1 ? ` ×${f.count}` : ""}
                  </Badge>
                  {f.detail}
                </li>
              ))}
            </ul>
          </div>
        ) : null}
        {link ? (
          <Button asChild size="sm" variant="outline">
            <Link to={link.to}>{link.label}</Link>
          </Button>
        ) : null}
      </CardContent>
    </Card>
  );
}

export default function TraceDetailPage() {
  const { traceId = "" } = useParams<{ traceId: string }>();
  const { data, error, reload } = usePolled<GatewayTrace>(
    `/api/gateway/traces/${encodeURIComponent(traceId)}`,
  );
  const [selected, setSelected] = useState<TraceSpan | null>(null);

  return (
    <PageContainer className="max-w-6xl">
      <PageHeader
        title={`Trace ${traceId.slice(0, 8)}…`}
        description="Waterfall of every span the gateway recorded for this piece of work, in time order."
        actions={
          <Button variant="outline" asChild>
            <Link to="/gateway/traces">All traces</Link>
          </Button>
        }
      />

      {error ? <ErrorAlert message={error} onRetry={() => void reload()} /> : null}
      {!data && !error ? <LoadingState label="Loading trace…" /> : null}

      {data ? (
        data.spans.length === 0 ? (
          <ErrorAlert message="This trace has no spans you may see." />
        ) : (
          <div className="space-y-4">
            <TraceWaterfall
              trace={data}
              selected={selected?.span_id ?? null}
              onSelect={setSelected}
            />
            {selected ? <SpanDetails span={selected} /> : null}
          </div>
        )
      ) : null}
    </PageContainer>
  );
}
