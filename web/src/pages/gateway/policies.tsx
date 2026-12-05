import { useCallback, useEffect, useMemo, useState } from "react";
import { FlaskConical, Plus, RefreshCw, Shield, Trash2 } from "lucide-react";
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
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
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
import { Switch } from "@/components/servers/switch";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { Textarea } from "@/components/ui/textarea";
import { CAPABILITIES, useRBAC } from "@/contexts/rbac";
import { api, ApiError } from "@/lib/api";
import { humanize, parseError } from "@/lib/utils";
import type { Agent } from "@/lib/types";
import type {
  AccessPolicy,
  AccessPolicyInput,
  PolicyHit,
  PolicyHitRecord,
  PolicyList,
  PolicyTestInput,
  PolicyTestResult,
} from "@/lib/types";

const EFFECTS: AccessPolicy["effect"][] = ["deny", "require_approval", "allow"];
const SCOPES: AccessPolicy["scope"][] = ["global", "agent", "profile", "server"];
const APPLIES: AccessPolicy["applies_to"][] = ["all", "tool", "a2a"];

/** Effect chips keep readable colours in both themes; the rest uses theme variables. */
const EFFECT_CLASS: Record<AccessPolicy["effect"], string> = {
  deny: "bg-red-100 text-red-800 dark:bg-red-900/40 dark:text-red-200",
  require_approval: "bg-amber-100 text-amber-900 dark:bg-amber-900/40 dark:text-amber-200",
  allow: "bg-green-100 text-green-800 dark:bg-green-900/40 dark:text-green-200",
};

function EffectBadge({ effect }: { effect: AccessPolicy["effect"] }) {
  return <Badge className={`border-transparent ${EFFECT_CLASS[effect]}`}>{humanize(effect)}</Badge>;
}

function ModeBadge({ mode }: { mode: AccessPolicy["mode"] }) {
  return mode === "audit" ? (
    <Badge variant="outline" title="Log only: records what it would have done.">
      log only
    </Badge>
  ) : null;
}

function ScopeLabel({ policy }: { policy: AccessPolicy }) {
  if (policy.scope === "global") return <span>Global</span>;
  return (
    <span>
      {humanize(policy.scope)}: {policy.scope_name ?? policy.scope_id}
    </span>
  );
}

interface FormState {
  name: string;
  description: string;
  scope: AccessPolicy["scope"];
  scope_id: string;
  applies_to: AccessPolicy["applies_to"];
  condition: string;
  effect: AccessPolicy["effect"];
  mode: AccessPolicy["mode"];
  priority: string;
  enabled: boolean;
}

function emptyForm(): FormState {
  return {
    name: "",
    description: "",
    scope: "global",
    scope_id: "",
    applies_to: "tool",
    condition: "",
    effect: "deny",
    mode: "enforce",
    priority: "0",
    enabled: true,
  };
}

function formFrom(p: AccessPolicy): FormState {
  return {
    name: p.name,
    description: p.description,
    scope: p.scope,
    scope_id: p.scope_id ?? "",
    applies_to: p.applies_to,
    condition: p.condition,
    effect: p.effect,
    mode: p.mode,
    priority: String(p.priority),
    enabled: p.enabled,
  };
}

const CONDITION_HELP = [
  'tool.name.startsWith("ops_") && args.region == "prod"',
  "has(args.count) && args.count > 10",
  "request.hour < 7",
  '"admin" in user.roles',
  'request.kind == "a2a" && target.team == "core"',
];

interface AgentOption {
  id: string;
  name: string;
}

/** Policies of the gateway: CEL conditions with effects, modes and a dry-run panel. */
export default function PoliciesPage() {
  const { hasCapability } = useRBAC();
  const isAdmin = hasCapability(CAPABILITIES.MANAGE_REGISTRY);
  const [list, setList] = useState<PolicyList | null>(null);
  const [error, setError] = useState("");
  const [agents, setAgents] = useState<AgentOption[]>([]);
  const [editing, setEditing] = useState<AccessPolicy | "new" | null>(null);
  const [form, setForm] = useState<FormState>(emptyForm());
  const [formError, setFormError] = useState("");
  const [busy, setBusy] = useState(false);
  const [deleting, setDeleting] = useState<AccessPolicy | null>(null);
  const [savingDefault, setSavingDefault] = useState(false);
  const [defaultError, setDefaultError] = useState("");

  const load = useCallback(async () => {
    setError("");
    try {
      setList(await api.get<PolicyList>("/api/policies"));
    } catch (err) {
      setError(parseError(err));
      setList({ policies: [], default: "legacy" });
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  useEffect(() => {
    let cancelled = false;
    api
      .get<{ agents?: Agent[] }>("/api/agents?scope=all")
      .then((data) => {
        if (cancelled) return;
        setAgents((data.agents ?? []).map((a) => ({ id: a.id, name: a.name })));
      })
      .catch(() => undefined);
    return () => {
      cancelled = true;
    };
  }, []);

  const policies = list?.policies ?? [];
  const defaultMode = list?.default ?? "legacy";

  async function saveDefault(mode: "legacy" | "deny") {
    if (mode === defaultMode) return;
    setSavingDefault(true);
    setDefaultError("");
    try {
      await api.put("/api/gateway/settings", { policy_default: mode });
      await load();
    } catch (err) {
      setDefaultError(parseError(err));
    } finally {
      setSavingDefault(false);
    }
  }

  function openNew() {
    setForm(emptyForm());
    setFormError("");
    setEditing("new");
  }

  function openEdit(p: AccessPolicy) {
    setForm(formFrom(p));
    setFormError("");
    setEditing(p);
  }

  async function save() {
    if (!editing) return;
    setFormError("");
    const name = form.name.trim();
    if (!name) return setFormError("Give the policy a name.");
    if (!form.condition.trim()) return setFormError("A condition is required.");
    if (form.scope !== "global" && !form.scope_id.trim())
      return setFormError(`Pick the ${form.scope} the policy applies to.`);
    const body: AccessPolicyInput = {
      name,
      description: form.description.trim(),
      scope: form.scope,
      applies_to: form.applies_to,
      condition: form.condition.trim(),
      effect: form.effect,
      mode: form.mode,
      priority: Number.parseInt(form.priority, 10) || 0,
      enabled: form.enabled,
    };
    if (form.scope !== "global") body.scope_id = form.scope_id.trim();
    setBusy(true);
    try {
      if (editing === "new") {
        await api.post("/api/policies", body);
      } else {
        await api.put(`/api/policies/${encodeURIComponent(editing.id)}`, body);
      }
      setEditing(null);
      await load();
    } catch (err) {
      setFormError(describeError(err));
    } finally {
      setBusy(false);
    }
  }

  async function remove() {
    if (!deleting) return;
    setBusy(true);
    setFormError("");
    try {
      await api.del(`/api/policies/${encodeURIComponent(deleting.id)}`);
      setDeleting(null);
      await load();
    } catch (err) {
      setFormError(parseError(err));
    } finally {
      setBusy(false);
    }
  }

  const scopeOptions = useMemo(
    () =>
      SCOPES.map((scope) => ({
        value: scope,
        label:
          scope === "agent"
            ? "Agent"
            : scope === "profile"
              ? "Profile"
              : scope === "server"
                ? "MCP server"
                : "Global (everything)",
      })),
    [],
  );

  return (
    <PageContainer className="max-w-6xl">
      <PageHeader
        title="Access policies"
        description="CEL rules that decide who may call which tool or agent, with which arguments. Deny wins over approval, approval over allow; calls no policy decides follow the default below."
        actions={
          <>
            <Button variant="outline" onClick={() => void load()}>
              <RefreshCw />
              Refresh
            </Button>
            <Button onClick={openNew}>
              <Plus />
              New policy
            </Button>
          </>
        }
      />

      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2">
            <Shield className="size-4" />
            Default behaviour
          </CardTitle>
          <CardDescription>What happens to a call that no policy decided.</CardDescription>
        </CardHeader>
        <CardContent className="space-y-2">
          <div className="flex flex-wrap items-center gap-4">
            <label className="flex items-center gap-2 text-sm">
              <input
                type="radio"
                name="policy-default"
                value="legacy"
                checked={defaultMode === "legacy"}
                disabled={!isAdmin || savingDefault}
                onChange={() => void saveDefault("legacy")}
              />
              Legacy: risk rules decide (reads run, writes and destructive tools need approval)
            </label>
            <label className="flex items-center gap-2 text-sm">
              <input
                type="radio"
                name="policy-default"
                value="deny"
                checked={defaultMode === "deny"}
                disabled={!isAdmin || savingDefault}
                onChange={() => void saveDefault("deny")}
              />
              Default deny: a call must match an allow policy
            </label>
          </div>
          {defaultMode === "deny" ? (
            <p className="text-destructive text-sm" role="alert">
              Default deny is on: every tool call and A2A message that no allow policy matches is
              refused, including calls from agents that used to work. Test with the dry-run panel
              before switching.
            </p>
          ) : null}
          {defaultError ? <ErrorAlert message={defaultError} /> : null}
        </CardContent>
      </Card>

      {error ? <ErrorAlert message={error} onRetry={() => void load()} /> : null}
      {!list ? (
        <LoadingState label="Loading policies…" />
      ) : policies.length === 0 ? (
        <EmptyState
          icon={Shield}
          title="No policies yet"
          description="Without policies the gateway falls back to the risk rules. Add deny, approval or allow rules for tools, arguments, users and A2A traffic."
          action={
            <Button onClick={openNew}>
              <Plus />
              New policy
            </Button>
          }
        />
      ) : (
        <Card>
          <CardContent>
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>Policy</TableHead>
                  <TableHead>Scope</TableHead>
                  <TableHead>Applies to</TableHead>
                  <TableHead>Effect</TableHead>
                  <TableHead>Condition</TableHead>
                  <TableHead className="text-right">Priority</TableHead>
                  <TableHead className="text-right">Actions</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {policies.map((p) => (
                  <TableRow key={p.id} data-testid={`policy-row-${p.name}`}>
                    <TableCell>
                      <div className="flex items-center gap-2 font-medium">
                        {p.name}
                        {!p.enabled ? <Badge variant="outline">disabled</Badge> : null}
                        <ModeBadge mode={p.mode} />
                      </div>
                      {p.description ? (
                        <p className="text-muted-foreground max-w-64 truncate text-xs">
                          {p.description}
                        </p>
                      ) : null}
                    </TableCell>
                    <TableCell className="text-sm">
                      <ScopeLabel policy={p} />
                    </TableCell>
                    <TableCell className="text-sm">{humanize(p.applies_to)}</TableCell>
                    <TableCell>
                      <EffectBadge effect={p.effect} />
                    </TableCell>
                    <TableCell>
                      <code
                        className="text-muted-foreground max-w-72 truncate text-xs"
                        title={p.condition}
                      >
                        {p.condition}
                      </code>
                    </TableCell>
                    <TableCell className="text-right tabular-nums text-sm">{p.priority}</TableCell>
                    <TableCell className="text-right">
                      {p.can_edit ? (
                        <div className="flex justify-end gap-1">
                          <Button variant="outline" size="sm" onClick={() => openEdit(p)}>
                            Edit
                          </Button>
                          <Button
                            variant="outline"
                            size="sm"
                            aria-label={`Delete ${p.name}`}
                            onClick={() => setDeleting(p)}
                          >
                            <Trash2 />
                          </Button>
                        </div>
                      ) : (
                        <span className="text-muted-foreground text-xs">managed</span>
                      )}
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          </CardContent>
        </Card>
      )}

      <PolicyTestPanel defaultMode={defaultMode} />

      {editing !== null ? (
        <Dialog open onOpenChange={(open) => !open && setEditing(null)}>
          <DialogContent className="max-w-2xl">
            <DialogHeader>
              <DialogTitle>{editing === "new" ? "New policy" : `Edit ${editing.name}`}</DialogTitle>
              <DialogDescription>
                The condition is a CEL expression over agent, user, tool, args, target and request.
                A condition that cannot be evaluated counts as matched for deny and approval, as not
                matched for allow.
              </DialogDescription>
            </DialogHeader>
            <div className="space-y-4">
              <div className="grid gap-4 sm:grid-cols-2">
                <div className="space-y-2">
                  <Label htmlFor="policy-name">Name</Label>
                  <Input
                    id="policy-name"
                    value={form.name}
                    onChange={(e) => setForm({ ...form, name: e.target.value })}
                    placeholder="no-restarts-after-hours"
                  />
                </div>
                <div className="space-y-2">
                  <Label htmlFor="policy-effect">Effect</Label>
                  <Select
                    id="policy-effect"
                    value={form.effect}
                    onChange={(e) =>
                      setForm({ ...form, effect: e.target.value as AccessPolicy["effect"] })
                    }
                  >
                    {EFFECTS.map((effect) => (
                      <option key={effect} value={effect}>
                        {humanize(effect)}
                      </option>
                    ))}
                  </Select>
                </div>
              </div>
              <div className="space-y-2">
                <Label htmlFor="policy-description">Description (optional)</Label>
                <Input
                  id="policy-description"
                  value={form.description}
                  onChange={(e) => setForm({ ...form, description: e.target.value })}
                />
              </div>
              <div className="grid gap-4 sm:grid-cols-2">
                <div className="space-y-2">
                  <Label htmlFor="policy-scope">Scope</Label>
                  <Select
                    id="policy-scope"
                    value={form.scope}
                    onChange={(e) =>
                      setForm({
                        ...form,
                        scope: e.target.value as AccessPolicy["scope"],
                        scope_id: "",
                      })
                    }
                  >
                    {scopeOptions.map((s) => (
                      <option key={s.value} value={s.value}>
                        {s.label}
                      </option>
                    ))}
                  </Select>
                </div>
                {form.scope !== "global" ? (
                  <div className="space-y-2">
                    <Label htmlFor="policy-scope-id">
                      {form.scope === "agent"
                        ? "Agent"
                        : form.scope === "profile"
                          ? "Profile"
                          : "MCP server"}
                    </Label>
                    {form.scope === "agent" ? (
                      <Select
                        id="policy-scope-id"
                        value={form.scope_id}
                        onChange={(e) => setForm({ ...form, scope_id: e.target.value })}
                      >
                        <option value="">Pick an agent…</option>
                        {agents.map((a) => (
                          <option key={a.id} value={a.id}>
                            {a.name}
                          </option>
                        ))}
                      </Select>
                    ) : (
                      <Input
                        id="policy-scope-id"
                        value={form.scope_id}
                        placeholder="UUID of the profile or server"
                        onChange={(e) => setForm({ ...form, scope_id: e.target.value })}
                      />
                    )}
                  </div>
                ) : null}
                <div className="space-y-2">
                  <Label htmlFor="policy-applies">Applies to</Label>
                  <Select
                    id="policy-applies"
                    value={form.applies_to}
                    onChange={(e) =>
                      setForm({ ...form, applies_to: e.target.value as AccessPolicy["applies_to"] })
                    }
                  >
                    {APPLIES.map((kind) => (
                      <option key={kind} value={kind}>
                        {kind === "all"
                          ? "Tool calls and A2A"
                          : kind === "tool"
                            ? "Tool calls"
                            : "A2A messages"}
                      </option>
                    ))}
                  </Select>
                </div>
                <div className="space-y-2">
                  <Label htmlFor="policy-priority">Priority (higher first)</Label>
                  <Input
                    id="policy-priority"
                    type="number"
                    value={form.priority}
                    onChange={(e) => setForm({ ...form, priority: e.target.value })}
                  />
                </div>
              </div>
              <div className="space-y-2">
                <Label htmlFor="policy-condition">Condition (CEL)</Label>
                <Textarea
                  id="policy-condition"
                  className="min-h-24 font-mono text-xs"
                  value={form.condition}
                  onChange={(e) => setForm({ ...form, condition: e.target.value })}
                  placeholder={CONDITION_HELP[0]}
                  spellCheck={false}
                />
                <ul className="text-muted-foreground space-y-0.5 text-xs">
                  {CONDITION_HELP.map((example) => (
                    <li key={example}>
                      <code>{example}</code>
                    </li>
                  ))}
                </ul>
              </div>
              <div className="flex flex-wrap items-center gap-6">
                <div className="flex items-center gap-2">
                  <Switch
                    id="policy-mode"
                    checked={form.mode === "audit"}
                    onCheckedChange={(checked) =>
                      setForm({ ...form, mode: checked ? "audit" : "enforce" })
                    }
                  />
                  <Label htmlFor="policy-mode" className="text-sm font-normal">
                    Log only (dry run: record what it would do, never block)
                  </Label>
                </div>
                <div className="flex items-center gap-2">
                  <Switch
                    id="policy-enabled"
                    checked={form.enabled}
                    onCheckedChange={(checked) => setForm({ ...form, enabled: checked })}
                  />
                  <Label htmlFor="policy-enabled" className="text-sm font-normal">
                    Enabled
                  </Label>
                </div>
              </div>
              {formError ? <ErrorAlert message={formError} /> : null}
            </div>
            <DialogFooter>
              <Button variant="outline" onClick={() => setEditing(null)} disabled={busy}>
                Cancel
              </Button>
              <Button onClick={() => void save()} disabled={busy}>
                {busy ? "Saving…" : "Save policy"}
              </Button>
            </DialogFooter>
          </DialogContent>
        </Dialog>
      ) : null}

      {deleting ? (
        <ConfirmDialog
          open
          onOpenChange={(open) => !open && setDeleting(null)}
          title={`Delete policy ${deleting.name}?`}
          description="Calls it used to decide fall back to the other policies and the default behaviour."
          confirmLabel="Delete policy"
          destructive
          onConfirm={() => remove()}
        />
      ) : null}
    </PageContainer>
  );
}

function describeError(err: unknown): string {
  if (err instanceof ApiError && err.response.data.error === "invalid_condition") {
    const line = Number(err.response.data.line) || 0;
    const column = Number(err.response.data.column) || 0;
    const at = line > 0 ? `${line}:${column > 0 ? column : 1}: ` : "";
    return `The condition does not compile: ${at}${String(err.response.data.message ?? err.message)}`;
  }
  return parseError(err);
}

/** Pick agent, user, tool and args; the API resolves the rest, like a real call. */
function PolicyTestPanel({ defaultMode }: { defaultMode: string }) {
  const [agents, setAgents] = useState<AgentOption[]>([]);
  const [agentID, setAgentID] = useState("");
  const [tool, setTool] = useState("");
  const [args, setArgs] = useState("{}");
  const [result, setResult] = useState<PolicyTestResult | null>(null);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    let cancelled = false;
    api
      .get<{ agents?: Agent[] }>("/api/agents?scope=all")
      .then((data) => {
        if (cancelled) return;
        setAgents((data.agents ?? []).map((a) => ({ id: a.id, name: a.name })));
      })
      .catch(() => undefined);
    return () => {
      cancelled = true;
    };
  }, []);

  const run = useCallback(async () => {
    setError("");
    let parsedArgs: Record<string, unknown> = {};
    const trimmed = args.trim();
    if (trimmed) {
      try {
        const value: unknown = JSON.parse(trimmed);
        if (value === null || typeof value !== "object" || Array.isArray(value)) {
          throw new Error("arguments must be a JSON object");
        }
        parsedArgs = value as Record<string, unknown>;
      } catch (err) {
        setError(err instanceof Error ? err.message : "arguments must be a JSON object");
        return;
      }
    }
    if (!tool.trim() && !agentID) {
      setError("Pick an agent or name a tool to test.");
      return;
    }
    const body: PolicyTestInput = { kind: "tool", args: parsedArgs };
    if (agentID) body.agent_id = agentID;
    if (tool.trim()) body.tool = tool.trim();
    setBusy(true);
    try {
      setResult(await api.post<PolicyTestResult>("/api/policies/test", body));
    } catch (err) {
      setError(parseError(err));
      setResult(null);
    } finally {
      setBusy(false);
    }
  }, [agentID, args, tool]);

  const decision = result?.decision;

  return (
    <Card data-testid="policy-test-panel">
      <CardHeader>
        <CardTitle className="flex items-center gap-2">
          <FlaskConical className="size-4" />
          Test a policy decision
        </CardTitle>
        <CardDescription>
          Decides one call against the stored policies without running or recording it — the dry run
          for the default-deny switch. Unsaved drafts are not included.
        </CardDescription>
      </CardHeader>
      <CardContent className="space-y-3">
        <div className="grid gap-3 sm:grid-cols-3">
          <div className="space-y-1.5">
            <Label htmlFor="test-agent">Agent</Label>
            <Select id="test-agent" value={agentID} onChange={(e) => setAgentID(e.target.value)}>
              <option value="">Unknown / unregistered</option>
              {agents.map((a) => (
                <option key={a.id} value={a.id}>
                  {a.name}
                </option>
              ))}
            </Select>
          </div>
          <div className="space-y-1.5">
            <Label htmlFor="test-tool">Tool</Label>
            <Input
              id="test-tool"
              value={tool}
              onChange={(e) => setTool(e.target.value)}
              placeholder="ops_restart_service"
            />
          </div>
          <div className="space-y-1.5">
            <Label htmlFor="test-args">Arguments (JSON)</Label>
            <Input
              id="test-args"
              value={args}
              onChange={(e) => setArgs(e.target.value)}
              placeholder='{"region": "prod"}'
              className="font-mono text-xs"
              spellCheck={false}
            />
          </div>
        </div>
        <div className="flex items-center gap-2">
          <Button onClick={() => void run()} disabled={busy}>
            {busy ? "Testing…" : "Test decision"}
          </Button>
          <span className="text-muted-foreground text-xs">
            Default for undecided calls: {defaultMode === "deny" ? "deny" : "legacy risk rules"}
          </span>
        </div>
        {error ? <ErrorAlert message={error} /> : null}
        {decision ? (
          <div className="space-y-2" data-testid="policy-test-result">
            <div className="flex flex-wrap items-center gap-2">
              <EffectBadge effect={decision.effect} />
              <span className="text-sm font-medium">{decision.reason}</span>
            </div>
            <MatchTable
              title="Matched (enforced)"
              hits={decision.matched}
              empty="No enforced policy matched."
            />
            <MatchTable
              title="Would have (log only)"
              hits={decision.audit_only}
              empty="No log-only policy matched."
            />
          </div>
        ) : null}
      </CardContent>
    </Card>
  );
}

function MatchTable({ title, hits, empty }: { title: string; hits: PolicyHit[]; empty: string }) {
  return (
    <div>
      <div className="text-muted-foreground mb-1 text-xs font-medium uppercase">{title}</div>
      {hits.length === 0 ? (
        <p className="text-muted-foreground text-sm">{empty}</p>
      ) : (
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>Policy</TableHead>
              <TableHead>Effect</TableHead>
              <TableHead>Scope</TableHead>
              <TableHead>Note</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {hits.map((hit, i) => (
              <TableRow key={`${hit.policy_id}-${i}`}>
                <TableCell className="text-sm font-medium">{hit.policy_name}</TableCell>
                <TableCell>
                  <EffectBadge effect={hit.effect} />
                </TableCell>
                <TableCell className="text-sm">{humanize(hit.scope)}</TableCell>
                <TableCell className="text-destructive text-xs">{hit.error ?? ""}</TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      )}
    </div>
  );
}

/** Recent recorded calls a policy matched, enforce or audit. */
export function PolicyHits({ policyId }: { policyId: string }) {
  const [hits, setHits] = useState<PolicyHitRecord[] | null>(null);
  const [error, setError] = useState("");

  useEffect(() => {
    let cancelled = false;
    setHits(null);
    api
      .get<{ hits?: PolicyHitRecord[] }>(`/api/policies/${encodeURIComponent(policyId)}/hits`)
      .then((data) => !cancelled && setHits(data.hits ?? []))
      .catch((err) => !cancelled && setError(parseError(err)));
    return () => {
      cancelled = true;
    };
  }, [policyId]);

  if (error) return <ErrorAlert message={error} />;
  if (!hits) return <LoadingState label="Loading hits…" />;
  if (hits.length === 0)
    return (
      <p className="text-muted-foreground text-sm">No recorded call matched this policy yet.</p>
    );
  return (
    <Table>
      <TableHeader>
        <TableRow>
          <TableHead>When</TableHead>
          <TableHead>Call</TableHead>
          <TableHead>Decision</TableHead>
          <TableHead>Effect</TableHead>
          <TableHead>Mode</TableHead>
          <TableHead>Trace</TableHead>
        </TableRow>
      </TableHeader>
      <TableBody>
        {hits.map((hit) => (
          <TableRow key={`${hit.source}-${hit.id}`}>
            <TableCell className="whitespace-nowrap text-sm">
              {new Date(hit.ts).toLocaleString()}
            </TableCell>
            <TableCell className="text-sm">
              {hit.agent_name ?? hit.agent_id ?? "unregistered"} → {hit.tool_name}
            </TableCell>
            <TableCell className="text-sm">{hit.decision}</TableCell>
            <TableCell className="text-sm">{hit.effect || "—"}</TableCell>
            <TableCell className="text-sm">{hit.mode}</TableCell>
            <TableCell className="text-sm">
              {hit.trace_id ? <code className="text-xs">{hit.trace_id.slice(0, 8)}…</code> : "—"}
            </TableCell>
          </TableRow>
        ))}
      </TableBody>
    </Table>
  );
}
