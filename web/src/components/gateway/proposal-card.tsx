import { useEffect, useState } from "react";
import { Link } from "react-router-dom";
import { Check, TriangleAlert, X } from "lucide-react";
import { ConfirmDialog } from "@/components/common/confirm-dialog";
import { ErrorAlert } from "@/components/common/page-header";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { decideProposal, type Decision } from "@/components/gateway/proposals";
import { RiskBadge, StateBadge } from "@/components/gateway/risk-badge";
import { formatDateTime, parseError } from "@/lib/utils";
import type { Proposal } from "@/lib/types";

function formatRemaining(ms: number): string {
  const total = Math.floor(ms / 1000);
  const hours = Math.floor(total / 3600);
  const minutes = Math.floor((total % 3600) / 60);
  const seconds = total % 60;
  if (hours > 0) return `${hours}h ${minutes}m`;
  if (minutes > 0) return `${minutes}m ${seconds}s`;
  return `${seconds}s`;
}

function useNow(active: boolean): number {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    if (!active) return;
    setNow(Date.now());
    const timer = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, [active]);
  return now;
}

export function ProposalCard({
  proposal,
  profileName,
  onDecided,
  showDetailLink = true,
}: {
  proposal: Proposal;
  profileName?: string;
  /** Called after an approve/reject attempt; `updated` is absent when it failed. */
  onDecided: (updated?: Proposal) => void;
  showDetailLink?: boolean;
}) {
  const [busy, setBusy] = useState<Decision | null>(null);
  const [error, setError] = useState("");
  const [confirmOpen, setConfirmOpen] = useState(false);
  const pending = proposal.state === "pending";
  const now = useNow(pending);
  const remaining = new Date(proposal.expires_at).getTime() - now;
  const lapsed = pending && remaining <= 0;

  async function decide(decision: Decision) {
    setBusy(decision);
    setError("");
    try {
      onDecided(await decideProposal(proposal.id, decision));
    } catch (err) {
      setError(parseError(err));
      onDecided();
    } finally {
      setBusy(null);
    }
  }

  return (
    <Card data-testid={`proposal-${proposal.id}`}>
      <CardContent className="space-y-4">
        <div className="flex flex-wrap items-center gap-2">
          <RiskBadge risk={proposal.risk} />
          {pending ? null : <StateBadge state={proposal.state} />}
          <code className="text-muted-foreground text-xs break-all">{proposal.tool_name}</code>
        </div>

        <p className="text-xl leading-snug font-semibold break-words whitespace-pre-wrap md:text-2xl">
          {proposal.effect}
        </p>

        {proposal.effect_generic ? (
          <Alert className="border-amber-300 bg-amber-50 text-amber-900 dark:border-amber-800 dark:bg-amber-950/40 dark:text-amber-200">
            <AlertDescription className="flex items-center gap-2 text-inherit">
              <TriangleAlert className="size-4 shrink-0" />
              Generic description: check the raw arguments
            </AlertDescription>
          </Alert>
        ) : null}

        {proposal.agent_name ? (
          <p className="text-muted-foreground text-sm">
            Requested by agent{" "}
            {proposal.agent_id ? (
              <Link
                to={`/agents/${proposal.agent_id}`}
                className="text-foreground underline underline-offset-4"
              >
                {proposal.agent_name}
              </Link>
            ) : (
              <span className="text-foreground">{proposal.agent_name}</span>
            )}{" "}
            for{" "}
            <Link
              to={`/profiles/${proposal.profile_id}`}
              className="text-foreground underline underline-offset-4"
            >
              {profileName || proposal.profile_id}
            </Link>
          </p>
        ) : null}

        {proposal.acting_user ? (
          <p className="text-sm" data-testid="acting-user">
            <span className="text-muted-foreground">for acting user</span>{" "}
            <span className="font-medium text-foreground">{proposal.acting_user.email}</span>
            <span className="text-muted-foreground"> (not the agent owner)</span>
          </p>
        ) : null}

        <dl className="text-muted-foreground flex flex-wrap gap-x-6 gap-y-1 text-sm">
          <div className="flex gap-1">
            <dt>Profile:</dt>
            <dd>
              <Link
                to={`/profiles/${proposal.profile_id}`}
                className="text-foreground underline underline-offset-4"
              >
                {profileName || proposal.profile_id}
              </Link>
            </dd>
          </div>
          <div className="flex gap-1">
            <dt>Requested:</dt>
            <dd className="text-foreground">{formatDateTime(proposal.created_at)}</dd>
          </div>
          {pending ? (
            <div className="flex gap-1">
              <dt>Expires:</dt>
              <dd
                className={remaining < 60_000 ? "text-destructive font-medium" : "text-foreground"}
              >
                {lapsed ? "Expired" : `in ${formatRemaining(remaining)}`}
              </dd>
            </div>
          ) : null}
          {proposal.decided_at ? (
            <div className="flex gap-1">
              <dt>Decided:</dt>
              <dd className="text-foreground">{formatDateTime(proposal.decided_at)}</dd>
            </div>
          ) : null}
          {proposal.executed_at ? (
            <div className="flex gap-1">
              <dt>Executed:</dt>
              <dd className="text-foreground">{formatDateTime(proposal.executed_at)}</dd>
            </div>
          ) : null}
        </dl>

        <details>
          <summary className="cursor-pointer text-sm font-medium">Exact arguments</summary>
          <pre className="bg-muted mt-2 max-h-80 overflow-auto rounded p-3 text-xs">
            {JSON.stringify(proposal.arguments, null, 2)}
          </pre>
        </details>

        {error ? <ErrorAlert message={error} /> : null}

        <div className="flex flex-wrap items-center gap-2">
          {pending ? (
            <>
              <Button
                variant={proposal.risk === "destructive" ? "destructive" : "default"}
                disabled={busy !== null || lapsed}
                onClick={() =>
                  proposal.risk === "destructive" ? setConfirmOpen(true) : void decide("approve")
                }
              >
                <Check />
                {busy === "approve" ? "Approving…" : "Approve"}
              </Button>
              <Button
                variant="outline"
                disabled={busy !== null || lapsed}
                onClick={() => void decide("reject")}
              >
                <X />
                {busy === "reject" ? "Rejecting…" : "Reject"}
              </Button>
            </>
          ) : null}
          {showDetailLink ? (
            <Button variant="link" asChild className="ml-auto">
              <Link to={`/approvals/${proposal.id}`}>View details</Link>
            </Button>
          ) : null}
        </div>
      </CardContent>

      <ConfirmDialog
        open={confirmOpen}
        onOpenChange={setConfirmOpen}
        title="Approve destructive action?"
        description={proposal.effect}
        confirmLabel="Approve and run"
        destructive
        onConfirm={() => decide("approve")}
      />
    </Card>
  );
}
