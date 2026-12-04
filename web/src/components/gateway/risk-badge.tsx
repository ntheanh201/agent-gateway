import { Badge } from "@/components/ui/badge";
import { cn, humanize } from "@/lib/utils";
import type { ProposalState, RiskClass } from "@/lib/types";

const RISK_CLASSES: Record<RiskClass, string> = {
  read: "bg-gray-100 text-gray-800 dark:bg-gray-800 dark:text-gray-200",
  write: "bg-amber-100 text-amber-900 dark:bg-amber-900/40 dark:text-amber-200",
  destructive: "bg-red-100 text-red-800 dark:bg-red-900/40 dark:text-red-200",
  blocked: "bg-gray-900 text-white dark:bg-gray-100 dark:text-gray-900",
};

export function RiskBadge({ risk }: { risk: RiskClass }) {
  return <Badge className={cn("border-transparent", RISK_CLASSES[risk])}>{humanize(risk)}</Badge>;
}

const STATE_CLASSES: Record<ProposalState, string> = {
  pending: "bg-yellow-100 text-yellow-900 dark:bg-yellow-900/40 dark:text-yellow-200",
  approved: "bg-sky-100 text-sky-900 dark:bg-sky-900/40 dark:text-sky-200",
  executed: "bg-green-100 text-green-800 dark:bg-green-900/40 dark:text-green-200",
  failed: "bg-red-100 text-red-800 dark:bg-red-900/40 dark:text-red-200",
  rejected: "bg-gray-100 text-gray-800 dark:bg-gray-800 dark:text-gray-200",
  expired: "bg-gray-100 text-gray-800 dark:bg-gray-800 dark:text-gray-200",
};

export function StateBadge({ state }: { state: ProposalState }) {
  return (
    <Badge className={cn("border-transparent", STATE_CLASSES[state])}>{humanize(state)}</Badge>
  );
}
