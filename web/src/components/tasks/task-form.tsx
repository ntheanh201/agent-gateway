import { useEffect, useMemo, useState, type FormEvent } from "react";
import { useNavigate } from "react-router-dom";
import { AlertTriangle, Loader2, Save, Settings2, Sparkles } from "lucide-react";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select } from "@/components/ui/select";
import { PageContainer } from "@/components/common/page-header";
import { TaskOutputConfigPanel } from "@/components/tasks/output-config";
import { collectParamNames, parsePromptParams } from "@/components/tasks/mustache";
import { Switch } from "@/components/tasks/ui";
import { DEFAULT_MAX_TOKENS } from "@/components/tasks/types";
import type { TaskWithMeta } from "@/components/tasks/types";
import { api } from "@/lib/api";
import type { ModelProvider, Profile, TaskOutputConfig } from "@/lib/types";

interface TaskFormFields {
  name: string;
  description: string;
  prompt_template: string;
  default_profile_id: string;
  default_model_provider_id: string;
  max_tokens: string;
  temperature: string;
}

const EMPTY_FORM: TaskFormFields = {
  name: "",
  description: "",
  prompt_template: "",
  default_profile_id: "",
  default_model_provider_id: "",
  max_tokens: String(DEFAULT_MAX_TOKENS),
  temperature: "",
};

const DEFAULT_OUTPUT_CONFIG: TaskOutputConfig = { action: "log", config: {} };

function dropEmptyHeaders(config: TaskOutputConfig["config"]): TaskOutputConfig["config"] {
  if (!config.headers) return config;
  const headers = Object.fromEntries(
    Object.entries(config.headers).filter(
      ([key, value]) => !key.startsWith("__empty_") && key.trim() !== "" && value !== "",
    ),
  );
  const rest = { ...config };
  delete rest.headers;
  return Object.keys(headers).length > 0 ? { ...rest, headers } : rest;
}

export function TaskForm({ mode, taskId }: { mode: "create" | "edit"; taskId?: string }) {
  const navigate = useNavigate();
  const isEdit = mode === "edit";
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [submitting, setSubmitting] = useState(false);
  const [profiles, setProfiles] = useState<Profile[]>([]);
  const [providers, setProviders] = useState<ModelProvider[]>([]);
  const [tasks, setTasks] = useState<TaskWithMeta[]>([]);
  const [form, setForm] = useState<TaskFormFields>(EMPTY_FORM);
  const [outputConfig, setOutputConfig] = useState<TaskOutputConfig>(DEFAULT_OUTPUT_CONFIG);
  const [isActive, setIsActive] = useState(true);
  const [slug, setSlug] = useState("");

  useEffect(() => {
    let cancelled = false;
    const load = async () => {
      setLoading(true);
      setError(null);
      try {
        const [profilesResponse, providersResponse, tasksResponse] = await Promise.all([
          api.get<{ profiles: Profile[] }>("/api/profiles"),
          api.get<{ providers: ModelProvider[] }>("/api/model-providers"),
          api.get<{ tasks: TaskWithMeta[] }>("/api/tasks"),
        ]);
        if (cancelled) return;
        setProfiles(profilesResponse.profiles ?? []);
        setProviders(providersResponse.providers ?? []);
        setTasks(tasksResponse.tasks ?? []);

        if (isEdit && taskId) {
          const task = await api.get<TaskWithMeta>(`/api/tasks/${taskId}`);
          if (cancelled) return;
          setForm({
            name: task.name ?? "",
            description: task.description ?? "",
            prompt_template: task.prompt_template ?? "",
            default_profile_id: task.default_profile_id ?? "",
            default_model_provider_id: task.default_model_provider_id ?? "",
            max_tokens: String(
              typeof task.settings?.max_tokens === "number"
                ? task.settings.max_tokens
                : DEFAULT_MAX_TOKENS,
            ),
            temperature:
              typeof task.settings?.temperature === "number"
                ? String(task.settings.temperature)
                : "",
          });
          setOutputConfig(task.output_config ?? DEFAULT_OUTPUT_CONFIG);
          setIsActive(task.is_active ?? true);
          setSlug(task.slug ?? "");
        }
      } catch (caught) {
        if (cancelled) return;
        setError(caught instanceof Error ? caught.message : "Failed to load data");
      } finally {
        if (!cancelled) setLoading(false);
      }
    };
    void load();
    return () => {
      cancelled = true;
    };
  }, [isEdit, taskId]);

  const promptFields = useMemo(
    () => parsePromptParams(form.prompt_template),
    [form.prompt_template],
  );
  const detectedNames = useMemo(() => collectParamNames(promptFields), [promptFields]);

  const canSubmit =
    !submitting &&
    form.name.trim() !== "" &&
    form.prompt_template.trim() !== "" &&
    form.default_profile_id !== "" &&
    form.default_model_provider_id !== "";

  const updateForm = (patch: Partial<TaskFormFields>) => {
    setForm((previous) => ({ ...previous, ...patch }));
  };

  const handleSubmit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (!canSubmit) return;

    if (outputConfig.action === "email" && !outputConfig.config.email?.trim()) {
      setError("Email address is required");
      return;
    }
    if (outputConfig.config.schema) {
      try {
        JSON.parse(outputConfig.config.schema);
      } catch {
        setError("Invalid JSON schema");
        return;
      }
    } else if (outputConfig.action === "structured") {
      setError("Invalid JSON schema");
      return;
    }

    setError(null);
    setSubmitting(true);
    try {
      const settings: Record<string, number> = {
        max_tokens: Number(form.max_tokens) || DEFAULT_MAX_TOKENS,
      };
      if (form.temperature.trim() !== "" && !Number.isNaN(Number(form.temperature))) {
        settings.temperature = Number(form.temperature);
      }

      const body: Record<string, unknown> = {
        name: form.name.trim(),
        description: form.description.trim() || undefined,
        prompt_template: form.prompt_template,
        default_profile_id: form.default_profile_id,
        default_model_provider_id: form.default_model_provider_id,
        settings,
        output_config: {
          action: outputConfig.action,
          config: dropEmptyHeaders(outputConfig.config),
        },
      };
      if (isEdit) body.is_active = isActive;

      if (isEdit && taskId) {
        await api.put(`/api/tasks/${taskId}`, body);
      } else {
        const created = await api.post<{ id: string }>("/api/tasks", body);
        if (!isActive && created?.id) {
          // POST rejects unknown top-level keys, so apply the initial active state separately.
          await api.put(`/api/tasks/${created.id}`, { is_active: false });
        }
      }
      navigate("/tasks/manage");
    } catch (caught) {
      const fallback = isEdit ? "Failed to update task" : "Failed to create task";
      setError(caught instanceof Error ? caught.message : fallback);
    } finally {
      setSubmitting(false);
    }
  };

  if (loading) {
    return (
      <PageContainer>
        <div className="text-muted-foreground flex items-center justify-center gap-2 py-16 text-sm">
          <Loader2 className="size-5 animate-spin" />
          Loading...
        </div>
      </PageContainer>
    );
  }

  return (
    <PageContainer>
      <div className="space-y-1">
        <h1 className="text-2xl font-semibold tracking-tight">
          {isEdit ? "Edit Task" : "Create New Task"}
        </h1>
        <p className="text-muted-foreground text-sm">
          {isEdit
            ? "Update your task configuration"
            : "Set up a new automated task with AI assistant capabilities"}
        </p>
      </div>

      <Card>
        <CardHeader>
          <CardTitle>Task Configuration</CardTitle>
          <CardDescription>
            Define the task parameters, prompt, and execution settings
          </CardDescription>
        </CardHeader>
        <CardContent>
          <form className="space-y-6" onSubmit={(event) => void handleSubmit(event)}>
            {error ? (
              <Alert variant="destructive">
                <AlertTriangle className="size-4" />
                <AlertDescription>{error}</AlertDescription>
              </Alert>
            ) : null}

            <div className="space-y-2">
              <Label htmlFor="name">Task Name</Label>
              <Input
                id="name"
                value={form.name}
                required
                placeholder="e.g. Customer Email Responder"
                onChange={(event) => updateForm({ name: event.target.value })}
              />
              {isEdit && slug ? (
                <p className="text-muted-foreground text-xs">
                  Slug: <code className="bg-muted rounded px-1 py-0.5">{slug}</code>{" "}
                  <span>Note: The slug will be updated if you change the task name.</span>
                </p>
              ) : null}
            </div>

            <div className="space-y-2">
              <Label htmlFor="description">Description (Optional)</Label>
              <Input
                id="description"
                value={form.description}
                placeholder="Brief description of what this task does"
                onChange={(event) => updateForm({ description: event.target.value })}
              />
            </div>

            <div className="space-y-2">
              <Label htmlFor="prompt_template">Prompt Template</Label>
              <PromptEditor
                id="prompt_template"
                value={form.prompt_template}
                onChange={(value) => updateForm({ prompt_template: value })}
              />
              <p className="text-muted-foreground text-xs">
                Variables can be passed when running the task. Use{" "}
                <code className="bg-muted rounded px-1 py-0.5">{"{{variable_name}}"}</code> syntax
                to reference them in your prompt.
              </p>
              <div className="text-muted-foreground flex flex-wrap items-center gap-1.5 text-xs">
                <Sparkles className="size-3.5" />
                <span>Examples:</span>
                <code className="bg-muted rounded px-1 py-0.5">{"{{name}}"}</code>
                <code className="bg-muted rounded px-1 py-0.5">{"{{user.email}}"}</code>
                <code className="bg-muted rounded px-1 py-0.5">{"{{#items}}...{{/items}}"}</code>
              </div>
              {detectedNames.length > 0 ? (
                <div className="bg-primary/5 border-primary/20 rounded-md border p-3">
                  <p className="text-sm font-medium">Detected parameters:</p>
                  <div className="mt-2 flex flex-wrap gap-1.5">
                    {detectedNames.map((name) => (
                      <code key={name} className="bg-muted rounded px-1.5 py-0.5 font-mono text-xs">
                        {name}
                      </code>
                    ))}
                  </div>
                </div>
              ) : null}
            </div>

            <div className="grid gap-4 md:grid-cols-2">
              <div className="space-y-2">
                <Label htmlFor="default_profile_id">Default Profile</Label>
                <Select
                  id="default_profile_id"
                  value={form.default_profile_id}
                  onChange={(event) => updateForm({ default_profile_id: event.target.value })}
                >
                  <option value="">Select a profile from your configured profiles</option>
                  {profiles.map((profile) => (
                    <option key={profile.id} value={profile.id}>
                      {profile.name}
                    </option>
                  ))}
                </Select>
              </div>

              <div className="space-y-2">
                <Label htmlFor="default_model_provider_id">Default Model Provider</Label>
                <Select
                  id="default_model_provider_id"
                  value={form.default_model_provider_id}
                  onChange={(event) =>
                    updateForm({ default_model_provider_id: event.target.value })
                  }
                >
                  <option value="">Choose a model provider</option>
                  {providers.map((provider) => (
                    <option key={provider.id} value={provider.id}>
                      {provider.name} ({provider.settings?.model})
                    </option>
                  ))}
                </Select>
              </div>
            </div>

            <div className="space-y-3 rounded-lg border p-4">
              <div className="flex items-center gap-2">
                <Settings2 className="size-4" />
                <p className="text-sm font-medium">Execution Settings</p>
              </div>
              <div className="grid gap-4 md:grid-cols-2">
                <div className="space-y-2">
                  <Label htmlFor="max_tokens">Max Tokens</Label>
                  <Input
                    id="max_tokens"
                    type="number"
                    min={1}
                    value={form.max_tokens}
                    onChange={(event) => updateForm({ max_tokens: event.target.value })}
                  />
                </div>
                <div className="space-y-2">
                  <Label htmlFor="temperature">Temperature</Label>
                  <Input
                    id="temperature"
                    type="number"
                    min={0}
                    max={2}
                    step={0.1}
                    placeholder="e.g. 0.7"
                    value={form.temperature}
                    onChange={(event) => updateForm({ temperature: event.target.value })}
                  />
                </div>
              </div>
            </div>

            <div className="flex items-start justify-between gap-4 rounded-lg border p-4">
              <div className="space-y-1">
                <Label htmlFor="is_active">Active</Label>
                <p className="text-muted-foreground text-xs">Inactive tasks cannot be run.</p>
              </div>
              <Switch
                id="is_active"
                checked={isActive}
                onCheckedChange={setIsActive}
                aria-label="Active"
              />
            </div>

            <TaskOutputConfigPanel
              value={outputConfig}
              onChange={setOutputConfig}
              tasks={tasks}
              currentTaskId={taskId}
              disabled={submitting}
            />

            <div className="flex flex-wrap justify-end gap-2">
              <Button
                type="button"
                variant="outline"
                disabled={submitting}
                onClick={() => navigate("/tasks/manage")}
              >
                Cancel
              </Button>
              <Button type="submit" disabled={!canSubmit}>
                {submitting ? (
                  <Loader2 className="size-4 animate-spin" />
                ) : (
                  <Save className="size-4" />
                )}
                {submitting
                  ? isEdit
                    ? "Updating..."
                    : "Creating..."
                  : isEdit
                    ? "Update Task"
                    : "Create Task"}
              </Button>
            </div>
          </form>
        </CardContent>
      </Card>
    </PageContainer>
  );
}

function PromptEditor({
  id,
  value,
  onChange,
}: {
  id: string;
  value: string;
  onChange: (value: string) => void;
}) {
  const lineCount = Math.max(value.split("\n").length, 8);
  return (
    <div className="border-input flex overflow-hidden rounded-md border">
      <pre
        aria-hidden="true"
        className="bg-muted/50 text-muted-foreground min-h-[200px] shrink-0 px-2 py-2.5 text-right font-mono text-sm select-none"
      >
        {Array.from({ length: lineCount }, (_, index) => index + 1).join("\n")}
      </pre>
      <textarea
        id={id}
        value={value}
        spellCheck={false}
        className="bg-muted/20 min-h-[200px] w-full resize-y px-3 py-2.5 font-mono text-sm outline-none"
        placeholder="Write your prompt template here. Use {{variables}} for parameters."
        onChange={(event) => onChange(event.target.value)}
      />
    </div>
  );
}
