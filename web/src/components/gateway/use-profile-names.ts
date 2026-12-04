import { useEffect, useState } from "react";
import { api } from "@/lib/api";
import type { Profile } from "@/lib/types";

/** Best-effort id → name map; the card falls back to the profile id. */
export function useProfileNames(): Record<string, string> {
  const [names, setNames] = useState<Record<string, string>>({});
  useEffect(() => {
    let active = true;
    api
      .get<{ profiles?: Profile[] }>("/api/profiles")
      .then((data) => {
        if (!active) return;
        setNames(Object.fromEntries((data.profiles ?? []).map((p) => [p.id, p.name])));
      })
      .catch(() => {});
    return () => {
      active = false;
    };
  }, []);
  return names;
}
