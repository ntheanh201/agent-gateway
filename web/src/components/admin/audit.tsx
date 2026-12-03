import type { ReactNode } from "react";
import { humanize } from "@/lib/utils";

export const AUDIT_EVENT_LABELS: Record<string, string> = {
  server_registration_submitted: "Server Registration Submitted",
  server_registration_approved: "Server Registration Approved",
  server_registration_rejected: "Server Registration Rejected",
  profile_created: "Profile Created",
  profile_updated: "Profile Updated",
  profile_deleted: "Profile Deleted",
  server_installed_into_profile: "Server Installed",
  profile_server_enabled: "Server Enabled",
  profile_server_disabled: "Server Disabled",
  auth_client_registered: "OAuth Client Registered",
  auth_client_deleted: "OAuth Client Deleted",
  auth_client_authorization_revoked: "OAuth Authorization Revoked",
  api_key_created: "API Key Created",
  api_key_deleted: "API Key Deleted",
  tool_call_executed: "Tool Call Executed",
};

export const AUDIT_EVENT_VALUES = Object.keys(AUDIT_EVENT_LABELS);

export function auditEventLabel(event: string): string {
  return AUDIT_EVENT_LABELS[event] ?? humanize(event);
}

export function auditDetailPreview(details: Record<string, unknown> | null | undefined): ReactNode {
  if (!details || Object.keys(details).length === 0) {
    return <span className="text-muted-foreground text-sm">No additional details</span>;
  }
  const parts: Array<{ label: string; value: unknown }> = [
    { label: "Server", value: details.server_name },
    { label: "Profile", value: details.profile_name },
    { label: "Tool", value: details.tool_name },
    { label: "Client", value: details.client_name },
  ];
  const present = parts.filter(
    (part) => part.value !== undefined && part.value !== null && part.value !== "",
  );
  return (
    <div className="space-y-0.5 text-xs">
      {present.map((part) => (
        <div key={part.label}>
          <span className="text-muted-foreground">{part.label}: </span>
          <span>{String(part.value)}</span>
        </div>
      ))}
    </div>
  );
}

export function formatDetailValue(key: string, value: unknown): ReactNode {
  if (value === null || value === undefined) {
    return <span className="text-muted-foreground">N/A</span>;
  }
  if (typeof value === "object") {
    return (
      <pre className="bg-muted/60 overflow-x-auto rounded-md p-2 font-mono text-xs whitespace-pre-wrap">
        {JSON.stringify(value, null, 2)}
      </pre>
    );
  }
  if (typeof value === "boolean") {
    return <span>{value ? "Yes" : "No"}</span>;
  }
  const lowerKey = key.toLowerCase();
  if (lowerKey.includes("date") || lowerKey.includes("time") || lowerKey === "expires_at") {
    const date = new Date(String(value));
    if (!Number.isNaN(date.getTime())) {
      return <span>{date.toLocaleString()}</span>;
    }
  }
  const stringValue = String(value);
  if (key === "method" || key === "url") {
    return <span className="font-mono text-sm">{stringValue}</span>;
  }
  return <span>{stringValue}</span>;
}
