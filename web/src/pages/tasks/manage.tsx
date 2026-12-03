import { useCallback, useEffect, useRef, useState } from "react";
import { Link } from "react-router-dom";
import { Loader2, Plus, RefreshCw, Workflow } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { PageContainer, ErrorAlert } from "@/components/common/page-header";
import { TaskCard } from "@/components/tasks/task-card";
import type { TaskWithMeta } from "@/components/tasks/types";
import { api } from "@/lib/api";

function shouldReplace(previous: TaskWithMeta[], next: TaskWithMeta[]): boolean {
  if (previous.length !== next.length) return true;
  return next.some((task, index) => {
    const before = previous[index];
    if (!before || before.id !== task.id) return true;
    if (before.latest_run?.id !== task.latest_run?.id) return true;
    if (before.latest_run?.status !== task.latest_run?.status) return true;
    if (before.is_active !== task.is_active) return true;
    return false;
  });
}

export default function TasksManagePage() {
  const [tasks, setTasks] = useState<TaskWithMeta[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [refreshing, setRefreshing] = useState(false);
  const mounted = useRef(true);

  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);

  const fetchTasks = useCallback(async (options?: { silent?: boolean }) => {
    if (options?.silent) {
      setRefreshing(true);
    }
    try {
      const response = await api.get<{ tasks: TaskWithMeta[] }>("/api/tasks");
      if (!mounted.current) return;
      const next = response.tasks ?? [];
      setTasks((previous) => (shouldReplace(previous, next) ? next : previous));
      setError(null);
    } catch (caught) {
      if (!mounted.current) return;
      if (!options?.silent) {
        setError(caught instanceof Error ? caught.message : "Failed to load tasks");
      }
    } finally {
      if (mounted.current) {
        setLoading(false);
        setRefreshing(false);
      }
    }
  }, []);

  useEffect(() => {
    void fetchTasks();
  }, [fetchTasks]);

  useEffect(() => {
    let timeout: number | undefined;
    let cancelled = false;
    const poll = async () => {
      if (cancelled) return;
      try {
        const response = await api.get<{ tasks: TaskWithMeta[] }>("/api/tasks");
        if (cancelled || !mounted.current) return;
        const next = response.tasks ?? [];
        setTasks((previous) => (shouldReplace(previous, next) ? next : previous));
      } catch {
        // Background polling is best-effort.
      } finally {
        if (!cancelled) timeout = window.setTimeout(() => void poll(), 2000);
      }
    };
    timeout = window.setTimeout(() => void poll(), 2000);
    return () => {
      cancelled = true;
      if (timeout !== undefined) window.clearTimeout(timeout);
    };
  }, []);

  const handleChanged = useCallback(async () => {
    await fetchTasks({ silent: true });
  }, [fetchTasks]);

  const handleDeleted = useCallback((task: TaskWithMeta) => {
    setTasks((previous) => previous.filter((item) => item.id !== task.id));
  }, []);

  return (
    <PageContainer>
      <div className="flex flex-wrap items-start justify-between gap-4">
        <div className="space-y-1">
          <h1 className="text-2xl font-semibold tracking-tight">Manage Tasks</h1>
          <p className="text-muted-foreground text-sm">
            View and manage your automated tasks and their execution history
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <Button
            type="button"
            variant="outline"
            disabled={refreshing}
            onClick={() => void fetchTasks({ silent: true })}
          >
            {refreshing ? (
              <Loader2 className="size-4 animate-spin" />
            ) : (
              <RefreshCw className="size-4" />
            )}
            Refresh
          </Button>
          <Button asChild>
            <Link to="/tasks/create">
              <Plus className="size-4" />
              Create Task
            </Link>
          </Button>
        </div>
      </div>

      {loading && tasks.length === 0 ? (
        <div className="text-muted-foreground flex items-center justify-center gap-2 py-16 text-sm">
          <Loader2 className="size-5 animate-spin" />
          Loading tasks...
        </div>
      ) : (
        <Card>
          <CardHeader>
            <CardTitle>Your Tasks</CardTitle>
            <CardDescription>
              Manage your task configurations and view execution history
            </CardDescription>
          </CardHeader>
          <CardContent className="space-y-4">
            {error ? <ErrorAlert message={error} onRetry={() => void fetchTasks()} /> : null}

            {tasks.length === 0 && !error ? (
              <div className="flex flex-col items-center justify-center gap-3 rounded-lg border border-dashed p-10 text-center">
                <div className="bg-muted text-muted-foreground flex size-12 items-center justify-center rounded-full">
                  <Workflow className="size-6" />
                </div>
                <div className="space-y-1">
                  <h3 className="font-semibold">No tasks yet</h3>
                  <p className="text-muted-foreground text-sm">
                    Create your first automated task to get started.
                  </p>
                </div>
                <Button asChild>
                  <Link to="/tasks/create">
                    <Plus className="size-4" />
                    Create Task
                  </Link>
                </Button>
              </div>
            ) : (
              <div className="space-y-4">
                {tasks.map((task) => (
                  <TaskCard
                    key={task.id}
                    task={task}
                    onChanged={handleChanged}
                    onDeleted={handleDeleted}
                  />
                ))}
              </div>
            )}
          </CardContent>
        </Card>
      )}
    </PageContainer>
  );
}
