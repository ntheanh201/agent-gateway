import { useMemo, useState } from "react";
import { Link } from "react-router-dom";
import { ExternalLink, Link2, Loader2, ShieldAlert } from "lucide-react";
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
import { CopyButton, Switch } from "@/components/tasks/ui";
import type { MustacheField } from "@/components/tasks/mustache";
import type { TaskWithMeta } from "@/components/tasks/types";
import { api } from "@/lib/api";

const EXPIRATION_OPTIONS = [
  { value: "", label: "No expiration" },
  { value: "3600", label: "1 hour" },
  { value: "86400", label: "24 hours" },
  { value: "604800", label: "7 days" },
  { value: "2592000", label: "30 days" },
  { value: "custom", label: "Custom" },
];

function exampleValue(fields: MustacheField[]): Record<string, unknown> {
  const payload: Record<string, unknown> = {};
  for (const field of fields) {
    if (field.kind === "string") {
      payload[field.name] = `<${field.name}>`;
    } else if (field.kind === "boolean") {
      payload[field.name] = false;
    } else if (field.kind === "array") {
      payload[field.name] = field.primitive ? [`<${field.name}>`] : [exampleValue(field.fields)];
    } else {
      payload[field.name] = exampleValue(field.fields);
    }
  }
  return payload;
}

export function WebhookDialog({
  open,
  onOpenChange,
  task,
  fields,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  task: TaskWithMeta | null;
  fields: MustacheField[];
}) {
  const [signed, setSigned] = useState(false);
  const [expiration, setExpiration] = useState("");
  const [customHours, setCustomHours] = useState("");
  const [signedUrl, setSignedUrl] = useState<string | null>(null);
  const [expiresAt, setExpiresAt] = useState<string | null>(null);
  const [generating, setGenerating] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const slugParts = useMemo(() => {
    const parts = task?.slug?.split("/") ?? [];
    return {
      username: parts[0] ?? "",
      taskName: parts[1] ?? task?.name ?? "",
    };
  }, [task]);

  const unsignedUrl = task
    ? `${window.location.origin}/api/webhooks/${slugParts.username}/${slugParts.taskName}`
    : "";
  const endpoint = signed && signedUrl ? signedUrl : unsignedUrl;
  const payloadExample = useMemo(() => exampleValue(fields), [fields]);
  const hasParams = fields.length > 0;
  const jsonBody = JSON.stringify(payloadExample, null, 2);

  const exampleUsage = (() => {
    if (!endpoint) return "";
    if (signed && signedUrl) {
      return hasParams
        ? `curl -X POST '${endpoint}' -H "Content-Type: application/json" -d '${jsonBody}'`
        : `curl -X POST '${endpoint}'`;
    }
    return hasParams
      ? `curl -X POST '${endpoint}' -H "Authorization: Bearer YOUR_API_TOKEN" -H "Content-Type: application/json" -d '${jsonBody}'`
      : `curl -X POST '${endpoint}' -H "Authorization: Bearer YOUR_API_TOKEN"`;
  })();

  const resetSigned = () => {
    setSignedUrl(null);
    setExpiresAt(null);
    setError(null);
  };

  const handleSignedToggle = (next: boolean) => {
    setSigned(next);
    if (!next) resetSigned();
  };

  const generateSignedUrl = async () => {
    if (!task) return;
    let expiresIn: number | undefined;
    if (expiration === "custom") {
      const hours = Number(customHours);
      if (!customHours.trim() || Number.isNaN(hours) || hours <= 0) {
        setError("Please enter a valid number of hours");
        return;
      }
      const seconds = Math.round(hours * 3600);
      if (seconds < 60 || seconds > 31536000) {
        setError("Expiration must be between 1 minute and 365 days");
        return;
      }
      expiresIn = seconds;
    } else if (expiration) {
      expiresIn = Number(expiration);
    }

    setError(null);
    setGenerating(true);
    try {
      const response = await api.post<{ url: string; expiresAt?: string }>(
        `/api/tasks/${task.id}/signed`,
        expiresIn ? { expiresIn } : {},
      );
      setSignedUrl(response.url);
      setExpiresAt(response.expiresAt ?? null);
    } catch (caught) {
      setError(caught instanceof Error ? caught.message : "Failed to generate signed URL");
    } finally {
      setGenerating(false);
    }
  };

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="max-h-[85vh] max-w-[calc(100%-2rem)] overflow-y-auto sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2">
            <Link2 className="size-5" />
            Webhook Configuration
          </DialogTitle>
          <DialogDescription>
            Trigger <span className="text-foreground font-medium">{slugParts.taskName}</span> via
            webhook
          </DialogDescription>
        </DialogHeader>

        <div className="min-w-0 space-y-5">
          <div className="space-y-2">
            <Label>Webhook Endpoint</Label>
            <div className="flex items-center gap-2">
              <Input
                readOnly
                value={endpoint}
                className="min-w-0 flex-1 font-mono text-xs"
                aria-label="Webhook Endpoint"
              />
              <CopyButton value={endpoint} size="sm" label="" />
            </div>
          </div>

          <div className="flex items-start justify-between gap-4 rounded-md border p-3">
            <div className="space-y-1">
              <p className="text-sm font-medium">Use Signed URL (no API token required)</p>
              <p className="text-muted-foreground text-xs">
                Generate a secure signed URL that doesn&apos;t require API token authentication
              </p>
            </div>
            <Switch
              checked={signed}
              onCheckedChange={handleSignedToggle}
              aria-label="Use Signed URL"
            />
          </div>

          {signed && !signedUrl ? (
            <div className="space-y-3 rounded-md border p-3">
              <div className="space-y-2">
                <Label htmlFor="webhook-expiration">Expiration</Label>
                <select
                  id="webhook-expiration"
                  className="border-input focus-visible:border-ring focus-visible:ring-ring/50 h-9 w-full rounded-md border bg-transparent px-3 text-sm shadow-xs outline-none focus-visible:ring-[3px]"
                  value={expiration}
                  onChange={(event) => setExpiration(event.target.value)}
                >
                  {EXPIRATION_OPTIONS.map((option) => (
                    <option key={option.value} value={option.value}>
                      {option.label}
                    </option>
                  ))}
                </select>
              </div>

              {expiration === "custom" ? (
                <div className="space-y-2">
                  <Label htmlFor="webhook-custom-hours">Hours until expiration</Label>
                  <Input
                    id="webhook-custom-hours"
                    type="number"
                    min={0.017}
                    max={8760}
                    step="any"
                    placeholder="e.g., 1, 24, 168"
                    value={customHours}
                    onChange={(event) => setCustomHours(event.target.value)}
                  />
                  <p className="text-muted-foreground text-xs">
                    Min: 1 minute (0.017 hours), Max: 365 days (8760 hours)
                  </p>
                </div>
              ) : null}

              <Button
                type="button"
                variant="outline"
                disabled={generating}
                onClick={() => void generateSignedUrl()}
              >
                {generating ? (
                  <Loader2 className="size-4 animate-spin" />
                ) : (
                  <ShieldAlert className="size-4" />
                )}
                {generating ? "Generating..." : "Generate Signed URL"}
              </Button>

              {error ? <p className="text-destructive text-sm">{error}</p> : null}
            </div>
          ) : null}

          {signed && signedUrl ? (
            <div className="space-y-3 rounded-md border p-3">
              <p className="text-sm">
                Expires:{" "}
                <span className="font-medium">
                  {expiresAt
                    ? new Date(expiresAt).toLocaleString(undefined, {
                        dateStyle: "medium",
                        timeStyle: "short",
                      })
                    : "Never expires"}
                </span>
              </p>
              <div className="bg-muted/60 rounded-md border p-3 text-sm">
                <p className="font-medium">Security Notice</p>
                <ul className="mt-1 list-inside list-disc space-y-1 text-xs">
                  <li>This URL is tied to YOUR account (username: {slugParts.username})</li>
                  <li>All executions will be logged under your name</li>
                  <li>Treat it like a password - don&apos;t share publicly</li>
                </ul>
              </div>
              <Button type="button" variant="outline" onClick={resetSigned}>
                Generate New URL
              </Button>
            </div>
          ) : null}

          <div className="space-y-2">
            <div className="flex items-center justify-between">
              <Label>Example Usage</Label>
              <CopyButton value={exampleUsage} label="Copy" copiedLabel="Copied!" size="sm" />
            </div>
            <pre className="bg-foreground text-background overflow-x-auto rounded-md p-3 font-mono text-xs break-words whitespace-pre-wrap">
              {exampleUsage}
            </pre>
          </div>

          <div className="bg-primary/5 border-primary/20 rounded-md border p-3 text-sm">
            <p className="font-medium">Parameters</p>
            {hasParams ? (
              <>
                <p className="text-muted-foreground mt-1 text-xs">
                  This task expects the following parameters:
                </p>
                <div className="mt-2 flex flex-wrap gap-1.5">
                  {fields.map((field) => (
                    <code
                      key={field.name}
                      className="bg-muted rounded px-1.5 py-0.5 font-mono text-xs"
                    >
                      {field.name}
                    </code>
                  ))}
                </div>
              </>
            ) : (
              <p className="text-muted-foreground mt-1 text-xs">
                This task has no parameters. Send an empty JSON body or omit the body.
              </p>
            )}
          </div>

          {!signed ? (
            <div className="space-y-2 rounded-md border p-3">
              <p className="font-medium">Need an API token?</p>
              <p className="text-muted-foreground text-xs">Manage your API tokens in Settings</p>
              <Button asChild variant="outline" size="sm">
                <Link to="/api-keys/manage">
                  Manage API Keys
                  <ExternalLink className="size-4" />
                </Link>
              </Button>
            </div>
          ) : null}
        </div>

        <DialogFooter>
          <Button variant="outline" onClick={() => onOpenChange(false)}>
            Close
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
