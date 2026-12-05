import { useEffect, useState } from "react";
import { KeyRound, RefreshCw } from "lucide-react";
import { ConfirmDialog } from "@/components/common/confirm-dialog";
import { ErrorAlert, LoadingState } from "@/components/common/page-header";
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
import { agentError, agentPath } from "@/components/agents/agent-api";
import {
  LlmSettingsFields,
  parseLlmSettings,
  settingsFromAgent,
  type LlmSettings,
} from "@/components/agents/llm-settings-fields";
import { useAigwConnections } from "@/components/agents/use-aigw-connections";
import { CopyBox } from "@/components/agents/keys-section";
import { api } from "@/lib/api";
import { formatDateTime } from "@/lib/utils";
import type { Agent, AgentLlm, IssuedLlmKey } from "@/lib/types";

/** Tolerates partial GET /llm responses (older backend, other tests' stubs). */
function settingsFromLlm(llm: AgentLlm): LlmSettings {
  return settingsFromAgent({
    enabled: Boolean(llm.enabled),
    connection_id: llm.connection_id ?? null,
    models: llm.models ?? [],
    budget_usd: llm.budget_usd ?? null,
    budget_duration: llm.budget_duration ?? "30d",
    rpm: llm.rpm ?? null,
    tpm: llm.tpm ?? null,
  });
}

/** Budgets can be sub-cent (demo caps); show 2 decimals, more only when needed. */
function formatUsd(value: number, decimals = 2): string {
  const abs = Math.abs(value);
  const extra =
    value !== 0 && abs < Math.pow(10, -decimals) / 2
      ? Math.min(4, -Math.floor(Math.log10(abs)))
      : 0;
  return value.toFixed(Math.max(decimals, Math.min(5, extra)));
}

const KEY_STATE_VARIANT: Record<string, "secondary" | "outline" | "destructive" | "default"> = {
  active: "secondary",
  blocked: "outline",
  deleted: "outline",
  error: "destructive",
};

/** Reason the key cannot be issued right now, or null when it can. */
function issueBlockReason(llm: AgentLlm, agent: Agent, connections: unknown[]): string | null {
  if (agent.status !== "active") return `The agent is ${agent.status}. It must be active.`;
  if (!llm.enabled) return "LLM access is turned off for this agent.";
  if (!llm.connection_id) return "No AIGW connection is selected.";
  if (connections.length === 0) return "No AIGW connection is available.";
  if (llm.models.length === 0) return "No models are selected.";
  return null;
}

function chatCompletionsExample(baseUrl: string, key: string, model: string): string {
  return `curl ${baseUrl}/v1/chat/completions -H "Authorization: Bearer ${key}" -d '{"model":"${model}","messages":[{"role":"user","content":"Hello"}]}'`;
}

function openAiSdkExample(baseUrl: string, key: string, model: string): string {
  return `from openai import OpenAI

client = OpenAI(base_url="${baseUrl}/v1", api_key="${key}")

response = client.chat.completions.create(
    model="${model}",
    messages=[{"role": "user", "content": "Hello"}],
)
print(response.choices[0].message.content)`;
}

export function LlmAccessCard({
  agent,
  canManage,
  isOwner = false,
  onChanged,
}: {
  agent: Agent;
  /** Owner or manage-registry: may edit LLM settings. */
  canManage: boolean;
  /** Only the owner may issue or rotate the AIGW key. */
  isOwner?: boolean;
  onChanged: () => void | Promise<void>;
}) {
  const [llm, setLlm] = useState<AgentLlm | null>(null);
  const [llmError, setLlmError] = useState("");
  const [settings, setSettings] = useState<LlmSettings | null>(null);
  const [issued, setIssued] = useState<IssuedLlmKey | null>(null);
  const [rotating, setRotating] = useState(false);
  const [busy, setBusy] = useState(false);
  const [actionError, setActionError] = useState("");
  const {
    connections,
    connectionModels,
    modelsLoading,
    reload: reloadConnections,
  } = useAigwConnections();

  function loadLlm() {
    return api
      .get<AgentLlm>(`${agentPath(agent.id)}/llm`)
      .then((data) => {
        setLlm(data);
        setSettings((previous) => previous ?? settingsFromLlm(data));
      })
      .catch((err) => setLlmError(agentError(err)));
  }

  useEffect(() => {
    void loadLlm();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [agent.id]);

  async function saveSettings() {
    if (!settings || !llm) return;
    const body = parseLlmSettings(settings, setActionError);
    if (!body) return;
    setBusy(true);
    setActionError("");
    try {
      const updated = await api.put<AgentLlm>(`${agentPath(agent.id)}/llm`, body);
      setLlm(updated);
      setSettings(settingsFromLlm(updated));
      await Promise.all([onChanged(), reloadConnections()]);
    } catch (err) {
      setActionError(agentError(err));
    } finally {
      setBusy(false);
    }
  }

  async function issueKey() {
    setBusy(true);
    setActionError("");
    try {
      setIssued(await api.post<IssuedLlmKey>(`${agentPath(agent.id)}/llm/key`));
      await loadLlm();
      await onChanged();
    } catch (err) {
      setActionError(agentError(err));
    } finally {
      setBusy(false);
    }
  }

  const enabledConnections = (connections ?? []).filter((c) => c.enabled);
  const disabledReason =
    connections !== null && enabledConnections.length === 0
      ? "The AI Gateway is not connected: no enabled AIGW connection."
      : null;
  const blockReason =
    llm && disabledReason === null ? issueBlockReason(llm, agent, enabledConnections) : null;
  const hasKey = Boolean(llm?.key);
  const connection = (connections ?? []).find((c) => c.id === llm?.connection_id) ?? null;
  const usage = llm?.usage ?? {
    requests_today: 0,
    tokens_today: 0,
    spend_today_usd: 0,
    spend_period_usd: 0,
  };
  const spend = usage.spend_period_usd ?? 0;
  const budget = llm?.budget_usd ?? null;
  const budgetRatio = budget && budget > 0 ? Math.min(1, spend / budget) : spend > 0 ? 1 : 0;

  return (
    <Card data-testid="llm-access-card">
      <CardHeader>
        <CardTitle>LLM access (AIGW)</CardTitle>
        <CardDescription>
          One key for the language models this agent may call, with its own budget and rate limits,
          tracked next to its tool calls.
        </CardDescription>
      </CardHeader>
      <CardContent className="space-y-4">
        {llmError ? <ErrorAlert message={llmError} onRetry={() => void loadLlm()} /> : null}
        {actionError ? <ErrorAlert message={actionError} /> : null}
        {!llm && !llmError ? <LoadingState label="Loading LLM access…" /> : null}

        {llm ? (
          <>
            <div className="flex flex-wrap items-center gap-2 text-sm">
              {llm.key ? (
                <>
                  <Badge variant={KEY_STATE_VARIANT[llm.key.state] ?? "outline"}>
                    {llm.key.state === "error"
                      ? "Error"
                      : llm.key.state.charAt(0).toUpperCase() + llm.key.state.slice(1)}
                  </Badge>
                  <code className="text-xs">{llm.key.prefix}…</code>
                  {llm.key.last_error ? (
                    <span className="text-destructive text-xs">{llm.key.last_error}</span>
                  ) : null}
                </>
              ) : (
                <Badge variant="outline">Not issued</Badge>
              )}
              {llm.connection?.name ? (
                <Badge variant="outline" title={llm.connection.public_base_url ?? undefined}>
                  {llm.connection.name}
                </Badge>
              ) : null}
              <span className="text-muted-foreground text-xs">
                {llm.key?.synced_at
                  ? `Synced ${formatDateTime(llm.key.synced_at)}`
                  : "Not synced yet"}
              </span>
            </div>

            {llm.key?.state === "error" && llm.key.last_error ? (
              <p className="text-destructive text-xs">Last error: {llm.key.last_error}</p>
            ) : null}

            <div className="grid gap-4 text-sm sm:grid-cols-2">
              <div>
                <div className="text-muted-foreground text-xs font-medium uppercase">Models</div>
                {llm.enabled && (llm.models ?? []).length > 0 ? (
                  <ul className="mt-1 flex flex-wrap gap-1">
                    {(llm.models ?? []).map((model) => (
                      <li key={model}>
                        <code className="bg-muted rounded px-1.5 py-0.5 text-xs">{model}</code>
                      </li>
                    ))}
                  </ul>
                ) : (
                  <p className="text-muted-foreground mt-1 text-sm">None</p>
                )}
              </div>
              <div>
                <div className="text-muted-foreground text-xs font-medium uppercase">
                  Rate limits
                </div>
                <p className="mt-1">
                  {llm.rpm ? `${llm.rpm} requests/min` : "Requests: AIGW default"}
                  {" · "}
                  {llm.tpm ? `${llm.tpm} tokens/min` : "Tokens: AIGW default"}
                </p>
              </div>
              <div className="space-y-1">
                <div className="text-muted-foreground text-xs font-medium uppercase">
                  Spend this period
                </div>
                {budget != null ? (
                  <>
                    <div className="flex justify-between text-xs">
                      <span className="text-muted-foreground">
                        ${formatUsd(spend, 4)} of ${formatUsd(budget)}
                      </span>
                      <span className="text-muted-foreground">
                        resets{" "}
                        {llm.key?.budget_reset_at ? formatDateTime(llm.key.budget_reset_at) : "—"}
                      </span>
                    </div>
                    <div
                      role="progressbar"
                      aria-label="Budget used"
                      aria-valuemin={0}
                      aria-valuemax={budget}
                      aria-valuenow={Math.min(spend, budget)}
                      className="bg-muted h-1.5 overflow-hidden rounded-full"
                    >
                      <div
                        className={
                          budgetRatio >= 1
                            ? "h-full rounded-full bg-red-500"
                            : budgetRatio >= 0.8
                              ? "h-full rounded-full bg-amber-500"
                              : "h-full rounded-full bg-emerald-500"
                        }
                        style={{ width: `${budgetRatio * 100}%` }}
                      />
                    </div>
                  </>
                ) : (
                  <p>${spend.toFixed(4)} · no budget cap</p>
                )}
              </div>
              <div>
                <div className="text-muted-foreground text-xs font-medium uppercase">Today</div>
                <p className="mt-1 tabular-nums">
                  {usage.requests_today} requests · {(usage.tokens_today ?? 0).toLocaleString()}{" "}
                  tokens · ${(usage.spend_today_usd ?? 0).toFixed(4)}
                </p>
              </div>
            </div>

            {disabledReason ? (
              <p className="text-muted-foreground text-sm">{disabledReason}</p>
            ) : null}

            {canManage ? (
              <>
                <LlmSettingsFields
                  settings={settings ?? settingsFromLlm(llm)}
                  onChange={setSettings}
                  connections={connections ?? []}
                  connectionModels={connectionModels}
                  modelsLoading={modelsLoading}
                />
                <div className="flex flex-wrap items-center gap-2">
                  <Button onClick={() => void saveSettings()} disabled={busy || !settings}>
                    Save LLM settings
                  </Button>
                  {isOwner ? (
                    hasKey ? (
                      <Button
                        variant="outline"
                        disabled={busy || disabledReason !== null}
                        title={disabledReason ?? undefined}
                        onClick={() => setRotating(true)}
                      >
                        <RefreshCw />
                        Rotate key
                      </Button>
                    ) : (
                      <Button
                        disabled={busy || disabledReason !== null || blockReason !== null}
                        title={blockReason ?? disabledReason ?? undefined}
                        onClick={() => void issueKey()}
                      >
                        <KeyRound />
                        Issue key
                      </Button>
                    )
                  ) : null}
                  {isOwner && blockReason ? (
                    <span className="text-muted-foreground text-sm">{blockReason}</span>
                  ) : null}
                </div>
                <p className="text-muted-foreground text-xs">
                  Widening budget, rate limits or models on an active agent sends it back for
                  approval, like raising the maximum risk. Changing the connection deletes the key
                  in the old gateway.
                </p>
              </>
            ) : (
              <p className="text-muted-foreground text-sm">
                Only the owner or an administrator can change LLM access.
              </p>
            )}

            <p className="text-muted-foreground text-xs">
              Suspending, revoking this agent, or the gateway kill switch also blocks this key in
              the AI Gateway within a minute; resuming unblocks it.
            </p>

            <RecentLlmCalls calls={llm.recent_calls ?? []} />
          </>
        ) : null}
      </CardContent>

      {rotating && llm?.key ? (
        <ConfirmDialog
          open
          onOpenChange={(open) => !open && setRotating(false)}
          title="Rotate the LLM key?"
          description={`A new key is issued and ${llm.key.prefix}… is deleted from the AI Gateway immediately. Anything still using the old key stops working.`}
          confirmLabel="Rotate key"
          onConfirm={() => issueKey()}
        />
      ) : null}

      {issued ? (
        <OneTimeKeyDialog
          issued={issued}
          firstModel={llm?.models[0] ?? ""}
          connectionName={connection?.name ?? llm?.connection?.name ?? "AIGW"}
          onClose={() => setIssued(null)}
        />
      ) : null}
    </Card>
  );
}

/** Same one-time style as the agt_ key dialog in keys-section. */
function OneTimeKeyDialog({
  issued,
  firstModel,
  connectionName,
  onClose,
}: {
  issued: IssuedLlmKey;
  firstModel: string;
  connectionName: string;
  onClose: () => void;
}) {
  const baseUrl = issued.public_base_url || window.location.origin;
  const model = firstModel || "your-model";
  return (
    <div className="space-y-3 rounded-md border border-amber-400 bg-amber-50 p-4 dark:bg-amber-950/40">
      <p className="text-sm font-medium">
        Copy this {connectionName} key now. It will not be shown again.
      </p>
      <CopyBox label="AIGW key" value={issued.key} />
      <CopyBox label="OpenAI base URL" value={`${baseUrl}/v1`} />
      <CopyBox label="Example curl" value={chatCompletionsExample(baseUrl, issued.key, model)} />
      <CopyBox label="OpenAI SDK (Python)" value={openAiSdkExample(baseUrl, issued.key, model)} />
      <Button size="sm" onClick={onClose}>
        Done, I saved it
      </Button>
    </div>
  );
}

function RecentLlmCalls({ calls }: { calls: AgentLlm["recent_calls"] }) {
  return (
    <div className="space-y-2">
      <h3 className="text-sm font-medium">Recent LLM calls</h3>
      {(calls ?? []).length === 0 ? (
        <p className="text-muted-foreground text-sm">No LLM calls recorded yet.</p>
      ) : (
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>Time</TableHead>
              <TableHead>Model</TableHead>
              <TableHead className="text-right">Tokens in</TableHead>
              <TableHead className="text-right">Tokens out</TableHead>
              <TableHead className="text-right">Spend</TableHead>
              <TableHead>Status</TableHead>
              <TableHead className="text-right">Duration</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {(calls ?? []).map((call) => (
              <TableRow key={call.request_id}>
                <TableCell className="text-muted-foreground whitespace-nowrap text-xs">
                  {formatDateTime(call.started_at)}
                </TableCell>
                <TableCell className="text-xs">{call.model ?? "—"}</TableCell>
                <TableCell className="text-right tabular-nums">{call.prompt_tokens}</TableCell>
                <TableCell className="text-right tabular-nums">{call.completion_tokens}</TableCell>
                <TableCell className="text-right tabular-nums">
                  ${call.spend_usd.toFixed(6)}
                </TableCell>
                <TableCell>
                  <Badge variant={call.status === "success" ? "secondary" : "destructive"}>
                    {call.status}
                  </Badge>
                </TableCell>
                <TableCell className="text-right tabular-nums text-xs">
                  {call.duration_ms != null ? `${call.duration_ms} ms` : "—"}
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      )}
    </div>
  );
}
