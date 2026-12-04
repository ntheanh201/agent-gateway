import { useCallback, useEffect, useRef, useState } from "react";
import { api, ApiError } from "@/lib/api";
import { parseError } from "@/lib/utils";
import type { Proposal } from "@/lib/types";

export const POLL_MS = 5000;

/**
 * Loads `path` and refreshes it every POLL_MS. Responses that arrive after a
 * newer request was started are dropped, so a slow poll cannot bring back a
 * proposal that was just decided.
 */
export function usePolled<T>(path: string) {
  const [state, setState] = useState<{ path: string; data?: T; error: string }>({
    path,
    error: "",
  });
  const sequence = useRef(0);

  const reload = useCallback(async () => {
    const current = ++sequence.current;
    try {
      const data = await api.get<T>(path);
      if (current === sequence.current) setState({ path, data, error: "" });
    } catch (error) {
      if (current !== sequence.current) return;
      setState((previous) => ({
        path,
        data: previous.path === path ? previous.data : undefined,
        error: parseError(error),
      }));
    }
  }, [path]);

  useEffect(() => {
    void reload();
    const timer = window.setInterval(() => void reload(), POLL_MS);
    return () => {
      window.clearInterval(timer);
      sequence.current++;
    };
  }, [reload]);

  const fresh = state.path === path;
  return {
    data: fresh ? state.data : undefined,
    error: fresh ? state.error : "",
    reload,
  };
}

export type Decision = "approve" | "reject";

export async function decideProposal(id: string, decision: Decision): Promise<Proposal> {
  try {
    return await api.post<Proposal>(`/api/gateway/proposals/${encodeURIComponent(id)}/${decision}`);
  } catch (error) {
    if (error instanceof ApiError && error.message === "approval_requires_human_session") {
      throw new Error("Approval requires a signed-in browser session. Sign in and try again.");
    }
    throw error;
  }
}
