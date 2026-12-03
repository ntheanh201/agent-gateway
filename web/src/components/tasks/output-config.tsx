import { useState, type ReactNode } from "react";
import { ChevronDown, ChevronUp, Plus, X } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { DEFAULT_STRUCTURED_SCHEMA } from "@/components/tasks/types";
import type { TaskWithMeta } from "@/components/tasks/types";
import { JsonEditor } from "@/components/tasks/ui";
import type { TaskOutputConfig } from "@/lib/types";
import { cn } from "@/lib/utils";

export const ACTION_LABELS: Record<TaskOutputConfig["action"], string> = {
  log: "Log",
  structured: "Structured Result",
  email: "Send to an email",
  webhook: "Send to webhook",
  task: "Chain to task",
};

const SEND_ACTIONS: TaskOutputConfig["action"][] = ["email", "webhook", "task"];

interface HeaderRow {
  id: number;
  key: string;
  value: string;
}

function isJsonValid(value: string): boolean {
  if (!value.trim()) return true;
  try {
    JSON.parse(value);
    return true;
  } catch {
    return false;
  }
}

function makeAction(
  action: TaskOutputConfig["action"],
  current: TaskOutputConfig,
): TaskOutputConfig {
  switch (action) {
    case "log":
      return { action, config: {} };
    case "structured":
      return { action, config: { schema: current.config.schema || DEFAULT_STRUCTURED_SCHEMA } };
    case "email":
      return { action, config: { email: current.config.email ?? "" } };
    case "webhook":
      return {
        action,
        config: {
          url: current.config.url ?? "",
          headers: current.config.headers,
          schema: current.config.schema,
        },
      };
    case "task":
      return { action, config: { task: current.config.task ?? "" } };
  }
}

export function TaskOutputConfigPanel({
  value,
  onChange,
  tasks,
  currentTaskId,
  error,
  disabled,
}: {
  value: TaskOutputConfig;
  onChange: (value: TaskOutputConfig) => void;
  tasks: TaskWithMeta[];
  currentTaskId?: string;
  error?: string;
  disabled?: boolean;
}) {
  const [open, setOpen] = useState(false);
  const [tab, setTab] = useState<"log" | "send">(
    SEND_ACTIONS.includes(value.action) ? "send" : "log",
  );
  const [rows, setRows] = useState<HeaderRow[]>(() =>
    Object.entries(value.config.headers ?? {}).map(([key, headerValue], index) => ({
      id: index,
      key,
      value: headerValue,
    })),
  );
  const [nextRowId, setNextRowId] = useState(rows.length);

  const selectAction = (action: TaskOutputConfig["action"]) => {
    if (disabled) return;
    onChange(makeAction(action, value));
  };

  const updateConfig = (patch: Partial<TaskOutputConfig["config"]>) => {
    onChange({ ...value, config: { ...value.config, ...patch } });
  };

  const commitRows = (next: HeaderRow[]) => {
    setRows(next);
    const headers: Record<string, string> = {};
    next.forEach((row, index) => {
      headers[row.key.trim() || `__empty_${index}`] = row.value;
    });
    updateConfig({ headers });
  };

  const addRow = () => {
    setNextRowId((id) => id + 1);
    commitRows([...rows, { id: nextRowId, key: "", value: "" }]);
  };

  const updateRow = (id: number, patch: Partial<HeaderRow>) => {
    commitRows(rows.map((row) => (row.id === id ? { ...row, ...patch } : row)));
  };

  const removeRow = (id: number) => {
    commitRows(rows.filter((row) => row.id !== id));
  };

  const schemaRequired = value.action === "structured";
  const schemaInvalid = value.config.schema ? !isJsonValid(value.config.schema) : schemaRequired;

  const targetTasks = tasks.filter((task) => task.id !== currentTaskId);

  return (
    <div className="space-y-3">
      <div className="rounded-lg border">
        <button
          type="button"
          className="hover:bg-accent/5 flex w-full items-center justify-between gap-2 px-4 py-3 text-left"
          aria-expanded={open}
          onClick={() => setOpen((previous) => !previous)}
        >
          <span className="flex flex-wrap items-center gap-2 text-sm font-medium">
            Task Output Configuration ({ACTION_LABELS[value.action]})
          </span>
          {open ? <ChevronUp className="size-4" /> : <ChevronDown className="size-4" />}
        </button>

        {open ? (
          <div className="space-y-4 border-t px-4 py-4">
            <Tabs value={tab} onValueChange={(next) => setTab(next === "send" ? "send" : "log")}>
              <TabsList className="grid w-full grid-cols-2">
                <TabsTrigger value="log">Log</TabsTrigger>
                <TabsTrigger value="send">Send to...</TabsTrigger>
              </TabsList>

              <TabsContent value="log" className="mt-3 space-y-3">
                <ActionCard
                  title="Simple Log"
                  description="Return a simple text result."
                  selected={value.action === "log"}
                  onSelect={() => selectAction("log")}
                  disabled={disabled}
                />
                <ActionCard
                  title="Structured Output"
                  description="Force AI to return data matching your JSON schema."
                  selected={value.action === "structured"}
                  onSelect={() => selectAction("structured")}
                  disabled={disabled}
                >
                  <JsonEditor
                    id="structuredResultArea"
                    label="JSON Schema"
                    value={value.config.schema ?? ""}
                    onChange={(schema) => updateConfig({ schema })}
                    invalid={schemaInvalid}
                    disabled={disabled}
                  />
                </ActionCard>
              </TabsContent>

              <TabsContent value="send" className="mt-3 space-y-3">
                <ActionCard
                  title="Send Email"
                  description="Send results to an email address."
                  selected={value.action === "email"}
                  onSelect={() => selectAction("email")}
                  disabled={disabled}
                >
                  <div className="space-y-2">
                    <Label htmlFor="output-email">Email Address</Label>
                    <Input
                      id="output-email"
                      type="email"
                      placeholder="you@example.com"
                      value={value.config.email ?? ""}
                      disabled={disabled}
                      onChange={(event) => updateConfig({ email: event.target.value })}
                    />
                  </div>
                </ActionCard>

                <ActionCard
                  title="Send to Webhook"
                  description="POST results to an external webhook URL."
                  selected={value.action === "webhook"}
                  onSelect={() => selectAction("webhook")}
                  disabled={disabled}
                >
                  <div className="space-y-4">
                    <div className="space-y-2">
                      <Label htmlFor="output-webhook-url">Webhook URL</Label>
                      <Input
                        id="output-webhook-url"
                        type="url"
                        placeholder="https://api.example.com/webhook"
                        value={value.config.url ?? ""}
                        disabled={disabled}
                        onChange={(event) => updateConfig({ url: event.target.value })}
                      />
                    </div>

                    <div className="space-y-2">
                      <Label>Custom Headers (optional)</Label>
                      {rows.length > 0 ? (
                        <div className="space-y-2">
                          {rows.map((row) => (
                            <div key={row.id} className="flex items-center gap-2">
                              <Input
                                aria-label="Header name"
                                placeholder="Header name (e.g., Authorization)"
                                value={row.key}
                                disabled={disabled}
                                onChange={(event) => updateRow(row.id, { key: event.target.value })}
                              />
                              <Input
                                aria-label="Header value"
                                placeholder="Header value"
                                value={row.value}
                                disabled={disabled}
                                onChange={(event) =>
                                  updateRow(row.id, { value: event.target.value })
                                }
                              />
                              <Button
                                type="button"
                                variant="ghost"
                                size="icon"
                                aria-label="Remove header"
                                disabled={disabled}
                                onClick={() => removeRow(row.id)}
                              >
                                <X className="size-4" />
                              </Button>
                            </div>
                          ))}
                        </div>
                      ) : null}
                      <Button
                        type="button"
                        variant="outline"
                        size="sm"
                        disabled={disabled}
                        onClick={addRow}
                      >
                        <Plus className="size-4" />
                        Add Header
                      </Button>
                      <p className="text-muted-foreground text-xs">
                        Add custom HTTP headers for the webhook request
                      </p>
                    </div>

                    <JsonEditor
                      id="webhookSchemaArea"
                      label="Custom Schema (optional)"
                      value={value.config.schema ?? ""}
                      onChange={(schema) => updateConfig({ schema })}
                      invalid={!!value.config.schema && !isJsonValid(value.config.schema)}
                      disabled={disabled}
                    />
                  </div>
                </ActionCard>

                <ActionCard
                  title="Chain to Another Task"
                  description="Pass results to another task for further processing."
                  selected={value.action === "task"}
                  onSelect={() => selectAction("task")}
                  disabled={disabled}
                >
                  <div className="space-y-2">
                    <Label htmlFor="output-task">Target Task</Label>
                    <select
                      id="output-task"
                      className="border-input focus-visible:border-ring focus-visible:ring-ring/50 h-9 w-full rounded-md border bg-transparent px-3 text-sm shadow-xs outline-none focus-visible:ring-[3px] disabled:cursor-not-allowed disabled:opacity-50"
                      value={value.config.task ?? ""}
                      disabled={disabled}
                      onChange={(event) => updateConfig({ task: event.target.value })}
                    >
                      <option value="">Select a task to chain to</option>
                      {targetTasks.map((task) => (
                        <option key={task.id} value={task.slug}>
                          {task.name} ({task.slug})
                        </option>
                      ))}
                    </select>
                    {targetTasks.length === 0 ? (
                      <p className="text-muted-foreground text-xs">No tasks available</p>
                    ) : null}
                    <p className="text-muted-foreground text-xs">
                      Select a task to chain to. The target task will receive the output of this
                      task as input.
                    </p>
                  </div>
                </ActionCard>
              </TabsContent>
            </Tabs>
          </div>
        ) : null}
      </div>

      {error ? (
        <div className="border-destructive/20 bg-destructive/10 text-destructive rounded-md border p-3 text-sm">
          {error}
        </div>
      ) : null}
    </div>
  );
}

function ActionCard({
  title,
  description,
  selected,
  onSelect,
  disabled,
  children,
}: {
  title: string;
  description: string;
  selected: boolean;
  onSelect: () => void;
  disabled?: boolean;
  children?: ReactNode;
}) {
  return (
    <div
      className={cn(
        "rounded-lg border p-4 transition-colors",
        selected ? "border-primary bg-primary/5" : "hover:bg-muted/40",
        disabled && "opacity-60",
      )}
    >
      <button
        type="button"
        className="w-full text-left"
        aria-pressed={selected}
        disabled={disabled}
        onClick={onSelect}
      >
        <div className="flex items-center justify-between gap-2">
          <span className="text-sm font-medium">{title}</span>
          <Badge variant={selected ? "default" : "outline"}>
            {selected ? "Selected" : "Select"}
          </Badge>
        </div>
        <p className="text-muted-foreground mt-1 text-xs">{description}</p>
      </button>
      {selected && children ? <div className="mt-4 space-y-3">{children}</div> : null}
    </div>
  );
}
