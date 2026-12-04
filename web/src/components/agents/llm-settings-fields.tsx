import { ErrorAlert } from "@/components/common/page-header";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select } from "@/components/ui/select";
import { Checkbox } from "@/components/ui/checkbox";
import type { AigwConnection } from "@/lib/types";

export const BUDGET_DURATIONS = ["1d", "7d", "30d"] as const;
export type BudgetDuration = (typeof BUDGET_DURATIONS)[number];

export interface LlmSettings {
  enabled: boolean;
  connection_id: string;
  models: string[];
  budget_usd: string;
  budget_duration: BudgetDuration;
  rpm: string;
  tpm: string;
}

export function settingsFromAgent(agent: {
  enabled: boolean;
  connection_id?: string | null;
  models: string[];
  budget_usd?: number | null;
  budget_duration: string;
  rpm?: number | null;
  tpm?: number | null;
}): LlmSettings {
  return {
    enabled: agent.enabled,
    connection_id: agent.connection_id ?? "",
    models: agent.models,
    budget_usd: agent.budget_usd == null ? "" : String(agent.budget_usd),
    budget_duration: (BUDGET_DURATIONS as readonly string[]).includes(agent.budget_duration)
      ? (agent.budget_duration as BudgetDuration)
      : "30d",
    rpm: agent.rpm == null ? "" : String(agent.rpm),
    tpm: agent.tpm == null ? "" : String(agent.tpm),
  };
}

/** Validated PUT body, or null after setting a form error. */
export function parseLlmSettings(
  settings: LlmSettings,
  setError: (message: string) => void,
): {
  enabled: boolean;
  connection_id: string | null;
  models: string[];
  budget_usd: number | null;
  budget_duration: string;
  rpm: number | null;
  tpm: number | null;
} | null {
  if (!settings.enabled) {
    return {
      enabled: false,
      connection_id: null,
      models: [],
      budget_usd: null,
      budget_duration: "30d",
      rpm: null,
      tpm: null,
    };
  }
  if (!settings.connection_id) {
    setError("Choose an AIGW connection.");
    return null;
  }
  if (settings.models.length === 0) {
    setError("Select at least one model: LLM access without a model does nothing.");
    return null;
  }
  function optionalNumber(field: string, value: string, min: number): number | null | undefined {
    if (!value.trim()) return null;
    const parsed = Number(value);
    if (!Number.isFinite(parsed) || parsed < min) {
      setError(`${field} must be a number of at least ${min}.`);
      return undefined;
    }
    return parsed;
  }
  const budget_usd = optionalNumber("Budget (USD)", settings.budget_usd, 0);
  if (budget_usd === undefined) return null;
  const rpm = optionalNumber("Requests per minute", settings.rpm, 1);
  if (rpm === undefined) return null;
  const tpm = optionalNumber("Tokens per minute", settings.tpm, 1);
  if (tpm === undefined) return null;
  return {
    enabled: true,
    connection_id: settings.connection_id,
    models: settings.models,
    budget_usd,
    budget_duration: settings.budget_duration,
    rpm,
    tpm,
  };
}

/**
 * Connection select, models/rates/budget controls; shared by the agent form
 * and the detail card. Model choices come from the selected connection's
 * status; `connectionModels` maps connection id → models already fetched.
 */
export function LlmSettingsFields({
  settings,
  onChange,
  connections,
  connectionModels,
  disabled = false,
  modelsLoading = false,
}: {
  settings: LlmSettings;
  onChange: (next: LlmSettings) => void;
  connections: AigwConnection[];
  /** Models per connection id; missing entries mean "not fetched yet". */
  connectionModels: Record<string, string[]>;
  disabled?: boolean;
  modelsLoading?: boolean;
}) {
  const connection = connections.find((c) => c.id === settings.connection_id) ?? null;
  const models = settings.connection_id ? (connectionModels[settings.connection_id] ?? null) : null;
  const unavailable = models
    ? settings.models.filter((model) => !models.includes(model))
    : [];
  const noneEnabled = connections.filter((c) => c.enabled).length === 0;
  return (
    <div className="space-y-4">
      {noneEnabled ? (
        <p className="text-muted-foreground text-sm">
          No AIGW connection is enabled. An administrator must add one under Gateway → AIGW
          connections before LLM access can be turned on.
        </p>
      ) : null}
      {connection && !connection.enabled ? (
        <ErrorAlert message={`The connection ${connection.name} is disabled.`} />
      ) : null}
      {models && unavailable.length > 0 ? (
        <ErrorAlert
          message={`No longer offered by ${connection?.name ?? "the connection"}: ${unavailable.join(", ")}. Deselect or replace them.`}
        />
      ) : null}

      <div className="space-y-2">
        <Label htmlFor="llm-connection">AIGW connection</Label>
        <Select
          id="llm-connection"
          disabled={disabled}
          value={settings.connection_id}
          onChange={(e) =>
            onChange({
              ...settings,
              connection_id: e.target.value,
              // Models of another connection do not carry over.
              models: [],
            })
          }
        >
          <option value="">
            {connections.length === 0 ? "No connections" : "Choose a connection"}
          </option>
          {connections.map((c) => (
            <option key={c.id} value={c.id}>
              {c.name}
              {c.enabled ? "" : " (disabled)"}
            </option>
          ))}
        </Select>
      </div>

      <fieldset className="space-y-2" disabled={disabled}>
        <legend className="mb-1 text-sm font-medium">Models</legend>
        {models && models.length > 0 ? (
          <div className="thin-scrollbar max-h-56 space-y-2 overflow-auto rounded-md border p-3">
            {models.map((model) => (
              <label key={model} className="flex cursor-pointer items-center gap-3 text-sm">
                <Checkbox
                  aria-label={model}
                  checked={settings.models.includes(model)}
                  disabled={disabled}
                  onCheckedChange={(checked) =>
                    onChange({
                      ...settings,
                      models:
                        checked === true
                          ? [...settings.models, model]
                          : settings.models.filter((m) => m !== model),
                    })
                  }
                />
                <code className="break-all">{model}</code>
              </label>
            ))}
          </div>
        ) : (
          <p className="text-muted-foreground text-sm">
            {!settings.connection_id
              ? "Choose a connection first."
              : modelsLoading
                ? "Loading models…"
                : models && models.length === 0
                  ? "This connection exposes no models."
                  : "Model list unavailable (connection unreachable?)."}
          </p>
        )}
      </fieldset>

      <div className="grid gap-4 sm:grid-cols-2">
        <div className="space-y-2">
          <Label htmlFor="llm-budget">Budget (USD)</Label>
          <Input
            id="llm-budget"
            type="number"
            min={0}
            step="0.01"
            placeholder="No cap"
            disabled={disabled}
            value={settings.budget_usd}
            onChange={(e) => onChange({ ...settings, budget_usd: e.target.value })}
          />
        </div>
        <div className="space-y-2">
          <Label htmlFor="llm-budget-duration">Budget resets every</Label>
          <Select
            id="llm-budget-duration"
            disabled={disabled}
            value={settings.budget_duration}
            onChange={(e) =>
              onChange({ ...settings, budget_duration: e.target.value as BudgetDuration })
            }
          >
            {BUDGET_DURATIONS.map((duration) => (
              <option key={duration} value={duration}>
                {duration}
              </option>
            ))}
          </Select>
        </div>
        <div className="space-y-2">
          <Label htmlFor="llm-rpm">Requests per minute</Label>
          <Input
            id="llm-rpm"
            type="number"
            min={1}
            placeholder="AI Gateway default"
            disabled={disabled}
            value={settings.rpm}
            onChange={(e) => onChange({ ...settings, rpm: e.target.value })}
          />
        </div>
        <div className="space-y-2">
          <Label htmlFor="llm-tpm">Tokens per minute</Label>
          <Input
            id="llm-tpm"
            type="number"
            min={1}
            placeholder="AI Gateway default"
            disabled={disabled}
            value={settings.tpm}
            onChange={(e) => onChange({ ...settings, tpm: e.target.value })}
          />
        </div>
      </div>
    </div>
  );
}
