import { useState } from "react";
import { Link, useSearchParams } from "react-router-dom";
import { Inbox, RefreshCw } from "lucide-react";
import {
  EmptyState,
  ErrorAlert,
  LoadingState,
  PageContainer,
  PageHeader,
} from "@/components/common/page-header";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { ProposalCard } from "@/components/gateway/proposal-card";
import { usePolled } from "@/components/gateway/proposals";
import { useProfileNames } from "@/components/gateway/use-profile-names";
import { humanize } from "@/lib/utils";
import type { Proposal } from "@/lib/types";

export default function ApprovalsPage() {
  const [searchParams, setSearchParams] = useSearchParams();
  const tab = searchParams.get("tab") === "history" ? "history" : "pending";
  const { data, error, reload } = usePolled<{ proposals?: Proposal[] }>(
    `/api/gateway/proposals?state=${tab === "history" ? "all" : "pending"}`,
  );
  const profileNames = useProfileNames();
  const [outcome, setOutcome] = useState<Proposal | null>(null);

  const proposals = data
    ? (data.proposals ?? []).filter((p) => (p.state === "pending") === (tab === "pending"))
    : undefined;

  function onDecided(updated?: Proposal) {
    if (updated) setOutcome(updated);
    void reload();
  }

  const list = (
    <div className="space-y-4">
      {error ? <ErrorAlert message={error} onRetry={() => void reload()} /> : null}
      {!proposals ? (
        error ? null : (
          <LoadingState label="Loading proposals..." />
        )
      ) : proposals.length === 0 ? (
        <EmptyState
          icon={Inbox}
          title={tab === "pending" ? "Nothing waiting for approval" : "No past proposals"}
          description={
            tab === "pending"
              ? "Write and destructive tool calls from your agents show up here."
              : "Decided and expired proposals show up here."
          }
        />
      ) : (
        proposals.map((proposal) => (
          <ProposalCard
            key={proposal.id}
            proposal={proposal}
            profileName={profileNames[proposal.profile_id]}
            onDecided={onDecided}
          />
        ))
      )}
    </div>
  );

  return (
    <PageContainer className="max-w-4xl">
      <PageHeader
        title="Approvals"
        description="Actions your agents proposed. Nothing runs until you approve it."
        actions={
          <Button variant="outline" onClick={() => void reload()}>
            <RefreshCw />
            Refresh
          </Button>
        }
      />

      {outcome ? (
        <Alert variant={outcome.state === "failed" ? "destructive" : "default"}>
          <AlertDescription>
            Proposal {humanize(outcome.state).toLowerCase()}: {outcome.effect}{" "}
            <Link to={`/approvals/${outcome.id}`} className="underline underline-offset-4">
              View result
            </Link>
          </AlertDescription>
        </Alert>
      ) : null}

      <Tabs
        value={tab}
        onValueChange={(value) => setSearchParams(value === "history" ? { tab: value } : {})}
        className="flex flex-col gap-4"
      >
        <TabsList>
          <TabsTrigger value="pending">Pending</TabsTrigger>
          <TabsTrigger value="history">History</TabsTrigger>
        </TabsList>
        <TabsContent value="pending">{list}</TabsContent>
        <TabsContent value="history">{list}</TabsContent>
      </Tabs>
    </PageContainer>
  );
}
