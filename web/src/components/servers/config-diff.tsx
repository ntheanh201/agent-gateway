import { cn } from "@/lib/utils";

const IGNORED_FIELDS = new Set([
  "submitted_at",
  "submitted_by",
  "submitter_id",
  "created_at",
  "modified_at",
  "id",
  "logo_url",
]);

const FIELDS = [
  "name",
  "description",
  "endpoint",
  "transport",
  "auth_type",
  "auth_config",
  "headers",
  "allowed_tools",
  "logo_key",
];

const SENSITIVE_MARKERS = [
  "clientSecret",
  "access_token",
  "refresh_token",
  "api_key",
  "password",
  "secret",
];

function maskSecrets(value: unknown): unknown {
  if (Array.isArray(value)) return value.map(maskSecrets);
  if (value && typeof value === "object") {
    return Object.fromEntries(
      Object.entries(value as Record<string, unknown>).map(([key, entry]) => [
        key,
        SENSITIVE_MARKERS.some((marker) => key.includes(marker))
          ? "***MASKED***"
          : maskSecrets(entry),
      ]),
    );
  }
  return value;
}

function formatValue(value: unknown): string {
  if (value === undefined) return "undefined";
  if (value === null) return "null";
  if (typeof value === "string") return value;
  if (typeof value === "object") return JSON.stringify(maskSecrets(value), null, 2);
  return String(value);
}

function ToolDiff({
  current,
  proposed,
}: {
  current: Record<string, unknown>[] | undefined;
  proposed: Record<string, unknown>[] | undefined;
}) {
  const currentTools = Array.isArray(current) ? current : [];
  const proposedTools = Array.isArray(proposed) ? proposed : [];
  const currentByName = new Map(currentTools.map((tool) => [String(tool.name), tool]));
  const proposedByName = new Map(proposedTools.map((tool) => [String(tool.name), tool]));
  const added = proposedTools.filter((tool) => !currentByName.has(String(tool.name)));
  const removed = currentTools.filter((tool) => !proposedByName.has(String(tool.name)));
  const changed = proposedTools.filter((tool) => {
    const before = currentByName.get(String(tool.name));
    if (!before) return false;
    return JSON.stringify(before) !== JSON.stringify(tool);
  });

  return (
    <div className="space-y-2">
      <p className="text-sm font-medium">
        Proposed: {proposedTools.length} tools / Current: {currentTools.length} tools
        {changed.length > 0 ? ` (${changed.length} changed)` : ""}
      </p>
      {added.map((tool) => (
        <p key={`added-${String(tool.name)}`} className="text-sm text-green-700">
          Tool &quot;{String(tool.name)}&quot; added
        </p>
      ))}
      {removed.map((tool) => (
        <p key={`removed-${String(tool.name)}`} className="text-sm text-red-600">
          Tool &quot;{String(tool.name)}&quot; removed
        </p>
      ))}
      {changed.map((tool) => (
        <div key={`changed-${String(tool.name)}`} className="text-sm">
          <p className="font-medium">{String(tool.name)}</p>
          <span
            className={cn(
              "rounded px-1.5 py-0.5 text-xs",
              tool.enabled ? "bg-green-100 text-green-700" : "bg-muted text-muted-foreground",
            )}
          >
            {tool.enabled ? "enabled" : "disabled"}
          </span>
          <pre className="bg-muted mt-1 overflow-auto rounded p-2 text-xs">
            {JSON.stringify(maskSecrets(tool), null, 2)}
          </pre>
        </div>
      ))}
    </div>
  );
}

export function ConfigDiff({
  current,
  proposed,
}: {
  current: Record<string, unknown>;
  proposed: Record<string, unknown>;
}) {
  const changed = FIELDS.filter((field) => {
    if (IGNORED_FIELDS.has(field)) return false;
    return JSON.stringify(current[field]) !== JSON.stringify(proposed[field]);
  });

  if (changed.length === 0) {
    return <p className="text-muted-foreground text-sm">No configuration changes detected</p>;
  }

  return (
    <div className="space-y-4">
      {changed.map((field) => (
        <div key={field} className="space-y-1">
          <p className="text-sm font-medium capitalize">{field.replace(/_/g, " ")}</p>
          {field === "allowed_tools" ? (
            <ToolDiff
              current={current[field] as Record<string, unknown>[] | undefined}
              proposed={proposed[field] as Record<string, unknown>[] | undefined}
            />
          ) : (
            <div className="grid gap-2 sm:grid-cols-2">
              <div className="rounded-md border border-red-200 bg-red-50 p-2">
                <p className="text-xs font-medium text-red-700">Current</p>
                <pre className="text-xs break-words whitespace-pre-wrap">
                  {formatValue(current[field])}
                </pre>
              </div>
              <div className="rounded-md border border-green-200 bg-green-50 p-2">
                <p className="text-xs font-medium text-green-700">Proposed</p>
                <pre className="text-xs break-words whitespace-pre-wrap">
                  {formatValue(proposed[field])}
                </pre>
              </div>
            </div>
          )}
        </div>
      ))}
    </div>
  );
}
