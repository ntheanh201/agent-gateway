import { Link, useParams } from "react-router-dom";
import {
  ErrorAlert,
  LoadingState,
  PageContainer,
  PageHeader,
} from "@/components/common/page-header";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { ProposalCard } from "@/components/gateway/proposal-card";
import { usePolled } from "@/components/gateway/proposals";
import { useProfileNames } from "@/components/gateway/use-profile-names";
import type { Proposal } from "@/lib/types";

export default function ApprovalDetailPage() {
  const { proposalId = "" } = useParams<{ proposalId: string }>();
  const {
    data: proposal,
    error,
    reload,
  } = usePolled<Proposal>(`/api/gateway/proposals/${encodeURIComponent(proposalId)}`);
  const profileNames = useProfileNames();
  const hasResult = proposal?.result !== undefined && proposal?.result !== null;

  return (
    <PageContainer className="max-w-4xl">
      <PageHeader
        title="Approval request"
        description="Read the effect and the arguments before you decide."
        actions={
          <Button variant="outline" asChild>
            <Link to="/approvals">All approvals</Link>
          </Button>
        }
      />

      {error ? <ErrorAlert message={error} onRetry={() => void reload()} /> : null}

      {proposal ? (
        <>
          <ProposalCard
            key={proposal.id}
            proposal={proposal}
            profileName={profileNames[proposal.profile_id]}
            onDecided={() => void reload()}
            showDetailLink={false}
          />
          {proposal.error ? (
            <Card className="border-destructive/40">
              <CardHeader>
                <CardTitle className="text-destructive">Execution error</CardTitle>
              </CardHeader>
              <CardContent>
                <pre className="bg-muted max-h-96 overflow-auto rounded p-3 text-xs whitespace-pre-wrap">
                  {proposal.error}
                </pre>
              </CardContent>
            </Card>
          ) : null}
          {hasResult ? (
            <Card>
              <CardHeader>
                <CardTitle>Result</CardTitle>
              </CardHeader>
              <CardContent>
                <pre className="bg-muted max-h-96 overflow-auto rounded p-3 text-xs whitespace-pre-wrap">
                  {JSON.stringify(proposal.result, null, 2)}
                </pre>
              </CardContent>
            </Card>
          ) : null}
        </>
      ) : error ? null : (
        <LoadingState label="Loading proposal..." />
      )}
    </PageContainer>
  );
}
