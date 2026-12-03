import { useEffect, useState } from "react";
import { useNavigate, useParams } from "react-router-dom";
import { Activity, Braces, Clock, Send } from "lucide-react";
import { api } from "@/lib/api";
import type { AuditLogEntry, AuditLogsResponse } from "@/components/admin/types";
import { auditEventLabel, formatDetailValue } from "@/components/admin/audit";
import { PageContainer, PageHeader } from "@/components/common/page-header";
import { Badge } from "@/components/ui/badge";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { LoadingState } from "@/components/common/page-header";

export default function ActivityAuditLogDetailPage() {
  const { logId } = useParams<{ logId: string }>();
  const navigate = useNavigate();
  const [log, setLog] = useState<AuditLogEntry | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    if (!logId) {
      navigate("/admin/activity/platform-audit");
      return;
    }
    let active = true;
    setLoading(true);
    setError(null);
    api
      .get<AuditLogEntry>(`/api/admin/audit-logs/${logId}`)
      .then((data) => {
        if (!active) return;
        const candidate = data as AuditLogEntry & { log?: AuditLogEntry };
        setLog(candidate.log ?? candidate);
      })
      .catch(async (detailError: unknown) => {
        // Fall back to the list endpoint for servers that do not expose a detail route.
        try {
          const data = await api.get<AuditLogsResponse>("/api/admin/audit-logs", { limit: 1000 });
          const found = (data.logs ?? []).find((entry) => entry.id === logId);
          if (!active) return;
          if (found) {
            setLog(found);
            return;
          }
          setError("Audit log not found");
        } catch {
          if (!active) return;
          setError(detailError instanceof Error ? detailError.message : "Audit log not found");
        }
      })
      .finally(() => {
        if (active) setLoading(false);
      });
    return () => {
      active = false;
    };
  }, [logId, navigate]);

  if (loading) {
    return (
      <PageContainer>
        <LoadingState label="Loading audit log..." />
      </PageContainer>
    );
  }

  if (error || !log) {
    return (
      <PageContainer>
        <div className="flex flex-col items-center justify-center py-24 text-center">
          <Activity className="text-muted-foreground mb-4 size-12" />
          <h3 className="mb-2 text-lg font-medium">Audit Log Not Found</h3>
          <p className="text-muted-foreground">
            {error ?? "The requested audit log could not be found."}
          </p>
        </div>
      </PageContainer>
    );
  }

  const details = log.details ?? {};
  const detailEntries = Object.entries(details);

  return (
    <PageContainer>
      <PageHeader
        title="Audit Log Detail"
        description="Detailed information about this audit event"
      />

      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2 text-lg">
            <Activity className="size-5" />
            Event Summary
          </CardTitle>
        </CardHeader>
        <CardContent className="grid gap-4 sm:grid-cols-3">
          <div className="space-y-1">
            <p className="text-muted-foreground text-sm">Event Type</p>
            <Badge variant="outline">{auditEventLabel(log.event)}</Badge>
          </div>
          <div className="space-y-1">
            <p className="text-muted-foreground text-sm">Event ID</p>
            <p className="font-mono text-sm break-all">{log.id}</p>
          </div>
          <div className="space-y-1">
            <p className="text-muted-foreground text-sm">Timestamp</p>
            <p className="flex items-center gap-1 text-sm">
              <Clock className="text-muted-foreground size-3.5" />
              {new Date(log.timestamp).toLocaleString()}
            </p>
          </div>
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2 text-lg">
            <Send className="size-5" />
            User Information
          </CardTitle>
        </CardHeader>
        <CardContent className="grid gap-4 sm:grid-cols-2">
          <div className="space-y-1">
            <p className="text-muted-foreground text-sm">User ID</p>
            <p className="font-mono text-sm break-all">{log.user_id}</p>
          </div>
          <div className="space-y-1">
            <p className="text-muted-foreground text-sm">User Email</p>
            <p className="text-sm">{log.user_email}</p>
          </div>
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2 text-lg">
            <Braces className="size-5" />
            Event Details
          </CardTitle>
          <CardDescription>Additional context and metadata for this audit event</CardDescription>
        </CardHeader>
        <CardContent>
          {detailEntries.length === 0 ? (
            <div className="text-muted-foreground flex flex-col items-center gap-2 py-8 text-center text-sm">
              <Braces className="size-8" />
              No additional details available for this event.
            </div>
          ) : (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead className="w-1/3">Property</TableHead>
                  <TableHead>Value</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {detailEntries.map(([key, value]) => (
                  <TableRow key={key}>
                    <TableCell className="align-top font-medium">
                      {key
                        .replace(/_/g, " ")
                        .replace(/\b\w/g, (character) => character.toUpperCase())}
                    </TableCell>
                    <TableCell className="align-top">{formatDetailValue(key, value)}</TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          )}
        </CardContent>
      </Card>
    </PageContainer>
  );
}
