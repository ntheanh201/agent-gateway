import { useCallback, useEffect, useState } from "react";
import { Plus, RefreshCw, Trash2, Waypoints } from "lucide-react";
import { ConfirmDialog } from "@/components/common/confirm-dialog";
import { RiskBadge } from "@/components/gateway/risk-badge";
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
import { Textarea } from "@/components/ui/textarea";
import { api } from "@/lib/api";
import { humanize, parseError } from "@/lib/utils";
import type { OpenApiPreview, OpenApiServer, OpenApiServerInput, OpenApiTool } from "@/lib/types";

type AuthType = "none" | "bearer" | "header" | "basic";

interface FormState {
  name: string;
  description: string;
  spec: string;
  spec_url: string;
  base_url: string;
  auth_type: AuthType;
  token: string;
  header: string;
  username: string;
  password: string;
}

function emptyForm(): FormState {
  return {
    name: "",
    description: "",
    spec: "",
    spec_url: "",
    base_url: "",
    auth_type: "none",
    token: "",
    header: "",
    username: "",
    password: "",
  };
}

function authBody(form: FormState): OpenApiServerInput["auth"] {
  switch (form.auth_type) {
    case "bearer":
      return { type: "bearer", token: form.token };
    case "header":
      return { type: "header", header: form.header, token: form.token };
    case "basic":
      return { type: "basic", username: form.username, password: form.password };
    default:
      return undefined;
  }
}

const SAMPLE_SPEC = `{
  "openapi": "3.1.0",
  "info": { "title": "Site inventory", "version": "1.0.0" },
  "servers": [{ "url": "http://127.0.0.1:8835" }],
  "paths": {
    "/sites": {
      "get": {
        "operationId": "list_sites",
        "summary": "List monitored sites",
        "responses": { "200": { "description": "ok" } }
      }
    }
  }
}`;

/** OpenAPI-backed MCP servers: register a REST API from its spec, preview the tools it becomes. */
export default function OpenApiServersPage() {
  const [servers, setServers] = useState<OpenApiServer[] | null>(null);
  const [error, setError] = useState("");
  const [creating, setCreating] = useState(false);
  const [preview, setPreview] = useState<OpenApiPreview | null>(null);
  const [previewError, setPreviewError] = useState("");
  const [busy, setBusy] = useState(false);
  const [formError, setFormError] = useState("");
  const [form, setForm] = useState<FormState>(emptyForm());
  const [detail, setDetail] = useState<OpenApiServer | null>(null);
  const [deleting, setDeleting] = useState<OpenApiServer | null>(null);

  const load = useCallback(async () => {
    setError("");
    try {
      const data = await api.get<{ servers: OpenApiServer[] }>("/api/openapi-servers");
      setServers(data.servers ?? []);
    } catch (err) {
      setError(parseError(err));
      setServers([]);
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  function openCreate() {
    setForm(emptyForm());
    setFormError("");
    setPreview(null);
    setPreviewError("");
    setCreating(true);
  }

  function validate(form: FormState): string {
    if (!form.name.trim()) return "Give the server a name (a-z, 0-9, _ or -).";
    const hasSpec = form.spec.trim() !== "";
    const hasURL = form.spec_url.trim() !== "";
    if (hasSpec === hasURL) return "Send exactly one of a pasted spec or a spec URL.";
    return "";
  }

  async function runPreview() {
    const problem = validate(form);
    setFormError(problem);
    if (problem) return;
    setPreviewError("");
    setBusy(true);
    try {
      const body: Record<string, unknown> = { base_url: form.base_url.trim() || undefined };
      if (form.spec.trim()) body.spec = form.spec;
      else body.spec_url = form.spec_url.trim();
      setPreview(await api.post<OpenApiPreview>("/api/openapi-servers/preview", body));
    } catch (err) {
      setPreview(null);
      setPreviewError(parseError(err));
    } finally {
      setBusy(false);
    }
  }

  async function create() {
    const problem = validate(form);
    setFormError(problem);
    if (problem) return;
    setBusy(true);
    setFormError("");
    try {
      const body: OpenApiServerInput = {
        name: form.name.trim().toLowerCase(),
        description: form.description.trim() || undefined,
        base_url: form.base_url.trim() || undefined,
        auth: authBody(form),
      };
      if (form.spec.trim()) body.spec = form.spec;
      else body.spec_url = form.spec_url.trim();
      await api.post("/api/openapi-servers", body);
      setCreating(false);
      await load();
    } catch (err) {
      setFormError(parseError(err));
    } finally {
      setBusy(false);
    }
  }

  async function refresh(server: OpenApiServer) {
    setBusy(true);
    setError("");
    try {
      await api.post(`/api/openapi-servers/${encodeURIComponent(server.id)}/refresh`);
      await load();
    } catch (err) {
      setError(parseError(err));
    } finally {
      setBusy(false);
    }
  }

  async function openDetail(server: OpenApiServer) {
    setError("");
    try {
      setDetail(
        await api.get<OpenApiServer>(`/api/openapi-servers/${encodeURIComponent(server.id)}`),
      );
    } catch (err) {
      setError(parseError(err));
    }
  }

  async function remove() {
    if (!deleting) return;
    setBusy(true);
    try {
      await api.del(`/api/openapi-servers/${encodeURIComponent(deleting.id)}`);
      setDeleting(null);
      await load();
    } catch (err) {
      setError(parseError(err));
    } finally {
      setBusy(false);
    }
  }

  return (
    <PageContainer className="max-w-6xl">
      <PageHeader
        title="OpenAPI servers"
        description="REST APIs described by an OpenAPI 3.0/3.1 document become MCP tools the gateway serves itself. Operations become tools; DELETE is destructive, POST/PUT/PATCH is write, GET is read, unless the spec sets x-risk."
        actions={
          <>
            <Button variant="outline" onClick={() => void load()}>
              <RefreshCw />
              Refresh
            </Button>
            <Button onClick={openCreate}>
              <Plus />
              Add from OpenAPI
            </Button>
          </>
        }
      />

      {error ? <ErrorAlert message={error} onRetry={() => void load()} /> : null}
      {!servers ? (
        <LoadingState label="Loading OpenAPI servers…" />
      ) : servers.length === 0 ? (
        <EmptyState
          icon={Waypoints}
          title="No OpenAPI servers yet"
          description="Paste an OpenAPI document or point at its URL, preview the tools it becomes, then register it. A registry manager's registration is published immediately; others wait for review."
          action={
            <Button onClick={openCreate}>
              <Plus />
              Add from OpenAPI
            </Button>
          }
        />
      ) : (
        <Card>
          <CardContent>
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>Server</TableHead>
                  <TableHead>Base URL</TableHead>
                  <TableHead>Status</TableHead>
                  <TableHead className="text-right">Tools</TableHead>
                  <TableHead className="text-right">Changed</TableHead>
                  <TableHead className="text-right">Actions</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {servers.map((s) => (
                  <TableRow key={s.id} data-testid={`openapi-server-${s.name}`}>
                    <TableCell>
                      <div className="flex items-center gap-2 font-medium">
                        {s.name}
                        {s.tool_changes > 0 ? (
                          <Badge variant="destructive">{s.tool_changes} changed</Badge>
                        ) : null}
                      </div>
                      {s.description ? (
                        <p className="text-muted-foreground max-w-64 truncate text-xs">
                          {s.description}
                        </p>
                      ) : null}
                    </TableCell>
                    <TableCell
                      className="max-w-48 truncate text-xs"
                      title={s.base_url ?? undefined}
                    >
                      {s.base_url ?? "—"}
                    </TableCell>
                    <TableCell>
                      <Badge variant={s.status === "published" ? "secondary" : "outline"}>
                        {s.status}
                      </Badge>
                    </TableCell>
                    <TableCell className="text-right tabular-nums text-sm">
                      {s.tool_count ?? "—"}
                    </TableCell>
                    <TableCell className="text-right tabular-nums text-sm">
                      {s.tool_changes}
                    </TableCell>
                    <TableCell className="text-right">
                      <div className="flex justify-end gap-1">
                        <Button variant="outline" size="sm" onClick={() => void openDetail(s)}>
                          Tools
                        </Button>
                        {s.spec_url ? (
                          <Button
                            variant="outline"
                            size="sm"
                            disabled={busy}
                            onClick={() => void refresh(s)}
                          >
                            Refresh
                          </Button>
                        ) : null}
                        <Button
                          variant="outline"
                          size="sm"
                          aria-label={`Delete ${s.name}`}
                          disabled={busy}
                          onClick={() => setDeleting(s)}
                        >
                          <Trash2 />
                        </Button>
                      </div>
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          </CardContent>
        </Card>
      )}

      {creating ? (
        <Dialog open onOpenChange={(open) => !open && setCreating(false)}>
          <DialogContent className="max-h-[85vh] max-w-2xl overflow-y-auto">
            <DialogHeader>
              <DialogTitle>Add from OpenAPI</DialogTitle>
              <DialogDescription>
                Paste the OpenAPI 3.0/3.1 document (JSON) or give its URL, then preview the tools
                the operations become. YAML is not accepted.
              </DialogDescription>
            </DialogHeader>
            <div className="space-y-4">
              <div className="grid gap-4 sm:grid-cols-2">
                <div className="space-y-2">
                  <Label htmlFor="oas-name">Name (tool prefix)</Label>
                  <Input
                    id="oas-name"
                    value={form.name}
                    onChange={(e) => setForm({ ...form, name: e.target.value })}
                    placeholder="inventory-api"
                  />
                </div>
                <div className="space-y-2">
                  <Label htmlFor="oas-base">Base URL (else the spec's servers[0])</Label>
                  <Input
                    id="oas-base"
                    value={form.base_url}
                    onChange={(e) => setForm({ ...form, base_url: e.target.value })}
                    placeholder="http://127.0.0.1:8835"
                    className="font-mono text-xs"
                  />
                </div>
              </div>
              <div className="space-y-2">
                <Label htmlFor="oas-desc">Description (optional)</Label>
                <Input
                  id="oas-desc"
                  value={form.description}
                  onChange={(e) => setForm({ ...form, description: e.target.value })}
                />
              </div>
              <div className="space-y-2">
                <Label htmlFor="oas-url">Spec URL</Label>
                <Input
                  id="oas-url"
                  value={form.spec_url}
                  onChange={(e) => setForm({ ...form, spec_url: e.target.value })}
                  placeholder="http://127.0.0.1:8835/openapi.json"
                  className="font-mono text-xs"
                />
              </div>
              <div className="space-y-2">
                <Label htmlFor="oas-spec">…or paste the spec (JSON)</Label>
                <Textarea
                  id="oas-spec"
                  className="min-h-32 font-mono text-xs"
                  value={form.spec}
                  onChange={(e) => setForm({ ...form, spec: e.target.value })}
                  placeholder={SAMPLE_SPEC}
                  spellCheck={false}
                />
              </div>
              <div className="grid gap-4 sm:grid-cols-2">
                <div className="space-y-2">
                  <Label htmlFor="oas-auth">Upstream auth</Label>
                  <Select
                    id="oas-auth"
                    value={form.auth_type}
                    onChange={(e) => setForm({ ...form, auth_type: e.target.value as AuthType })}
                  >
                    <option value="none">None</option>
                    <option value="bearer">Bearer token</option>
                    <option value="header">Named header</option>
                    <option value="basic">Basic (username + password)</option>
                  </Select>
                </div>
                {form.auth_type === "bearer" || form.auth_type === "header" ? (
                  <div className="space-y-2">
                    <Label htmlFor="oas-token">Token</Label>
                    <Input
                      id="oas-token"
                      type="password"
                      autoComplete="new-password"
                      value={form.token}
                      onChange={(e) => setForm({ ...form, token: e.target.value })}
                    />
                  </div>
                ) : null}
                {form.auth_type === "header" ? (
                  <div className="space-y-2">
                    <Label htmlFor="oas-header">Header name</Label>
                    <Input
                      id="oas-header"
                      value={form.header}
                      onChange={(e) => setForm({ ...form, header: e.target.value })}
                      placeholder="X-API-Key"
                    />
                  </div>
                ) : null}
                {form.auth_type === "basic" ? (
                  <>
                    <div className="space-y-2">
                      <Label htmlFor="oas-user">Username</Label>
                      <Input
                        id="oas-user"
                        value={form.username}
                        onChange={(e) => setForm({ ...form, username: e.target.value })}
                      />
                    </div>
                    <div className="space-y-2">
                      <Label htmlFor="oas-pass">Password</Label>
                      <Input
                        id="oas-pass"
                        type="password"
                        autoComplete="new-password"
                        value={form.password}
                        onChange={(e) => setForm({ ...form, password: e.target.value })}
                      />
                    </div>
                  </>
                ) : null}
              </div>
              {formError ? <ErrorAlert message={formError} /> : null}
              {previewError ? <ErrorAlert message={previewError} /> : null}
              {preview ? (
                <div className="space-y-2" data-testid="openapi-preview">
                  <div className="flex flex-wrap items-center gap-2">
                    <span className="text-sm font-medium">
                      {preview.title} {preview.version}
                    </span>
                    <Badge variant="outline">{preview.tools.length} tools</Badge>
                    <span className="text-muted-foreground text-xs">{preview.base_url}</span>
                  </div>
                  <ToolRiskTable tools={preview.tools} />
                </div>
              ) : null}
            </div>
            <DialogFooter>
              <Button variant="outline" onClick={() => setCreating(false)} disabled={busy}>
                Cancel
              </Button>
              <Button variant="outline" onClick={() => void runPreview()} disabled={busy}>
                {busy ? "Loading…" : "Preview tools"}
              </Button>
              <Button onClick={() => void create()} disabled={busy || !preview}>
                {busy ? "Saving…" : "Register server"}
              </Button>
            </DialogFooter>
          </DialogContent>
        </Dialog>
      ) : null}

      {detail ? (
        <Dialog open onOpenChange={(open) => !open && setDetail(null)}>
          <DialogContent className="max-h-[85vh] max-w-2xl overflow-y-auto">
            <DialogHeader>
              <DialogTitle>{detail.name} tools</DialogTitle>
              <DialogDescription>
                {detail.title} {detail.version} · base {detail.base_url ?? "—"} · auth{" "}
                {humanize(detail.auth?.type ?? "none")}
              </DialogDescription>
            </DialogHeader>
            <ToolRiskTable tools={detail.tools} />
            <DialogFooter>
              <Button variant="outline" onClick={() => setDetail(null)}>
                Close
              </Button>
            </DialogFooter>
          </DialogContent>
        </Dialog>
      ) : null}

      {deleting ? (
        <ConfirmDialog
          open
          onOpenChange={(open) => !open && setDeleting(null)}
          title={`Delete OpenAPI server ${deleting.name}?`}
          description="Profiles using it lose these tools; pins and change history go with it."
          confirmLabel="Delete server"
          destructive
          onConfirm={() => remove()}
        />
      ) : null}
    </PageContainer>
  );
}

/** Operations of the spec as they will be served, with the risk class each gets. */
export function ToolRiskTable({ tools }: { tools: OpenApiTool[] }) {
  if (tools.length === 0) {
    return <p className="text-muted-foreground text-sm">This spec declares no operations.</p>;
  }
  return (
    <Table>
      <TableHeader>
        <TableRow>
          <TableHead>Tool</TableHead>
          <TableHead>Method</TableHead>
          <TableHead>Path</TableHead>
          <TableHead>Risk</TableHead>
          <TableHead>Description</TableHead>
        </TableRow>
      </TableHeader>
      <TableBody>
        {tools.map((tool) => (
          <TableRow key={tool.name}>
            <TableCell className="font-medium">
              <code className="text-xs">{tool.name}</code>
            </TableCell>
            <TableCell>
              <Badge variant="outline" className="font-mono text-[11px] uppercase">
                {tool.method}
              </Badge>
            </TableCell>
            <TableCell className="font-mono text-xs">{tool.path}</TableCell>
            <TableCell>
              <RiskBadge risk={tool.risk} />
            </TableCell>
            <TableCell
              className="text-muted-foreground max-w-56 truncate text-xs"
              title={tool.description}
            >
              {tool.description || "—"}
            </TableCell>
          </TableRow>
        ))}
      </TableBody>
    </Table>
  );
}
