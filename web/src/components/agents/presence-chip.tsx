import { cn } from "@/lib/utils";
import { relativeTime } from "@/lib/utils";
import type { AgentPresence } from "@/lib/types";

/**
 * Online/offline presence of an agent's event stream (AAP §11.5.3): a dot,
 * "Online"/"Offline", missed acks and open streams in the tooltip.
 */
export function PresenceChip({
  presence,
  className,
}: {
  presence?: AgentPresence | null;
  className?: string;
}) {
  if (!presence) {
    return (
      <span className={cn("text-muted-foreground text-sm", className)} title="Presence unknown">
        —
      </span>
    );
  }
  const online = presence.online;
  const title = [
    online ? "Event stream connected" : "No open event stream",
    presence.missed_acks > 0 ? `${presence.missed_acks} missed ack(s)` : null,
    `${presence.open_streams} open stream(s)`,
    presence.last_seen ? `last seen ${relativeTime(presence.last_seen)}` : null,
  ]
    .filter(Boolean)
    .join(" · ");
  return (
    <span className={cn("inline-flex items-center gap-1.5 text-sm", className)} title={title}>
      <span
        aria-hidden
        className={cn(
          "inline-block size-2 rounded-full",
          online ? "bg-emerald-500" : "bg-zinc-400 dark:bg-zinc-600",
        )}
      />
      <span data-testid="presence-label">{online ? "Online" : "Offline"}</span>
      {presence.missed_acks > 0 ? (
        <span className="text-xs text-amber-600 dark:text-amber-400">
          {presence.missed_acks} missed
        </span>
      ) : null}
      {presence.open_streams > 0 ? (
        <span className="text-muted-foreground text-xs tabular-nums">
          {presence.open_streams} stream{presence.open_streams === 1 ? "" : "s"}
        </span>
      ) : null}
    </span>
  );
}
