import { useEffect, useState } from "react";
import { api } from "@/lib/api";
import { POLL_MS } from "@/components/gateway/proposals";
import type { Proposal } from "@/lib/types";

/** Number of the caller's proposals awaiting a decision; 0 when unavailable. */
export function usePendingCount(): number {
  const [count, setCount] = useState(0);
  useEffect(() => {
    let active = true;
    const load = async () => {
      try {
        const data = await api.get<{ proposals?: Proposal[] }>("/api/gateway/proposals", {
          state: "pending",
        });
        if (active) setCount(data.proposals?.length ?? 0);
      } catch {
        if (active) setCount(0);
      }
    };
    void load();
    const timer = window.setInterval(() => void load(), POLL_MS);
    return () => {
      active = false;
      window.clearInterval(timer);
    };
  }, []);
  return count;
}
