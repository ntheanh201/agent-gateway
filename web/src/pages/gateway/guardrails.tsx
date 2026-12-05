import { useCallback, useEffect, useState } from "react";
import { FlaskConical, Plus, RefreshCw, ShieldCheck, Trash2 } from "lucide-react";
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
import { api } from "@/lib/api";
import { humanize, parseError } from "@/lib/utils";
import type {
  GuardrailPhase,
  GuardrailProvider,
  GuardrailProviderInput,
  GuardrailTestResult,
} from "@/lib/types";

const PHASES: { value: GuardrailPhase; label: string }[] = [
  { value: "tool_request", label: "Tool request (arguments)" },
  { value: "tool_response", label: "Tool result" },
  { value: "a2a_request", label: "A2A message sent" },
  { value: "a2a_response", label: "A2A reply received" },
];

const ACTION_CLASS: Record<GuardrailTestResult["action"], string> = {
  allow: "bg-green-100 text-green-800 dark:bg-green-900/40 dark:text-green-200",
  flag: "bg-amber-100 text-amber-900 dark:bg-amber-900/40 dark:text-amber-200",
  redact: "bg-sky-100 text-sky-900 dark:bg-sky-900/40 dark:text-sky-200",
  block: "bg-red-100 text-red-800 dark:bg-red-900/40 dark:text-red-200",
};

interface FormState {
  name: string;
  kind: GuardrailProvider["kind"];
  url: string;
  token: string;
  header: string;
  username: string;
  phases: GuardrailPhase[];
  action: GuardrailProvider["action"];
  timeout_ms: string;
  fail_mode: GuardrailProvider["fail_mode"];
  enabled: boolean;
  order: string;
}

function emptyForm(): FormState {
  return {
    name: "",
    kind: "webhook",
    url: "",
    token: "",
    header: "",
    username: "",
    phases: ["tool_response"],
    action: "flag",
    timeout_ms: "3000",
    fail_mode: "open",
    enabled: true,
    order: "0",
  };
}

function formFrom(p: GuardrailProvider): FormState {
  return {
    name: p.name,
    kind: p.kind,
    url: p.url,
    token: "",
    header: p.auth?.header ?? "",
    username: p.auth?.username ?? "",
    phases: p.phases,
    action: p.action,
    timeout_ms: String(p.timeout_ms),
    fail_mode: p.fail_mode,
    enabled: p.enabled,
    order: String(p.order),
  };
}

function ProviderBadges({ provider }: { provider: GuardrailProvider }) {
  return (
    <div className="flex flex-wrap gap-1">
      {provider.phases.map((phase) => (
        <Badge key={phase} variant="outline" className="text-[11px]">
          {humanize(phase)}
        </Badge>
      ))}
    </div>
  );
}

/** Guardrail providers (external checks) and the shared test box. */
export default function GuardrailsPage() {
  const { hasCapability } = useRBAC();
  const isAdmin = hasCapability(CAPABILITIES.MANAGE_REGISTRY);
  const [providers, setProviders] = useState<GuardrailProvider[] | null>(null);
  const [error, setError] = useState("");
  const [editing, setEditing] = useState<GuardrailProvider | "new" | null>(null);
  const [form, setForm] = useState<FormState>(emptyForm());
  const [formError, setFormError] = useState("");
  const [busy, setBusy] = useState(false);
  const [deleting, setDeleting] = useState<GuardrailProvider | null>(null);
  const [injection, setInjection] = useState<"flag" | "block" | null>(null);
  const [injectionError, setInjectionError] = useState("");

  const load = useCallback(async () => {
    setError("");
    try {
      const [providersRes, settings] = await Promise.all([
        api.get<{ providers: GuardrailProvider[] }>("/api/guardrails/providers"),
        api.get<{ tool_result_injection?: string }>("/api/guardrails/settings"),
      ]);
      setProviders(providersRes.providers ?? []);
      setInjection(settings.tool_result_injection === "block" ? "block" : "flag");
    } catch (err) {
      setError(parseError(err));
      setProviders([]);
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  function openNew() {
    setForm(emptyForm());
    setFormError("");
    setEditing("new");
  }

  function openEdit(p: GuardrailProvider) {
    setForm(formFrom(p));
    setFormError("");
    setEditing(p);
  }

  async function save() {
    if (!editing) return;
    setFormError("");
    if (!form.name.trim()) return setFormError("Give the provider a name.");
    if (!form.url.trim()) return setFormError("The provider URL is required.");
    if (form.phases.length === 0) return setFormError("Pick at least one phase.");
    const body: GuardrailProviderInput = {
      name: form.name.trim(),
      kind: form.kind,
      url: form.url.trim(),
      phases: form.phases,
      action: form.action,
      timeout_ms: Number.parseInt(form.timeout_ms, 10) || 3000,
      fail_mode: form.fail_mode,
      enabled: form.enabled,
      order: Number.parseInt(form.order, 10) || 0,
    };
    if (form.kind === "webhook" || form.kind === "openai_moderation") {
      if (form.token.trim()) {
        body.token = form.token.trim();
        if (form.header.trim()) body.header = form.header.trim();
        if (form.username.trim()) body.username = form.username.trim();
      }
    }
    setBusy(true);
    try {
      if (editing === "new") {
        await api.post("/api/guardrails/providers", body);
      } else {
        await api.put(`/api/guardrails/providers/${encodeURIComponent(editing.id)}`, body);
      }
      setEditing(null);
      await load();
    } catch (err) {
      setFormError(parseError(err));
    } finally {
      setBusy(false);
    }
  }

  async function remove() {
    if (!deleting) return;
    setBusy(true);
    try {
      await api.del(`/api/guardrails/providers/${encodeURIComponent(deleting.id)}`);
      setDeleting(null);
      await load();
    } catch (err) {
      setFormError(parseError(err));
    } finally {
      setBusy(false);
    }
  }

  async function saveInjection(mode: "flag" | "block") {
    if (mode === injection) return;
    setInjectionError("");
    try {
      await api.put("/api/guardrails/settings", { tool_result_injection: mode });
      setInjection(mode);
    } catch (err) {
      setInjectionError(parseError(err));
    }
  }

  function togglePhase(phase: GuardrailPhase) {
    setForm((f) => ({
      ...f,
      phases: f.phases.includes(phase) ? f.phases.filter((p) => p !== phase) : [...f.phases, phase],
    }));
  }

  return (
    <PageContainer className="max-w-6xl">
      <PageHeader
        title="Guardrails"
        description="The built-in guard (secrets, PII, prompt injection) runs first; every provider below is consulted next, in order. Findings are recorded on the call; block and redact change or stop it."
        actions={
          <>
            <Button variant="outline" onClick={() => void load()}>
              <RefreshCw />
              Refresh
            </Button>
            {isAdmin ? (
              <Button onClick={openNew}>
                <Plus />
                New provider
              </Button>
            ) : null}
          </>
        }
      />

      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2">
            <ShieldCheck className="size-4" />
            Prompt injection in tool results
          </CardTitle>
          <CardDescription>
            What happens when a tool result contains a prompt-injection pattern.
          </CardDescription>
        </CardHeader>
        <CardContent className="space-y-2">
          <div className="flex flex-wrap items-center gap-4">
            <label className="flex items-center gap-2 text-sm">
              <input
                type="radio"
                name="injection-setting"
                checked={injection !== "block"}
                disabled={!isAdmin || injection === null}
                onChange={() => void saveInjection("flag")}
              />
              Flag: pass the result, record the finding (today's behaviour)
            </label>
            <label className="flex items-center gap-2 text-sm">
              <input
                type="radio"
                name="injection-setting"
                checked={injection === "block"}
                disabled={!isAdmin || injection === null}
                onChange={() => void saveInjection("block")}
              />
              Block: refuse the result and tell the agent why
            </label>
          </div>
          {injectionError ? <ErrorAlert message={injectionError} /> : null}
        </CardContent>
      </Card>

      {error ? <ErrorAlert message={error} onRetry={() => void load()} /> : null}
      {!providers ? (
        <LoadingState label="Loading providers…" />
      ) : providers.length === 0 ? (
        <EmptyState
          icon={ShieldCheck}
          title="No guardrail providers"
          description="Without providers only the built-in guard runs. Add a webhook or an OpenAI-compatible moderation endpoint to inspect traffic with your own rules."
          action={
            isAdmin ? (
              <Button onClick={openNew}>
                <Plus />
                New provider
              </Button>
            ) : undefined
          }
        />
      ) : (
        <Card>
          <CardContent>
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>Provider</TableHead>
                  <TableHead>Kind</TableHead>
                  <TableHead>URL</TableHead>
                  <TableHead>Phases</TableHead>
                  <TableHead>Action</TableHead>
                  <TableHead>Fail mode</TableHead>
                  <TableHead className="text-right">Actions</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {providers.map((p) => (
                  <TableRow key={p.id} data-testid={`guardrail-provider-${p.name}`}>
                    <TableCell>
                      <div className="flex items-center gap-2 font-medium">
                        {p.name}
                        {!p.enabled ? <Badge variant="outline">disabled</Badge> : null}
                      </div>
                      <p className="text-muted-foreground text-xs">
                        {p.timeout_ms} ms · order {p.order}
                      </p>
                    </TableCell>
                    <TableCell className="text-sm">{humanize(p.kind)}</TableCell>
                    <TableCell className="max-w-48 truncate text-xs" title={p.url}>
                      {p.url}
                    </TableCell>
                    <TableCell>
                      <ProviderBadges provider={p} />
                    </TableCell>
                    <TableCell className="text-sm">{humanize(p.action)}</TableCell>
                    <TableCell className="text-sm">
                      {p.fail_mode === "closed" ? "fail closed" : "fail open"}
                    </TableCell>
                    <TableCell className="text-right">
                      {isAdmin ? (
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
                      ) : null}
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          </CardContent>
        </Card>
      )}

      <GuardrailTestBox />

      {editing !== null ? (
        <Dialog open onOpenChange={(open) => !open && setEditing(null)}>
          <DialogContent className="max-w-2xl">
            <DialogHeader>
              <DialogTitle>
                {editing === "new" ? "New guardrail provider" : `Edit ${editing.name}`}
              </DialogTitle>
              <DialogDescription>
                Webhook contract: the gateway POSTs {"{phase, agent, tool, server, text, json}"} and
                applies {"{action, text, findings}"} from the reply. Moderation providers get
                {" {model, input}"} on /v1/moderations. The credential is stored sealed and never
                shown again.
              </DialogDescription>
            </DialogHeader>
            <div className="space-y-4">
              <div className="grid gap-4 sm:grid-cols-2">
                <div className="space-y-2">
                  <Label htmlFor="gp-name">Name</Label>
                  <Input
                    id="gp-name"
                    value={form.name}
                    onChange={(e) => setForm({ ...form, name: e.target.value })}
                    placeholder="soc-webhook"
                  />
                </div>
                <div className="space-y-2">
                  <Label htmlFor="gp-kind">Kind</Label>
                  <Select
                    id="gp-kind"
                    value={form.kind}
                    onChange={(e) =>
                      setForm({ ...form, kind: e.target.value as GuardrailProvider["kind"] })
                    }
                  >
                    <option value="webhook">Webhook (JSON contract)</option>
                    <option value="openai_moderation">OpenAI-compatible moderations</option>
                  </Select>
                </div>
              </div>
              <div className="space-y-2">
                <Label htmlFor="gp-url">URL</Label>
                <Input
                  id="gp-url"
                  value={form.url}
                  onChange={(e) => setForm({ ...form, url: e.target.value })}
                  placeholder="http://127.0.0.1:8834/check"
                  className="font-mono text-xs"
                />
              </div>
              <div className="grid gap-4 sm:grid-cols-2">
                <div className="space-y-2">
                  <Label htmlFor="gp-token">
                    Credential {editing !== "new" ? "(empty = keep current)" : "(optional)"}
                  </Label>
                  <Input
                    id="gp-token"
                    type="password"
                    autoComplete="new-password"
                    value={form.token}
                    onChange={(e) => setForm({ ...form, token: e.target.value })}
                  />
                </div>
                <div className="space-y-2">
                  <Label htmlFor="gp-header">Header name (bearer left empty)</Label>
                  <Input
                    id="gp-header"
                    value={form.header}
                    onChange={(e) => setForm({ ...form, header: e.target.value })}
                    placeholder="X-API-Key"
                  />
                </div>
              </div>
              <div className="space-y-2">
                <Label>Phases</Label>
                <div className="grid gap-2 sm:grid-cols-2">
                  {PHASES.map((phase) => (
                    <label key={phase.value} className="flex items-center gap-2 text-sm">
                      <input
                        type="checkbox"
                        checked={form.phases.includes(phase.value)}
                        onChange={() => togglePhase(phase.value)}
                        aria-label={phase.label}
                      />
                      {phase.label}
                    </label>
                  ))}
                </div>
              </div>
              <div className="grid gap-4 sm:grid-cols-3">
                <div className="space-y-2">
                  <Label htmlFor="gp-action">Action on hit</Label>
                  <Select
                    id="gp-action"
                    value={form.action}
                    onChange={(e) =>
                      setForm({ ...form, action: e.target.value as GuardrailProvider["action"] })
                    }
                  >
                    <option value="flag">Flag (record only)</option>
                    <option value="redact">Redact</option>
                    <option value="block">Block</option>
                  </Select>
                </div>
                <div className="space-y-2">
                  <Label htmlFor="gp-timeout">Timeout (ms)</Label>
                  <Input
                    id="gp-timeout"
                    type="number"
                    min={100}
                    max={30000}
                    value={form.timeout_ms}
                    onChange={(e) => setForm({ ...form, timeout_ms: e.target.value })}
                  />
                </div>
                <div className="space-y-2">
                  <Label htmlFor="gp-fail">On provider failure</Label>
                  <Select
                    id="gp-fail"
                    value={form.fail_mode}
                    onChange={(e) =>
                      setForm({
                        ...form,
                        fail_mode: e.target.value as GuardrailProvider["fail_mode"],
                      })
                    }
                  >
                    <option value="open">Fail open (let it pass)</option>
                    <option value="closed">Fail closed (block)</option>
                  </Select>
                </div>
              </div>
              <div className="grid gap-4 sm:grid-cols-3">
                <div className="space-y-2">
                  <Label htmlFor="gp-order">Order (lower first)</Label>
                  <Input
                    id="gp-order"
                    type="number"
                    value={form.order}
                    onChange={(e) => setForm({ ...form, order: e.target.value })}
                  />
                </div>
                <div className="flex items-center gap-2 pt-6">
                  <Switch
                    id="gp-enabled"
                    checked={form.enabled}
                    onCheckedChange={(checked) => setForm({ ...form, enabled: checked })}
                  />
                  <Label htmlFor="gp-enabled" className="text-sm font-normal">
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
                {busy ? "Saving…" : "Save provider"}
              </Button>
            </DialogFooter>
          </DialogContent>
        </Dialog>
      ) : null}

      {deleting ? (
        <ConfirmDialog
          open
          onOpenChange={(open) => !open && setDeleting(null)}
          title={`Delete provider ${deleting.name}?`}
          description="Traffic it inspected is no longer checked by it."
          confirmLabel="Delete provider"
          destructive
          onConfirm={() => remove()}
        />
      ) : null}
    </PageContainer>
  );
}

/** Runs sample text through the chain and shows what each step would do. */
function GuardrailTestBox() {
  const [phase, setPhase] = useState<GuardrailPhase>("tool_response");
  const [text, setText] = useState("");
  const [result, setResult] = useState<GuardrailTestResult | null>(null);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  async function run() {
    setError("");
    setBusy(true);
    try {
      setResult(await api.post<GuardrailTestResult>("/api/guardrails/test", { phase, text }));
    } catch (err) {
      setError(parseError(err));
      setResult(null);
    } finally {
      setBusy(false);
    }
  }

  return (
    <Card data-testid="guardrail-test-box">
      <CardHeader>
        <CardTitle className="flex items-center gap-2">
          <FlaskConical className="size-4" />
          Test the chain
        </CardTitle>
        <CardDescription>
          Runs the built-in guard and every enabled provider over sample text, without recording
          anything.
        </CardDescription>
      </CardHeader>
      <CardContent className="space-y-3">
        <div className="grid gap-3 sm:grid-cols-4">
          <div className="space-y-1.5">
            <Label htmlFor="gt-phase">Phase</Label>
            <Select
              id="gt-phase"
              value={phase}
              onChange={(e) => setPhase(e.target.value as GuardrailPhase)}
            >
              {PHASES.map((p) => (
                <option key={p.value} value={p.value}>
                  {p.label}
                </option>
              ))}
            </Select>
          </div>
          <div className="space-y-1.5 sm:col-span-3">
            <Label htmlFor="gt-text">Sample text</Label>
            <Textarea
              id="gt-text"
              className="min-h-16 font-mono text-xs"
              value={text}
              onChange={(e) => setText(e.target.value)}
              placeholder="Result text, tool arguments or an A2A message…"
              spellCheck={false}
            />
          </div>
        </div>
        <Button onClick={() => void run()} disabled={busy}>
          {busy ? "Testing…" : "Run the chain"}
        </Button>
        {error ? <ErrorAlert message={error} /> : null}
        {result ? (
          <div className="space-y-2" data-testid="guardrail-test-result">
            <div className="flex items-center gap-2">
              <span
                className={`inline-block rounded px-2 py-0.5 text-sm font-semibold ${ACTION_CLASS[result.action]}`}
              >
                {result.action}
              </span>
              {result.action === "redact" && result.text ? (
                <span className="text-muted-foreground truncate text-xs" title={result.text}>
                  redacted: {result.text}
                </span>
              ) : null}
            </div>
            {result.findings.length === 0 ? (
              <p className="text-muted-foreground text-sm">No findings.</p>
            ) : (
              <ul className="space-y-1">
                {result.findings.map((f, i) => (
                  <li key={i} className="text-sm">
                    <Badge variant="outline" className="mr-2">
                      {f.kind}
                      {f.provider ? ` · ${f.provider}` : ""}
                      {f.count && f.count > 1 ? ` ×${f.count}` : ""}
                    </Badge>
                    {f.detail}
                  </li>
                ))}
              </ul>
            )}
          </div>
        ) : null}
      </CardContent>
    </Card>
  );
}
