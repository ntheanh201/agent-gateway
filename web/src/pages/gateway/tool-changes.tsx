import { useCallback, useEffect, useState } from "react";
import { Check, RefreshCw, X } from "lucide-react";
import {
  EmptyState,
  ErrorAlert,
  LoadingState,
  PageContainer,
  PageHeader,
} from "@/components/common/page-header";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { CAPABILITIES, useRBAC } from "@/contexts/rbac";
import { api } from "@/lib/api";
import { formatDateTime, humanize, parseError } from "@/lib/utils";
import type { ToolChange } from "@/lib/types";

/** One changed field between the approved and the served tool definition. */
function DefinitionDiff({ change }: { change: ToolChange }) {
  const before = change.previous;
  const after = change.current;
  const fields: { label: string; old: string; current: string }[] = [];
  const text = (v: unknown) =>
    v == null ? "" : typeof v === "string" ? v : JSON.stringify(v, null, 2);
  if (before || after) {
    fields.push(
      { label: "Name", old: text(before?.name), current: text(after?.name) },
      { label: "Description", old: text(before?.description), current: text(after?.description) },
      {
        label: "Input schema",
        old: text(before?.input_schema),
        current: text(after?.input_schema),
      },
    );
  }
  return (
    <div className="space-y-2" data-testid="tool-change-diff">
      {fields.map((field) => {
        const changed = field.old !== field.current;
        return (
          <div key={field.label}>
            <div className="text-muted-foreground text-xs font-medium uppercase">
              {field.label}
              {changed ? (
                <Badge variant="destructive" className="ml-2">
                  changed
                </Badge>
              ) : null}
            </div>
            <div className="mt-1 grid gap-2 md:grid-cols-2">
              <div className="rounded-md border border-red-200 bg-red-50 p-2 dark:border-red-900/50 dark:bg-red-950/30">
                <p className="text-xs font-medium text-red-700 dark:text-red-300">Approved</p>
                <pre className="mt-1 max-h-40 overflow-auto text-xs break-words whitespace-pre-wrap">
                  {field.old || "—"}
                </pre>
              </div>
              <div className="rounded-md border border-green-200 bg-green-50 p-2 dark:border-green-900/50 dark:bg-green-950/30">
                <p className="text-xs font-medium text-green-700 dark:text-green-300">Served now</p>
                <pre className="mt-1 max-h-40 overflow-auto text-xs break-words whitespace-pre-wrap">
                  {field.current || "—"}
                </pre>
              </div>
            </div>
          </div>
        );
      })}
    </div>
  );
}

/** Review queue of upstream tools whose definition changed (tool pinning). */
export default function ToolChangesPage() {
  const { hasCapability } = useRBAC();
  const isAdmin = hasCapability(CAPABILITIES.MANAGE_REGISTRY);
  const [changes, setChanges] = useState<ToolChange[] | null>(null);
  const [showAll, setShowAll] = useState(false);
  const [expanded, setExpanded] = useState<string | null>(null);
  const [error, setError] = useState("");
  const [actionError, setActionError] = useState("");
  const [busy, setBusy] = useState(false);

  const load = useCallback(async () => {
    setError("");
    try {
      const data = await api.get<{ changes: ToolChange[] }>("/api/tool-changes", {
        state: showAll ? "all" : "changed",
      });
      setChanges(data.changes ?? []);
    } catch (err) {
      setError(parseError(err));
      setChanges([]);
    }
  }, [showAll]);

  useEffect(() => {
    void load();
  }, [load]);

  async function decide(change: ToolChange, decision: "approve" | "reject") {
    setBusy(true);
    setActionError("");
    try {
      await api.post(`/api/tool-changes/${encodeURIComponent(change.id)}/${decision}`);
      await load();
    } catch (err) {
      setActionError(parseError(err));
    } finally {
      setBusy(false);
    }
  }

  return (
    <PageContainer className="max-w-5xl">
      <PageHeader
        title="Tool changes"
        description="A changed tool is hidden from agents and refused at call time until a registry manager re-approves it. The description and input schema of the approved definition were pinned when the tool was first seen."
        actions={
          <>
            <label className="flex items-center gap-2 text-sm">
              <input
                type="checkbox"
                checked={showAll}
                onChange={(e) => setShowAll(e.target.checked)}
                aria-label="Show decided changes too"
              />
              Show decided
            </label>
            <Button variant="outline" onClick={() => void load()}>
              <RefreshCw />
              Refresh
            </Button>
          </>
        }
      />

      {error ? <ErrorAlert message={error} onRetry={() => void load()} /> : null}
      {actionError ? <ErrorAlert message={actionError} /> : null}
      {!changes ? (
        <LoadingState label="Loading tool changes…" />
      ) : changes.length === 0 ? (
        <EmptyState
          title={showAll ? "No tool changes recorded" : "No tool is waiting for re-approval"}
          description="Every upstream tool is pinned by the hash of its name, description and input schema. When a server serves a different definition, the change shows up here."
        />
      ) : (
        changes.map((change) => (
          <Card key={change.id} data-testid={`tool-change-${change.tool_name}`}>
            <CardHeader>
              <CardTitle className="flex flex-wrap items-center gap-2 text-base">
                <code>{change.tool_name}</code>
                <span className="text-muted-foreground text-sm">on {change.server_name}</span>
                {change.state === "changed" ? (
                  <Badge variant="destructive">waiting for re-approval</Badge>
                ) : change.approved_at ? (
                  <Badge variant="secondary">re-approved</Badge>
                ) : (
                  <Badge variant="outline">{humanize(change.state)}</Badge>
                )}
              </CardTitle>
              <CardDescription>
                First seen {formatDateTime(change.first_seen_at)}
                {change.changed_at ? ` · changed ${formatDateTime(change.changed_at)}` : ""}
              </CardDescription>
            </CardHeader>
            <CardContent className="space-y-3">
              {expanded === change.id ? (
                <DefinitionDiff change={change} />
              ) : (
                <Button
                  variant="outline"
                  size="sm"
                  aria-expanded={expanded === change.id}
                  onClick={() => setExpanded(expanded === change.id ? null : change.id)}
                >
                  {expanded === change.id ? "Hide diff" : "Show old vs new"}
                </Button>
              )}
              {change.state === "changed" && isAdmin ? (
                <div className="flex gap-2">
                  <Button size="sm" disabled={busy} onClick={() => void decide(change, "approve")}>
                    <Check />
                    Approve change
                  </Button>
                  <Button
                    size="sm"
                    variant="outline"
                    disabled={busy}
                    onClick={() => void decide(change, "reject")}
                  >
                    <X />
                    Reject change
                  </Button>
                </div>
              ) : null}
              {change.state === "changed" && !isAdmin ? (
                <p className="text-muted-foreground text-sm">
                  A registry manager decides this change.
                </p>
              ) : null}
            </CardContent>
          </Card>
        ))
      )}

      {!changes || changes.length === 0 ? null : (
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>Tool</TableHead>
              <TableHead>Server</TableHead>
              <TableHead>State</TableHead>
              <TableHead>Changed</TableHead>
              <TableHead />
            </TableRow>
          </TableHeader>
          <TableBody>
            {changes.map((change) => (
              <TableRow key={`row-${change.id}`}>
                <TableCell className="font-medium">
                  <code className="text-sm">{change.tool_name}</code>
                </TableCell>
                <TableCell className="text-sm">{change.server_name}</TableCell>
                <TableCell>
                  {change.state === "changed" ? (
                    <Badge variant="destructive">changed</Badge>
                  ) : (
                    <Badge variant="secondary">ok</Badge>
                  )}
                </TableCell>
                <TableCell className="text-muted-foreground text-sm">
                  {change.changed_at ? formatDateTime(change.changed_at) : "—"}
                </TableCell>
                <TableCell className="text-right">
                  <Button
                    variant="outline"
                    size="sm"
                    onClick={() => setExpanded(expanded === change.id ? null : change.id)}
                  >
                    Diff
                  </Button>
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      )}
    </PageContainer>
  );
}
