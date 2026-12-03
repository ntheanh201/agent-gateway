import { Bot, Clock, Loader2, StopCircle, User, Wrench, WrenchIcon } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import type { InferenceTurn } from "@/lib/types";
import type { RunWithMeta } from "@/components/tasks/types";
import { RunStatusBadge, RunStatusIcon } from "@/components/tasks/ui";

function formatTimestamp(value?: string | null): string {
  if (!value) return "—";
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return "—";
  return date.toLocaleString();
}

function turnIcon(type: InferenceTurn["type"]) {
  switch (type) {
    case "user":
      return User;
    case "assistant":
      return Bot;
    case "tool_call":
      return Wrench;
    case "tool_response":
      return WrenchIcon;
    default:
      return Clock;
  }
}

function TurnRow({ turn }: { turn: InferenceTurn }) {
  const Icon = turnIcon(turn.type);
  return (
    <div className="flex gap-3">
      <div className="bg-muted text-muted-foreground flex size-7 shrink-0 items-center justify-center rounded-full">
        <Icon className="size-3.5" />
      </div>
      <div className="min-w-0 flex-1 space-y-1">
        <div className="flex flex-wrap items-center gap-2">
          <span className="text-xs font-medium capitalize">{turn.type.replace("_", " ")}</span>
          <span className="text-muted-foreground text-xs">{formatTimestamp(turn.timestamp)}</span>
        </div>
        <p className="text-sm break-words whitespace-pre-wrap">{turn.content}</p>
        {turn.tool_call ? (
          <div className="bg-muted/50 space-y-2 rounded-md p-2">
            <p className="font-mono text-xs font-medium">{turn.tool_call.name}</p>
            <div className="grid gap-2 md:grid-cols-2">
              <div>
                <p className="text-muted-foreground text-[11px] font-medium uppercase">Input</p>
                <pre className="max-h-40 overflow-auto font-mono text-xs whitespace-pre-wrap">
                  {turn.tool_call.input || "—"}
                </pre>
              </div>
              <div>
                <p className="text-muted-foreground text-[11px] font-medium uppercase">Output</p>
                <pre className="max-h-40 overflow-auto font-mono text-xs whitespace-pre-wrap">
                  {turn.tool_call.output || "—"}
                </pre>
              </div>
            </div>
          </div>
        ) : null}
      </div>
    </div>
  );
}

export function RunDetail({
  run,
  stopping,
  onStop,
}: {
  run: RunWithMeta;
  stopping?: boolean;
  onStop?: () => void;
}) {
  const stoppable =
    run.status === "running" || run.status === "pending" || run.status === "input_wait";
  const turns = run.inference_turns ?? [];

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex flex-wrap items-center gap-2">
          <RunStatusIcon status={run.status} />
          <RunStatusBadge status={run.status} />
          <span className="text-muted-foreground text-xs">
            Started: {formatTimestamp(run.started_at)}
          </span>
          {run.completed_at ? (
            <span className="text-muted-foreground text-xs">
              Completed: {formatTimestamp(run.completed_at)}
            </span>
          ) : run.status === "running" ? (
            <span className="text-primary flex items-center gap-1 text-xs">
              <Loader2 className="size-3 animate-spin" />
              Running...
            </span>
          ) : null}
          <Badge variant="outline">
            <Wrench className="size-3" />
            {run.tool_calls_count ?? 0} tool calls
          </Badge>
          {run.profile_name ? <Badge variant="secondary">{run.profile_name}</Badge> : null}
          {run.model_provider_name ? (
            <Badge variant="outline">{run.model_provider_name}</Badge>
          ) : null}
        </div>
        {stoppable && onStop ? (
          <Button variant="outline" size="sm" disabled={stopping} onClick={onStop}>
            {stopping ? (
              <Loader2 className="size-4 animate-spin" />
            ) : (
              <StopCircle className="size-4" />
            )}
            Stop
          </Button>
        ) : null}
      </div>

      <div className="space-y-2">
        <p className="text-sm font-medium">Run Payload</p>
        <pre className="bg-muted/50 max-h-40 overflow-auto rounded-md p-3 font-mono text-xs whitespace-pre-wrap">
          {JSON.stringify(run.payload ?? {}, null, 2)}
        </pre>
      </div>

      <div className="space-y-2">
        <p className="text-sm font-medium">Run Output</p>
        {run.output ? (
          <pre className="bg-muted/50 max-h-64 overflow-auto rounded-md p-3 font-mono text-xs whitespace-pre-wrap">
            {run.output}
          </pre>
        ) : (
          <p className="text-muted-foreground text-sm">No output available yet.</p>
        )}
      </div>

      <div className="space-y-3">
        <p className="text-sm font-medium">Inference Turns</p>
        {turns.length === 0 ? (
          <p className="text-muted-foreground text-sm">No inference turns recorded yet.</p>
        ) : (
          <div className="space-y-4 border-l pl-4">
            {turns.map((turn) => (
              <TurnRow key={turn.id} turn={turn} />
            ))}
          </div>
        )}
      </div>
    </div>
  );
}
