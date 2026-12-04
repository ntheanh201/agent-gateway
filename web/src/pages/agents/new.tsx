import { useState } from "react";
import { Link } from "react-router-dom";
import { Clock } from "lucide-react";
import { PageContainer, PageHeader } from "@/components/common/page-header";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { AgentForm } from "@/components/agents/agent-form";
import { AgentStatusBadge } from "@/components/agents/agent-badges";
import { api } from "@/lib/api";
import type { Agent, AgentInput } from "@/lib/types";

export default function AgentNewPage() {
  const [created, setCreated] = useState<Agent | null>(null);

  async function create(input: AgentInput) {
    setCreated(await api.post<Agent>("/api/agents", input));
  }

  return (
    <PageContainer className="max-w-3xl">
      <PageHeader
        title="New agent"
        description="Register an agent with its own identity, permissions and limits."
      />
      {created ? (
        <Card>
          <CardContent className="flex flex-col items-center gap-4 py-8 text-center">
            <Clock className="size-8 text-amber-500" />
            <h2 className="text-xl font-semibold">Waiting for admin approval</h2>
            <p className="text-muted-foreground max-w-md text-sm">
              <strong className="text-foreground">{created.name}</strong> is registered. It cannot
              call any tool until an administrator approves it. You can already create its key.
            </p>
            <AgentStatusBadge status={created.status} />
            <div className="flex gap-2">
              <Button asChild>
                <Link to={`/agents/${created.id}`}>Open agent</Link>
              </Button>
              <Button variant="outline" asChild>
                <Link to="/agents">All agents</Link>
              </Button>
            </div>
          </CardContent>
        </Card>
      ) : (
        <AgentForm submitLabel="Register agent" onSubmit={create} />
      )}
    </PageContainer>
  );
}
