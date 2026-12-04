import { useEffect, useState } from "react";
import { Link } from "react-router-dom";
import { PlugZap } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { agentError } from "@/components/agents/agent-api";
import { api } from "@/lib/api";
import type { AigwStatus } from "@/lib/types";

/**
 * Small "AIGW connection" chip for the agents page settings card: whether any
 * connection is enabled and reachable, with a link to manage them.
 */
export function AigwConnectionChip() {
  const [status, setStatus] = useState<AigwStatus | null>(null);
  const [error, setError] = useState("");

  useEffect(() => {
    let cancelled = false;
    api
      .get<AigwStatus>("/api/aigw/status")
      .then((data) => !cancelled && setStatus(data))
      .catch((err) => !cancelled && setError(agentError(err)));
    return () => {
      cancelled = true;
    };
  }, []);

  if (error) {
    return (
      <Badge variant="outline" title={error}>
        <PlugZap aria-hidden />
        AIGW status unavailable
      </Badge>
    );
  }
  if (!status) {
    return (
      <Badge variant="outline">
        <PlugZap aria-hidden />
        AIGW…
      </Badge>
    );
  }
  const connections = status.connections ?? [];
  const reachable = connections.filter((c) => c.reachable);
  if (!status.enabled || connections.length === 0) {
    return (
      <Badge variant="outline" asChild>
        <Link to="/gateway/connections" title="No AIGW connection yet. Add one.">
          <PlugZap aria-hidden />
          AIGW not connected
        </Link>
      </Badge>
    );
  }
  return (
    <Badge variant={reachable.length > 0 ? "secondary" : "destructive"} asChild>
      <Link
        to="/gateway/connections"
        title={
          connections.length === 1
            ? `1 connection, ${reachable.length} reachable`
            : `${connections.length} connections, ${reachable.length} reachable`
        }
      >
        <PlugZap aria-hidden />
        AIGW {reachable.length > 0 ? "connected" : "unreachable"} ·{" "}
        {reachable.reduce((sum, c) => sum + (c.models ?? 0), 0)} models
      </Link>
    </Badge>
  );
}
