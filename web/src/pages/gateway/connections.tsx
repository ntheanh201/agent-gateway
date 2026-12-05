import { useCallback, useEffect, useState } from "react";
import { Check, Lock, Pencil, PlugZap, Plus, RefreshCw, RotateCcw, Trash2 } from "lucide-react";
import { ConfirmDialog } from "@/components/common/confirm-dialog";
import {
  EmptyState,
  ErrorAlert,
  LoadingState,
  PageContainer,
  PageHeader,
} from "@/components/common/page-header";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select } from "@/components/ui/select";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { agentError } from "@/components/agents/agent-api";
import { CopyBox } from "@/components/agents/keys-section";
import { CAPABILITIES, useRBAC } from "@/contexts/rbac";
import { api } from "@/lib/api";
import type { AigwConnection, AigwConnectionInput, AigwConnectionStatus } from "@/lib/types";

const PROVIDERS = ["litellm"] as const;

interface FormState {
  name: string;
  provider: string;
  base_url: string;
  public_base_url: string;
  master_key: string;
  default_team: string;
}

function emptyForm(): FormState {
  return {
    name: "",
    provider: "litellm",
    base_url: "",
    public_base_url: "",
    master_key: "",
    default_team: "",
  };
}

function formFrom(c: AigwConnection): FormState {
  return {
    name: c.name,
    provider: c.provider,
    base_url: c.base_url,
    public_base_url: c.public_base_url ?? "",
    master_key: "",
    default_team: c.default_team ?? "",
  };
}

/** Reachability dot; the fetched status is per row. */
function ReachableDot({ status }: { status: AigwConnectionStatus | undefined }) {
  if (!status) return <span className="text-muted-foreground text-xs">…</span>;
  return (
    <span className="flex items-center gap-1.5 text-sm" title={status.error ?? undefined}>
      <span
        aria-hidden
        className={`inline-block size-2 rounded-full ${status.reachable ? "bg-emerald-500" : "bg-red-500"}`}
      />
      {status.reachable ? "Reachable" : "Unreachable"}
    </span>
  );
}

export function AigwConnectionsPage() {
  const { hasCapability } = useRBAC();
  const isAdmin = hasCapability(CAPABILITIES.MANAGE_REGISTRY);
  const [connections, setConnections] = useState<AigwConnection[] | null>(null);
  const [statuses, setStatuses] = useState<Record<string, AigwConnectionStatus>>({});
  const [error, setError] = useState("");
  const [actionError, setActionError] = useState("");
  const [busy, setBusy] = useState(false);
  const [editing, setEditing] = useState<AigwConnection | "new" | null>(null);
  const [form, setForm] = useState<FormState>(emptyForm());
  const [deleting, setDeleting] = useState<AigwConnection | null>(null);
  const [issuedToken, setIssuedToken] = useState<string | null>(null);

  const load = useCallback(async () => {
    setError("");
    try {
      const data = await api.get<{ connections: AigwConnection[] }>("/api/aigw/connections");
      setConnections(data.connections ?? []);
    } catch (err) {
      setError(agentError(err));
      setConnections([]);
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  // Fetch statuses for rows we have not resolved yet.
  useEffect(() => {
    if (!connections) return;
    let cancelled = false;
    for (const c of connections) {
      if (statuses[c.id]) continue;
      api
        .get<AigwConnectionStatus>(`/api/aigw/connections/${encodeURIComponent(c.id)}/status`)
        .then((s) => !cancelled && setStatuses((prev) => ({ ...prev, [c.id]: s })))
        .catch(
          (err) =>
            !cancelled &&
            setStatuses((prev) => ({
              ...prev,
              [c.id]: { reachable: false, models: [], error: agentError(err) },
            })),
        );
    }
    return () => {
      cancelled = true;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [connections]);

  function openNew() {
    setForm(emptyForm());
    setActionError("");
    setEditing("new");
  }

  function openEdit(c: AigwConnection) {
    setForm(formFrom(c));
    setActionError("");
    setEditing(c);
  }

  async function save() {
    if (!editing) return;
    setActionError("");
    if (!form.name.trim()) return setActionError("Give the connection a name.");
    if (!form.base_url.trim()) return setActionError("The admin API base URL is required.");
    if (editing === "new" && !form.master_key.trim())
      return setActionError("The master key is required for a new connection.");
    const body: AigwConnectionInput = {
      name: form.name.trim(),
      provider: form.provider,
      base_url: form.base_url.trim(),
      public_base_url: form.public_base_url.trim(),
      default_team: form.default_team.trim(),
      ...(form.master_key.trim() ? { master_key: form.master_key.trim() } : {}),
    };
    setBusy(true);
    try {
      if (editing === "new") {
        await api.post("/api/aigw/connections", body);
      } else {
        await api.put(`/api/aigw/connections/${encodeURIComponent(editing.id)}`, body);
      }
      setEditing(null);
      await load();
    } catch (err) {
      setActionError(agentError(err));
    } finally {
      setBusy(false);
    }
  }

  async function test(id: string) {
    setActionError("");
    try {
      const status = await api.get<AigwConnectionStatus>(
        `/api/aigw/connections/${encodeURIComponent(id)}/status`,
      );
      setStatuses((prev) => ({ ...prev, [id]: status }));
    } catch (err) {
      setActionError(agentError(err));
    }
  }

  async function rotateToken(c: AigwConnection) {
    setActionError("");
    setBusy(true);
    try {
      const data = await api.post<{ token: string }>(
        `/api/aigw/connections/${encodeURIComponent(c.id)}/introspect-token`,
      );
      setIssuedToken(data.token);
      await load();
    } catch (err) {
      setActionError(agentError(err));
    } finally {
      setBusy(false);
    }
  }

  async function toggleEnabled(c: AigwConnection) {
    setActionError("");
    setBusy(true);
    try {
      await api.put(`/api/aigw/connections/${encodeURIComponent(c.id)}`, {
        enabled: !c.enabled,
      });
      await load();
    } catch (err) {
      setActionError(agentError(err));
    } finally {
      setBusy(false);
    }
  }

  async function destroy() {
    if (!deleting) return;
    setBusy(true);
    setActionError("");
    try {
      await api.del(`/api/aigw/connections/${encodeURIComponent(deleting.id)}`);
      setDeleting(null);
      await load();
    } catch (err) {
      setActionError(agentError(err));
    } finally {
      setBusy(false);
    }
  }

  const list = (
    <Card>
      <CardContent>
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>Connection</TableHead>
              <TableHead>Base URL</TableHead>
              <TableHead>Reachable</TableHead>
              <TableHead className="text-right">Models</TableHead>
              <TableHead className="text-right">Agents</TableHead>
              <TableHead>Introspect token</TableHead>
              <TableHead className="text-right">Actions</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {(connections ?? []).map((c) => {
              const status = statuses[c.id];
              return (
                <TableRow key={c.id} data-testid={`aigw-connection-${c.id}`}>
                  <TableCell>
                    <div className="flex items-center gap-2 font-medium">
                      {c.name}
                      {c.source === "env" ? (
                        <Badge
                          variant="outline"
                          title="Declared by server environment variables; only enabled can change."
                        >
                          <Lock aria-hidden />
                          from server env
                        </Badge>
                      ) : null}
                      {!c.enabled ? <Badge variant="outline">Disabled</Badge> : null}
                    </div>
                    <p className="text-muted-foreground text-xs">
                      {c.provider}
                      {c.default_team ? ` · team ${c.default_team}` : ""}
                    </p>
                  </TableCell>
                  <TableCell className="text-xs">{c.base_url}</TableCell>
                  <TableCell>
                    <ReachableDot status={status} />
                  </TableCell>
                  <TableCell className="text-right tabular-nums">
                    {status ? (status.models?.length ?? 0) : "…"}
                  </TableCell>
                  <TableCell className="text-right tabular-nums">{c.agents_count}</TableCell>
                  <TableCell>
                    {c.has_introspect_token ? (
                      <span className="text-muted-foreground text-xs">set</span>
                    ) : (
                      <span className="text-muted-foreground text-xs">none</span>
                    )}
                  </TableCell>
                  <TableCell className="text-right">
                    <div className="flex justify-end gap-1">
                      <Button
                        variant="outline"
                        size="sm"
                        disabled={busy}
                        onClick={() => void test(c.id)}
                      >
                        Test
                      </Button>
                      {isAdmin ? (
                        <>
                          <Button
                            variant="outline"
                            size="sm"
                            disabled={busy}
                            onClick={() => void rotateToken(c)}
                          >
                            <RotateCcw />
                            Rotate introspect token
                          </Button>
                          {c.source === "env" ? (
                            <Button
                              variant="outline"
                              size="sm"
                              disabled={busy}
                              onClick={() => void toggleEnabled(c)}
                            >
                              {c.enabled ? "Disable" : "Enable"}
                            </Button>
                          ) : (
                            <>
                              <Button
                                variant="outline"
                                size="sm"
                                disabled={busy}
                                onClick={() => openEdit(c)}
                              >
                                <Pencil />
                                Edit
                              </Button>
                              <Button
                                variant="outline"
                                size="sm"
                                disabled={busy || c.agents_count > 0}
                                title={
                                  c.agents_count > 0
                                    ? "Agents still use this connection. Move them first."
                                    : undefined
                                }
                                onClick={() => setDeleting(c)}
                              >
                                <Trash2 />
                                Delete
                              </Button>
                            </>
                          )}
                        </>
                      ) : null}
                    </div>
                  </TableCell>
                </TableRow>
              );
            })}
          </TableBody>
        </Table>
      </CardContent>
    </Card>
  );

  return (
    <PageContainer className="max-w-5xl">
      <PageHeader
        title="AIGW connections"
        description="AI Gateway endpoints agents can send LLM calls to. Keys and usage stay per agent."
        actions={
          <>
            <Button variant="outline" onClick={() => void load()}>
              <RefreshCw />
              Refresh
            </Button>
            {isAdmin ? (
              <Button onClick={openNew}>
                <Plus />
                New connection
              </Button>
            ) : null}
          </>
        }
      />

      {error ? <ErrorAlert message={error} onRetry={() => void load()} /> : null}
      {actionError ? <ErrorAlert message={actionError} /> : null}
      {!connections ? <LoadingState label="Loading connections…" /> : null}
      {connections && connections.length === 0 ? (
        <EmptyState
          icon={PlugZap}
          title="No AIGW connections"
          description="Declare an AI Gateway (for example LiteLLM) so agents can be given LLM access."
          action={
            isAdmin ? (
              <Button onClick={openNew}>
                <Plus />
                New connection
              </Button>
            ) : undefined
          }
        />
      ) : null}
      {connections && connections.length > 0 ? list : null}

      {editing !== null ? (
        <Dialog open onOpenChange={(open) => !open && setEditing(null)}>
          <DialogContent className="max-w-lg">
            <DialogHeader>
              <DialogTitle>
                {editing === "new"
                  ? "New AIGW connection"
                  : `Edit ${(editing as AigwConnection).name}`}
              </DialogTitle>
              <DialogDescription>
                The master key is stored encrypted and never shown again. The connection is tested
                before it is saved.
              </DialogDescription>
            </DialogHeader>
            <div className="space-y-4">
              <div className="space-y-2">
                <Label htmlFor="aigw-name">Name</Label>
                <Input
                  id="aigw-name"
                  value={form.name}
                  onChange={(e) => setForm({ ...form, name: e.target.value })}
                  placeholder="AIGW primary"
                />
              </div>
              <div className="space-y-2">
                <Label htmlFor="aigw-provider">Provider</Label>
                <Select
                  id="aigw-provider"
                  value={form.provider}
                  onChange={(e) => setForm({ ...form, provider: e.target.value })}
                >
                  {PROVIDERS.map((p) => (
                    <option key={p} value={p}>
                      {p}
                    </option>
                  ))}
                </Select>
              </div>
              <div className="space-y-2">
                <Label htmlFor="aigw-base-url">Admin API base URL</Label>
                <Input
                  id="aigw-base-url"
                  value={form.base_url}
                  onChange={(e) => setForm({ ...form, base_url: e.target.value })}
                  placeholder="http://127.0.0.1:8823"
                />
              </div>
              <div className="space-y-2">
                <Label htmlFor="aigw-public-url">Public base URL (what agents call)</Label>
                <Input
                  id="aigw-public-url"
                  value={form.public_base_url}
                  onChange={(e) => setForm({ ...form, public_base_url: e.target.value })}
                  placeholder="Same as the admin URL if unsure"
                />
              </div>
              <div className="space-y-2">
                <Label htmlFor="aigw-master-key">
                  Master key {editing !== "new" ? "(empty = keep current)" : ""}
                </Label>
                <Input
                  id="aigw-master-key"
                  type="password"
                  autoComplete="new-password"
                  value={form.master_key}
                  onChange={(e) => setForm({ ...form, master_key: e.target.value })}
                />
              </div>
              <div className="space-y-2">
                <Label htmlFor="aigw-team">Default team (optional)</Label>
                <Input
                  id="aigw-team"
                  value={form.default_team}
                  onChange={(e) => setForm({ ...form, default_team: e.target.value })}
                />
              </div>
              {editing && editing !== "new" && editing.source === "env" ? (
                <p className="text-muted-foreground text-xs">
                  This connection comes from server environment variables: only the master key can
                  be replaced here.
                </p>
              ) : null}
            </div>
            <DialogFooter>
              <Button variant="outline" onClick={() => setEditing(null)} disabled={busy}>
                Cancel
              </Button>
              <Button onClick={() => void save()} disabled={busy}>
                {busy ? "Saving…" : "Save connection"}
              </Button>
            </DialogFooter>
          </DialogContent>
        </Dialog>
      ) : null}

      {deleting ? (
        <ConfirmDialog
          open
          onOpenChange={(open) => !open && setDeleting(null)}
          title={`Delete connection ${deleting.name}?`}
          description="Agents can no longer be given LLM access through it. Connections still used by agents cannot be deleted."
          confirmLabel="Delete connection"
          destructive
          onConfirm={() => destroy()}
        />
      ) : null}

      {issuedToken ? (
        <Dialog open onOpenChange={(open) => !open && setIssuedToken(null)}>
          <DialogContent className="max-w-xl">
            <DialogHeader>
              <DialogTitle>Introspect token</DialogTitle>
              <DialogDescription>
                Give this token to the AI Gateway so it can validate agent keys. It is shown only
                once.
              </DialogDescription>
            </DialogHeader>
            <CopyBox label="Token value" value={issuedToken} />
            <DialogFooter>
              <Button onClick={() => setIssuedToken(null)}>
                <Check />
                Done, I saved it
              </Button>
            </DialogFooter>
          </DialogContent>
        </Dialog>
      ) : null}
    </PageContainer>
  );
}

export default AigwConnectionsPage;
