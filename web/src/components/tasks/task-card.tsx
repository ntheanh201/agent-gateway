import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useNavigate } from "react-router-dom";
import {
  ChevronDown,
  ChevronRight,
  Clock,
  Loader2,
  MoreHorizontal,
  Pencil,
  Play,
  Send,
  StopCircle,
  Trash2,
  Webhook,
  Wrench,
} from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { ConfirmDialog } from "@/components/common/confirm-dialog";
import { RunDetail } from "@/components/tasks/run-timeline";
import { TaskParametersDialog } from "@/components/tasks/parameter-form";
import { WebhookDialog } from "@/components/tasks/webhook-dialog";
import { parsePromptParams } from "@/components/tasks/mustache";
import type { ParameterValues } from "@/components/tasks/parameter-form";
import type { RunWithMeta, TaskWithMeta } from "@/components/tasks/types";
import { RunStatusBadge, RunStatusIcon } from "@/components/tasks/ui";
import { api } from "@/lib/api";

function splitSlug(slug?: string | null): { username: string; taskName: string } {
  if (!slug) return { username: "", taskName: "" };
  const index = slug.indexOf("/");
  if (index === -1) return { username: slug, taskName: "" };
  return { username: slug.slice(0, index), taskName: slug.slice(index + 1) };
}

function errorMessage(caught: unknown, fallback: string): string {
  return caught instanceof Error && caught.message ? caught.message : fallback;
}

export function TaskCard({
  task,
  onChanged,
  onDeleted,
}: {
  task: TaskWithMeta;
  onChanged: () => void | Promise<void>;
  onDeleted: (task: TaskWithMeta) => void;
}) {
  const navigate = useNavigate();
  const [expanded, setExpanded] = useState(false);
  const [runs, setRuns] = useState<RunWithMeta[]>([]);
  const [runsLoading, setRunsLoading] = useState(false);
  const [runsError, setRunsError] = useState<string | null>(null);
  const [selectedRunId, setSelectedRunId] = useState<string | null>(null);
  const [selectedRun, setSelectedRun] = useState<RunWithMeta | null>(null);
  const [stopping, setStopping] = useState(false);
  const [running, setRunning] = useState(false);
  const [paramsOpen, setParamsOpen] = useState(false);
  const [webhookOpen, setWebhookOpen] = useState(false);
  const [deleteOpen, setDeleteOpen] = useState(false);
  const mounted = useRef(true);

  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);

  const fields = useMemo(
    () => parsePromptParams(task.prompt_template ?? ""),
    [task.prompt_template],
  );
  const slugParts = useMemo(() => splitSlug(task.slug), [task.slug]);

  const fetchRuns = useCallback(async () => {
    if (!task.id) return;
    setRunsLoading(true);
    setRunsError(null);
    try {
      const response = await api.get<{ runs: RunWithMeta[] }>(`/api/tasks/${task.id}/runs`, {
        limit: 20,
      });
      if (!mounted.current) return;
      const nextRuns = response.runs ?? [];
      setRuns(nextRuns);
      setSelectedRunId((current) => {
        if (current && nextRuns.some((run) => run.id === current)) return current;
        return nextRuns[0]?.id ?? null;
      });
    } catch (caught) {
      if (mounted.current) setRunsError(errorMessage(caught, "Failed to load task runs"));
    } finally {
      if (mounted.current) setRunsLoading(false);
    }
  }, [task.id]);

  useEffect(() => {
    if (expanded) void fetchRuns();
  }, [expanded, fetchRuns]);

  useEffect(() => {
    if (!selectedRunId) {
      setSelectedRun(null);
      return;
    }
    const fromList = runs.find((run) => run.id === selectedRunId) ?? null;
    if (fromList)
      setSelectedRun((previous) =>
        previous?.id === fromList.id ? { ...previous, ...fromList } : fromList,
      );
  }, [selectedRunId, runs]);

  const runDetailPath = useCallback(
    (run: RunWithMeta) =>
      `/api/runs/${encodeURIComponent(slugParts.username)}/${encodeURIComponent(slugParts.taskName)}/${encodeURIComponent(run.name)}`,
    [slugParts.username, slugParts.taskName],
  );

  const fetchRunDetail = useCallback(
    async (run: RunWithMeta) => {
      try {
        const detail = await api.get<RunWithMeta>(runDetailPath(run));
        if (!mounted.current) return;
        setSelectedRun((previous) =>
          previous?.id === detail.id ? { ...previous, ...detail } : previous,
        );
        setRuns((previous) =>
          previous.map((item) => (item.id === detail.id ? { ...item, ...detail } : item)),
        );
      } catch {
        // Keep the last known detail when polling fails.
      }
    },
    [runDetailPath],
  );

  useEffect(() => {
    if (!expanded) return;
    const interval = window.setInterval(() => {
      const activeStatuses = new Set(["running", "pending", "input_wait"]);
      if (selectedRun && activeStatuses.has(selectedRun.status)) {
        void fetchRunDetail(selectedRun);
      } else if (runs.some((run) => activeStatuses.has(run.status))) {
        void fetchRuns();
      }
    }, 2000);
    return () => window.clearInterval(interval);
  }, [expanded, selectedRun, runs, fetchRunDetail, fetchRuns]);

  const startRun = useCallback(
    async (payload?: ParameterValues): Promise<boolean> => {
      setRunning(true);
      try {
        const response = await api.post<RunWithMeta>(
          `/api/tasks/${task.id}/run`,
          payload ? { payload } : {},
        );
        if (!mounted.current) return true;
        setExpanded(true);
        setSelectedRunId(response.id);
        setSelectedRun(response);
        await onChanged();
        await fetchRuns();
        return true;
      } catch (caught) {
        window.alert(`Failed to run task: ${errorMessage(caught, "Unknown error")}`);
        return false;
      } finally {
        if (mounted.current) setRunning(false);
      }
    },
    [task.id, onChanged, fetchRuns],
  );

  const handleRunClick = () => {
    if (fields.length > 0) {
      setParamsOpen(true);
    } else {
      void startRun();
    }
  };

  const handleStop = async (run: RunWithMeta) => {
    setStopping(true);
    try {
      await api.post(`${runDetailPath(run)}/stop`);
      setRuns((previous) =>
        previous.map((item) => (item.id === run.id ? { ...item, status: "stopped" } : item)),
      );
      setSelectedRun((previous) =>
        previous?.id === run.id ? { ...previous, status: "stopped" } : previous,
      );
      await fetchRuns();
    } catch (caught) {
      window.alert(`Failed to stop run: ${errorMessage(caught, "Unknown error")}`);
    } finally {
      if (mounted.current) setStopping(false);
    }
  };

  const handleDelete = async () => {
    try {
      await api.del(`/api/tasks/${task.id}`);
      onDeleted(task);
    } catch (caught) {
      window.alert(`Failed to delete task: ${errorMessage(caught, "Unknown error")}`);
    }
  };

  const latestRun = task.latest_run;
  const totalRuns = task.total_runs ?? task.run_count ?? runs.length;
  const promptPreview =
    task.prompt_template.length > 150
      ? `${task.prompt_template.slice(0, 150)}...`
      : task.prompt_template;

  return (
    <div className="rounded-lg border">
      <div className="space-y-4 p-4">
        <div className="flex flex-wrap items-start gap-3">
          <Button
            type="button"
            variant="ghost"
            size="icon"
            aria-label={expanded ? "Collapse execution history" : "Expand execution history"}
            onClick={() => setExpanded((previous) => !previous)}
          >
            {expanded ? <ChevronDown className="size-4" /> : <ChevronRight className="size-4" />}
          </Button>

          <div className="min-w-0 flex-1 space-y-2">
            <div className="flex flex-wrap items-center gap-2">
              <h3 className="truncate text-lg font-semibold">{task.name}</h3>
              <Badge variant={task.is_active ? "default" : "outline"}>
                {task.is_active ? "Active" : "Inactive"}
              </Badge>
            </div>
            {task.slug ? (
              <code className="bg-muted text-muted-foreground block w-fit max-w-full truncate rounded px-1.5 py-0.5 text-xs">
                {task.slug}
              </code>
            ) : null}

            <div className="text-muted-foreground flex flex-wrap items-center gap-x-4 gap-y-1 text-xs">
              <span className="flex items-center gap-1">
                <Send className="size-3.5" />
                {task.default_profile_name || task.default_profile_id || "No profile"}
              </span>
              <span className="flex items-center gap-1">
                <Clock className="size-3.5" />
                {new Date(task.created_at).toLocaleDateString()}
              </span>
              <Badge variant="outline">
                {task.default_model_provider_name || task.default_provider_type || "Model"}
              </Badge>
              <span>{totalRuns} runs</span>
            </div>

            <p className="text-muted-foreground line-clamp-3 text-sm whitespace-pre-wrap">
              {promptPreview}
            </p>

            {latestRun ? (
              <div className="flex flex-wrap items-center gap-2 text-xs">
                <RunStatusIcon status={latestRun.status} />
                <RunStatusBadge status={latestRun.status} />
                {typeof latestRun.tool_calls_count === "number" ? (
                  <span className="text-muted-foreground flex items-center gap-1">
                    <Wrench className="size-3.5" />
                    {latestRun.tool_calls_count} tool calls
                  </span>
                ) : null}
              </div>
            ) : null}
          </div>

          <div className="flex flex-wrap items-center gap-2">
            <Button
              type="button"
              variant="outline"
              size="sm"
              disabled={running || !task.is_active}
              onClick={handleRunClick}
            >
              {running ? <Loader2 className="size-4 animate-spin" /> : <Play className="size-4" />}
              {running ? "Running..." : "Run"}
            </Button>
            <Button type="button" variant="outline" size="sm" onClick={() => setWebhookOpen(true)}>
              <Webhook className="size-4" />
              Webhook
            </Button>

            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button type="button" variant="ghost" size="icon" aria-label="Task actions">
                  <MoreHorizontal className="size-4" />
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end">
                <DropdownMenuItem onSelect={() => navigate(`/tasks/${task.id}/edit`)}>
                  <Pencil className="size-4" />
                  Edit Task
                </DropdownMenuItem>
                <DropdownMenuItem onSelect={() => setExpanded(true)}>
                  <Clock className="size-4" />
                  View Runs
                </DropdownMenuItem>
                <DropdownMenuItem className="text-destructive" onSelect={() => setDeleteOpen(true)}>
                  <Trash2 className="size-4" />
                  Delete
                </DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>
          </div>
        </div>
      </div>

      {expanded ? (
        <div className="space-y-4 border-t p-4">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex items-center gap-2">
              <Clock className="size-4" />
              <h4 className="text-sm font-medium">Execution History</h4>
            </div>
            {runsLoading ? <Loader2 className="text-muted-foreground size-4 animate-spin" /> : null}
          </div>

          {runsError ? (
            <div className="border-destructive/20 bg-destructive/10 text-destructive rounded-md border p-3 text-sm">
              {runsError}
            </div>
          ) : null}

          {!runsLoading && runs.length === 0 && !runsError ? (
            <p className="text-muted-foreground text-sm">
              No execution history yet. Click &quot;Run&quot; to execute this task.
            </p>
          ) : null}

          {runs.length > 0 ? (
            <div className="space-y-2">
              {runs.slice(0, 3).map((run, index) => {
                const selected = selectedRunId === run.id;
                const active = run.status === "running" || run.status === "pending";
                return (
                  <div
                    key={run.id}
                    className={`flex flex-wrap items-center gap-3 rounded-md border p-3 text-sm ${
                      selected ? "border-primary bg-primary/5" : "hover:bg-muted/40"
                    }`}
                  >
                    <button
                      type="button"
                      className="flex min-w-0 flex-1 flex-wrap items-center gap-2 text-left"
                      onClick={() => setSelectedRunId(run.id)}
                    >
                      <RunStatusIcon status={run.status} />
                      <RunStatusBadge status={run.status} />
                      <span className="truncate font-medium">
                        {run.name || `Run #${run.id.slice(-4)}`}
                      </span>
                      {index === 0 ? <Badge variant="outline">Latest</Badge> : null}
                      <span className="text-muted-foreground flex items-center gap-1 text-xs">
                        <Wrench className="size-3" />
                        {run.tool_calls_count ?? 0}
                      </span>
                      <span className="text-muted-foreground text-xs">
                        Started: {run.started_at ? new Date(run.started_at).toLocaleString() : "—"}
                      </span>
                      {run.completed_at ? (
                        <span className="text-muted-foreground text-xs">
                          • Completed: {new Date(run.completed_at).toLocaleString()}
                        </span>
                      ) : active ? (
                        <span className="text-primary text-xs">• Running...</span>
                      ) : null}
                    </button>
                    {active ? (
                      <Button
                        type="button"
                        variant="outline"
                        size="sm"
                        disabled={stopping}
                        onClick={(event) => {
                          event.stopPropagation();
                          void handleStop(run);
                        }}
                      >
                        {stopping ? (
                          <Loader2 className="size-4 animate-spin" />
                        ) : (
                          <StopCircle className="size-4" />
                        )}
                        Stop
                      </Button>
                    ) : null}
                  </div>
                );
              })}
              {runs.length > 3 ? (
                <p className="text-muted-foreground text-xs">
                  Showing latest 3 of {totalRuns} runs
                </p>
              ) : null}
            </div>
          ) : null}

          {selectedRun ? (
            <div className="border-l-2 pl-4">
              <RunDetail
                run={selectedRun}
                stopping={stopping}
                onStop={() => void handleStop(selectedRun)}
              />
            </div>
          ) : null}
        </div>
      ) : null}

      <TaskParametersDialog
        open={paramsOpen}
        onOpenChange={setParamsOpen}
        taskName={task.name}
        fields={fields}
        onRun={async (payload) => {
          const started = await startRun(payload);
          if (!started) throw new Error("Failed to run task");
        }}
      />

      <WebhookDialog open={webhookOpen} onOpenChange={setWebhookOpen} task={task} fields={fields} />

      <ConfirmDialog
        open={deleteOpen}
        onOpenChange={setDeleteOpen}
        title="Delete Task"
        description={`Are you sure you want to delete the task "${task.name}"? This action cannot be undone.`}
        confirmLabel="Delete"
        destructive
        onConfirm={handleDelete}
      />
    </div>
  );
}
