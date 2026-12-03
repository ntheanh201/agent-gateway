import { useCallback, useEffect, useState } from "react";
import {
  Check,
  ChevronDown,
  ChevronRight,
  Clock,
  Loader2,
  RefreshCw,
  Send,
  Shield,
  TriangleAlert,
  X,
} from "lucide-react";
import { api } from "@/lib/api";
import { formatDate, parseError } from "@/lib/utils";
import { PageContainer, PageHeader } from "@/components/common/page-header";
import { ServerLogo, serverLogoUrl } from "@/components/servers/server-logo";
import { Button } from "@/components/ui/button";
import { Badge } from "@/components/ui/badge";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Label } from "@/components/ui/label";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { Textarea } from "@/components/ui/textarea";
import { ConfigDiff } from "@/components/servers/config-diff";
import type { RegistryServer } from "@/components/servers/types";

type ReviewAction = "approved" | "rejected";

function StatusBadge({ status }: { status: string }) {
  if (status === "pending") {
    return (
      <Badge variant="secondary" className="gap-1">
        <Clock className="size-3" />
        Pending Review
      </Badge>
    );
  }
  if (status === "rejected") {
    return (
      <Badge variant="destructive" className="gap-1">
        <X className="size-3" />
        Rejected
      </Badge>
    );
  }
  return <Badge variant="outline">{status.charAt(0).toUpperCase() + status.slice(1)}</Badge>;
}

function ServerCard({
  server,
  canReview,
  onReview,
}: {
  server: RegistryServer;
  canReview: boolean;
  onReview?: (server: RegistryServer, action: ReviewAction) => void;
}) {
  const [diffOpen, setDiffOpen] = useState(false);
  const canShowDiff =
    canReview && server.review_type === "update" && Boolean(server.proposed_config);
  const current: Record<string, unknown> = {
    name: server.name,
    description: server.description,
    endpoint: server.endpoint,
    transport: server.transport,
    auth_type: server.auth_type,
    auth_config: server.auth_config,
    headers: server.headers,
    allowed_tools: server.allowed_tools,
    logo_key: server.logo_key,
  };

  return (
    <Card>
      <CardHeader>
        <div className="flex flex-wrap items-start justify-between gap-3">
          <div className="flex items-center gap-2">
            <ServerLogo src={serverLogoUrl(server)} name={server.name} className="h-6 w-10" />
            <CardTitle>{server.name}</CardTitle>
            <StatusBadge status={server.status} />
          </div>
          {canReview && server.status === "pending" && onReview ? (
            <div className="flex items-center gap-2">
              <Button size="sm" onClick={() => onReview(server, "approved")}>
                <Check />
                Approve
              </Button>
              <Button size="sm" variant="destructive" onClick={() => onReview(server, "rejected")}>
                <X />
                Reject
              </Button>
            </div>
          ) : null}
        </div>
      </CardHeader>
      <CardContent className="space-y-3">
        {server.description ? (
          <p className="text-muted-foreground text-sm">{server.description}</p>
        ) : null}
        <div className="flex flex-wrap items-center gap-2 text-sm">
          <span className="font-medium">Endpoint:</span>
          <code className="bg-muted rounded px-1.5 py-0.5 text-xs">{server.endpoint}</code>
          <Badge variant="outline">{server.transport?.toUpperCase()}</Badge>
          <Badge variant="outline">{server.auth_type?.toUpperCase()}</Badge>
        </div>
        {canReview ? (
          <div className="rounded-md border border-blue-200 bg-blue-50 p-3 text-sm text-blue-800">
            <p>
              <strong>Registration submitted by:</strong> {server.submitter_email || "Unknown user"}
            </p>
            <p>Submitted: {formatDate(server.created_at)}</p>
          </div>
        ) : (
          <p className="text-muted-foreground text-sm">
            Submitted: {formatDate(server.created_at)}
          </p>
        )}
        {server.submission_note ? (
          <div className="rounded-md border border-green-200 bg-green-50 p-3 text-sm text-green-800">
            <p className="font-medium">
              {canReview ? "Submission Note:" : "Your Submission Note:"}
            </p>
            <p>{server.submission_note}</p>
          </div>
        ) : null}
        {canShowDiff ? (
          <div>
            <button
              type="button"
              className="text-muted-foreground flex items-center gap-1 text-sm"
              onClick={() => setDiffOpen((value) => !value)}
            >
              {diffOpen ? <ChevronDown className="size-4" /> : <ChevronRight className="size-4" />}
              View Configuration Changes
            </button>
            {diffOpen ? (
              <div className="mt-3">
                <ConfigDiff current={current} proposed={server.proposed_config ?? {}} />
              </div>
            ) : null}
          </div>
        ) : null}
      </CardContent>
    </Card>
  );
}

export default function RegistryPendingPage() {
  const [pending, setPending] = useState<RegistryServer[]>([]);
  const [myRequests, setMyRequests] = useState<RegistryServer[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [dialogOpen, setDialogOpen] = useState(false);
  const [selected, setSelected] = useState<RegistryServer | null>(null);
  const [action, setAction] = useState<ReviewAction>("approved");
  const [reason, setReason] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const [reviewError, setReviewError] = useState("");

  const loadData = useCallback(async () => {
    setLoading(true);
    setError("");
    try {
      const pendingResponse = await api.get<{ servers: RegistryServer[] }>("/api/mcp/servers", {
        status: "pending",
      });
      const myResponse = await api.get<{ servers: RegistryServer[] }>("/api/mcp/servers", {
        my: "true",
      });
      setPending(pendingResponse.servers ?? []);
      setMyRequests(myResponse.servers ?? []);
    } catch (err) {
      setError(parseError(err) || "Unknown error");
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void loadData();
  }, [loadData]);

  function openReview(server: RegistryServer, nextAction: ReviewAction) {
    setSelected(server);
    setAction(nextAction);
    setReason("");
    setReviewError("");
    setDialogOpen(true);
  }

  async function submitReview() {
    if (!selected) return;
    if (action === "rejected" && !reason.trim()) return;
    setSubmitting(true);
    setReviewError("");
    try {
      await api.post(`/api/mcp/servers/${selected.id}/review`, {
        status: action,
        ...(reason.trim() ? { reason: reason.trim() } : {}),
      });
      setDialogOpen(false);
      await loadData();
    } catch (err) {
      setReviewError(parseError(err) || "Unknown error");
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <PageContainer>
      <PageHeader
        title="Review Dashboard"
        description="Review pending server requests and track your submissions."
        actions={
          <Button variant="outline" onClick={() => void loadData()} disabled={loading}>
            <RefreshCw />
            Refresh
          </Button>
        }
      />

      {loading ? (
        <div className="flex h-64 items-center justify-center">
          <Loader2 className="size-8 animate-spin" />
        </div>
      ) : error ? (
        <div className="flex flex-col items-center gap-3 py-16">
          <p className="text-destructive text-sm">{error}</p>
          <Button variant="outline" onClick={() => void loadData()}>
            Try Again
          </Button>
        </div>
      ) : (
        <Tabs defaultValue="pending">
          <TabsList>
            <TabsTrigger value="pending">
              <Shield />
              Pending Approvals ({pending.length})
            </TabsTrigger>
            <TabsTrigger value="my-requests">
              <Send />
              My Requests ({myRequests.length})
            </TabsTrigger>
          </TabsList>

          <TabsContent value="pending" className="space-y-4 pt-4">
            {pending.length === 0 ? (
              <Card>
                <CardContent className="flex flex-col items-center gap-3 py-12 text-center">
                  <Clock className="text-muted-foreground h-10 w-10" />
                  <h3 className="font-semibold">No servers pending approval.</h3>
                  <p className="text-muted-foreground text-sm">
                    All submitted servers have been reviewed.
                  </p>
                </CardContent>
              </Card>
            ) : (
              pending.map((server) => (
                <ServerCard key={server.id} server={server} canReview onReview={openReview} />
              ))
            )}
          </TabsContent>

          <TabsContent value="my-requests" className="space-y-4 pt-4">
            {myRequests.length === 0 ? (
              <Card>
                <CardContent className="flex flex-col items-center gap-3 py-12 text-center">
                  <Send className="text-muted-foreground h-10 w-10" />
                  <h3 className="font-semibold">No pending requests.</h3>
                  <p className="text-muted-foreground text-sm">
                    You haven&apos;t submitted any servers for review.
                  </p>
                </CardContent>
              </Card>
            ) : (
              myRequests.map((server) => (
                <ServerCard key={server.id} server={server} canReview={false} />
              ))
            )}
          </TabsContent>
        </Tabs>
      )}

      <Dialog open={dialogOpen} onOpenChange={setDialogOpen}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{action === "approved" ? "Approve Server" : "Reject Server"}</DialogTitle>
            <DialogDescription>
              {action === "approved"
                ? `Are you sure you want to approve "${selected?.name ?? ""}"? This will make it available for use.`
                : `Are you sure you want to reject "${selected?.name ?? ""}"? Please provide a reason below.`}
            </DialogDescription>
          </DialogHeader>

          {reviewError ? (
            <div
              role="alert"
              className="bg-destructive/15 border-destructive/20 text-destructive flex items-center gap-2 rounded-md border p-3 text-sm"
            >
              <TriangleAlert className="size-4" />
              {reviewError}
            </div>
          ) : null}

          {action === "rejected" ? (
            <>
              <div className="rounded-md border border-red-200 bg-red-50 p-3 text-sm text-red-700">
                <p className="font-medium">Rejection Feedback Required</p>
                <p>
                  Please provide specific feedback to help the submitter understand what needs to be
                  improved.
                </p>
              </div>
              <div className="space-y-2">
                <Label htmlFor="rejectionReason">Reason for rejection *</Label>
                <Textarea
                  id="rejectionReason"
                  rows={5}
                  value={reason}
                  placeholder={`Please provide detailed feedback on what needs to be changed or improved...

Examples:
- Invalid endpoint URL
- Missing required authentication configuration
- Server description needs improvement
- Technical issues found during testing`}
                  onChange={(event) => setReason(event.target.value)}
                />
              </div>
            </>
          ) : (
            <div className="space-y-2">
              <Label htmlFor="approvalNotes">Additional notes (optional)</Label>
              <Textarea
                id="approvalNotes"
                rows={4}
                value={reason}
                placeholder="Any additional notes about this approval..."
                onChange={(event) => setReason(event.target.value)}
              />
            </div>
          )}

          <DialogFooter>
            <Button variant="outline" disabled={submitting} onClick={() => setDialogOpen(false)}>
              Cancel
            </Button>
            <Button
              variant={action === "rejected" ? "destructive" : "default"}
              disabled={submitting || (action === "rejected" && !reason.trim())}
              onClick={() => void submitReview()}
            >
              {submitting ? (
                <Loader2 className="animate-spin" />
              ) : action === "approved" ? (
                <Check />
              ) : (
                <X />
              )}
              {action === "approved" ? "Approve" : "Reject"}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </PageContainer>
  );
}
