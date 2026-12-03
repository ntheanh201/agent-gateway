import { useState, type ReactNode } from "react";
import { Braces, Play, Plus, Trash2 } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Switch } from "@/components/tasks/ui";
import type { MustacheField } from "@/components/tasks/mustache";
import { cn } from "@/lib/utils";

export type ParameterValues = Record<string, unknown>;

function capitalize(name: string): string {
  const spaced = name.replace(/_/g, " ");
  return spaced.charAt(0).toUpperCase() + spaced.slice(1);
}

export function defaultFieldValue(field: MustacheField): unknown {
  switch (field.kind) {
    case "string":
      return "";
    case "boolean":
      return false;
    case "object":
      return defaultValues(field.fields);
    case "array":
      return [];
  }
}

export function defaultValues(fields: MustacheField[]): ParameterValues {
  const values: ParameterValues = {};
  for (const field of fields) values[field.name] = defaultFieldValue(field);
  return values;
}

export function buildPayload(fields: MustacheField[], values: ParameterValues): ParameterValues {
  const payload: ParameterValues = {};
  for (const field of fields) {
    const raw = values[field.name];
    if (field.kind === "array") {
      const list = Array.isArray(raw) ? raw : [];
      payload[field.name] = field.primitive
        ? list.map((item) => (typeof item === "string" ? item : ""))
        : list.map((item) => buildPayload(field.fields, (item as ParameterValues) ?? {}));
      continue;
    }
    if (field.kind === "object") {
      payload[field.name] = buildPayload(field.fields, (raw as ParameterValues) ?? {});
      continue;
    }
    payload[field.name] = raw ?? defaultFieldValue(field);
  }
  return payload;
}

function validateField(field: MustacheField, value: unknown, path: string): string[] {
  if (field.kind === "string") {
    return typeof value === "string" && value.trim() !== "" ? [] : [`${path} is required`];
  }
  if (field.kind === "array" && !field.primitive) {
    const items = Array.isArray(value) ? value : [];
    return items.flatMap((item, index) =>
      validateFields(field.fields, (item as ParameterValues) ?? {}, `${path}[${index + 1}]`),
    );
  }
  if (field.kind === "array" && field.primitive) {
    const items = Array.isArray(value) ? value : [];
    return items.flatMap((item, index) =>
      typeof item === "string" && item.trim() !== "" ? [] : [`${path}[${index + 1}] is required`],
    );
  }
  if (field.kind === "object") {
    return validateFields(field.fields, (value as ParameterValues) ?? {}, path);
  }
  return [];
}

export function validateParameterValues(
  fields: MustacheField[],
  values: ParameterValues,
): string[] {
  return validateFields(fields, values, "");
}

function validateFields(
  fields: MustacheField[],
  values: ParameterValues,
  prefix: string,
): string[] {
  const errors: string[] = [];
  for (const field of fields) {
    const path = prefix ? `${prefix}.${field.name}` : capitalize(field.name);
    errors.push(...validateField(field, values[field.name], path));
  }
  return errors;
}

function updateValue(values: ParameterValues, fieldName: string, next: unknown): ParameterValues {
  return { ...values, [fieldName]: next };
}

export function ParameterForm({
  fields,
  values,
  onChange,
}: {
  fields: MustacheField[];
  values: ParameterValues;
  onChange: (values: ParameterValues) => void;
}) {
  if (fields.length === 0) {
    return <p className="text-muted-foreground text-sm">This task has no parameters.</p>;
  }
  return (
    <div className="space-y-4">
      {fields.map((field) => (
        <FieldRenderer
          key={field.name}
          field={field}
          value={values[field.name]}
          onChange={(next) => onChange(updateValue(values, field.name, next))}
        />
      ))}
    </div>
  );
}

function FieldRenderer({
  field,
  value,
  onChange,
}: {
  field: MustacheField;
  value: unknown;
  onChange: (value: unknown) => void;
}) {
  if (field.kind === "string") {
    return (
      <div className="space-y-2">
        <Label htmlFor={`param-${field.name}`}>{capitalize(field.name)}</Label>
        <Input
          id={`param-${field.name}`}
          value={typeof value === "string" ? value : ""}
          placeholder={`Enter ${capitalize(field.name).toLowerCase()}`}
          onChange={(event) => onChange(event.target.value)}
        />
      </div>
    );
  }

  if (field.kind === "boolean") {
    return (
      <div className="flex items-center gap-3">
        <Switch
          checked={Boolean(value)}
          onCheckedChange={onChange}
          aria-label={capitalize(field.name)}
        />
        <span className="text-sm font-medium">{capitalize(field.name)}</span>
      </div>
    );
  }

  if (field.kind === "object") {
    return (
      <div className="rounded-lg border p-4">
        <p className="mb-3 text-sm font-semibold">{capitalize(field.name)}</p>
        <ParameterForm
          fields={field.fields}
          values={(value as ParameterValues) ?? {}}
          onChange={onChange}
        />
      </div>
    );
  }

  const list = Array.isArray(value) ? value : [];
  const addItem = () => {
    if (field.primitive) {
      onChange([...list, ""]);
    } else {
      onChange([...list, defaultValues(field.fields)]);
    }
  };
  const removeItem = (index: number) => {
    onChange(list.filter((_, itemIndex) => itemIndex !== index));
  };
  const updateItem = (index: number, next: unknown) => {
    onChange(list.map((item, itemIndex) => (itemIndex === index ? next : item)));
  };

  return (
    <div className="rounded-lg border p-4">
      <div className="mb-3 flex items-center justify-between gap-2">
        <p className="text-sm font-semibold">{capitalize(field.name)}</p>
        <Button type="button" variant="outline" size="sm" onClick={addItem}>
          <Plus className="size-4" />
          Add
        </Button>
      </div>
      {list.length === 0 ? (
        <p className="text-muted-foreground text-sm">
          No items yet. Click &quot;Add&quot; to create one.
        </p>
      ) : (
        <div className="space-y-4">
          {list.map((item, index) => (
            <div key={index} className={cn("space-y-3", index > 0 && "border-t pt-4")}>
              <div className="flex items-center justify-between">
                <p className="text-muted-foreground text-xs font-medium">Item {index + 1}</p>
                <Button
                  type="button"
                  variant="ghost"
                  size="icon"
                  aria-label={`Remove item ${index + 1}`}
                  onClick={() => removeItem(index)}
                >
                  <Trash2 className="size-4" />
                </Button>
              </div>
              {field.primitive ? (
                <Input
                  aria-label={`Item ${index + 1}`}
                  value={typeof item === "string" ? item : ""}
                  onChange={(event) => updateItem(index, event.target.value)}
                />
              ) : (
                <ParameterForm
                  fields={field.fields}
                  values={(item as ParameterValues) ?? {}}
                  onChange={(next) => updateItem(index, next)}
                />
              )}
            </div>
          ))}
        </div>
      )}
    </div>
  );
}

export function TaskParametersDialog({
  open,
  onOpenChange,
  taskName,
  fields,
  onRun,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  taskName: string;
  fields: MustacheField[];
  onRun: (payload: ParameterValues) => Promise<void>;
}) {
  const [values, setValues] = useState<ParameterValues>(() => defaultValues(fields));
  const [errors, setErrors] = useState<string[]>([]);
  const [busy, setBusy] = useState(false);

  const handleOpenChange = (next: boolean) => {
    if (busy) return;
    if (!next) {
      setValues(defaultValues(fields));
      setErrors([]);
    }
    onOpenChange(next);
  };

  const handleRun = async () => {
    const nextErrors = validateParameterValues(fields, values);
    if (nextErrors.length > 0) {
      setErrors(nextErrors);
      return;
    }
    setErrors([]);
    setBusy(true);
    try {
      await onRun(buildPayload(fields, values));
      setValues(defaultValues(fields));
      onOpenChange(false);
    } catch {
      // Keep the dialog open so the caller can surface the API error.
    } finally {
      setBusy(false);
    }
  };

  return (
    <Dialog open={open} onOpenChange={handleOpenChange}>
      <DialogContent className="max-h-[80vh] max-w-lg overflow-y-auto">
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2">
            <Braces className="size-5" />
            Task Parameters
          </DialogTitle>
          <DialogDescription>
            Provide parameters for <span className="text-foreground font-medium">{taskName}</span>
          </DialogDescription>
        </DialogHeader>

        <ParameterForm fields={fields} values={values} onChange={setValues} />

        {errors.length > 0 ? (
          <div className="border-destructive/20 bg-destructive/10 text-destructive rounded-md border p-3 text-sm">
            <p className="font-medium">Please fill in all required parameters.</p>
            <ul className="mt-1 list-inside list-disc text-xs">
              {errors.map((error) => (
                <li key={error}>{error}</li>
              ))}
            </ul>
          </div>
        ) : null}

        <DialogFooter>
          <Button
            type="button"
            variant="outline"
            disabled={busy}
            onClick={() => handleOpenChange(false)}
          >
            Cancel
          </Button>
          <Button type="button" disabled={busy} onClick={() => void handleRun()}>
            {busy ? (
              <span className="border-primary-foreground/40 border-t-primary-foreground size-4 animate-spin rounded-full border-2" />
            ) : (
              <Play className="size-4" />
            )}
            Run Task
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

/** Render a read-only nested preview of the payload shape for the webhook modal. */
export function ParameterPreview({ fields }: { fields: MustacheField[] }): ReactNode {
  if (fields.length === 0) return null;
  return (
    <div className="flex flex-wrap gap-1.5">
      {fields.map((field) => (
        <code key={field.name} className="bg-muted rounded px-1.5 py-0.5 font-mono text-xs">
          {field.name}
        </code>
      ))}
    </div>
  );
}
