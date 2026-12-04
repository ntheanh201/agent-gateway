import { useCallback, useEffect, useState } from "react";
import { agentError } from "@/components/agents/agent-api";
import { api } from "@/lib/api";
import type { AigwConnection, AigwConnectionStatus } from "@/lib/types";

/**
 * Loads declared AIGW connections and, for each enabled one, its reachable
 * models (GET /api/aigw/connections/{id}/status). Consumers pass
 * `connectionModels` into LlmSettingsFields.
 */
export function useAigwConnections() {
  const [connections, setConnections] = useState<AigwConnection[] | null>(null);
  const [connectionModels, setConnectionModels] = useState<Record<string, string[]>>({});
  const [modelsLoading, setModelsLoading] = useState(false);
  const [error, setError] = useState("");

  const load = useCallback(async () => {
    setError("");
    try {
      const data = await api.get<{ connections: AigwConnection[] }>("/api/aigw/connections");
      const list = data.connections ?? [];
      setConnections(list);
      const enabled = list.filter((c) => c.enabled);
      setModelsLoading(enabled.length > 0);
      const models: Record<string, string[]> = {};
      await Promise.all(
        enabled.map(async (c) => {
          try {
            const status = await api.get<AigwConnectionStatus>(
              `/api/aigw/connections/${encodeURIComponent(c.id)}/status`,
            );
            models[c.id] = status.models ?? [];
          } catch {
            models[c.id] = [];
          }
        }),
      );
      setConnectionModels(models);
      setModelsLoading(false);
    } catch (err) {
      setConnections([]);
      setModelsLoading(false);
      setError(agentError(err));
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  return { connections, connectionModels, modelsLoading, error, reload: load };
}
