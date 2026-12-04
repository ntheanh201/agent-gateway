import { Badge } from "@/components/ui/badge";
import { RiskBadge } from "@/components/gateway/risk-badge";
import { cn, humanize } from "@/lib/utils";
import type { AgentMaxRisk, AgentStatus } from "@/lib/types";

const STATUS_CLASSES: Record<AgentStatus, string> = {
  pending: "bg-amber-100 text-amber-900 dark:bg-amber-900/40 dark:text-amber-200",
  active: "bg-green-100 text-green-800 dark:bg-green-900/40 dark:text-green-200",
  suspended: "bg-gray-100 text-gray-800 dark:bg-gray-800 dark:text-gray-200",
  revoked: "bg-red-100 text-red-800 dark:bg-red-900/40 dark:text-red-200",
};

export function AgentStatusBadge({ status }: { status: AgentStatus }) {
  return (
    <Badge className={cn("border-transparent", STATUS_CLASSES[status])}>{humanize(status)}</Badge>
  );
}

export function MaxRiskBadge({ risk }: { risk: AgentMaxRisk }) {
  return (
    <span className="inline-flex items-center gap-1" title="Highest risk class this agent may use">
      <span className="text-muted-foreground text-xs">Max</span>
      <RiskBadge risk={risk} />
    </span>
  );
}
