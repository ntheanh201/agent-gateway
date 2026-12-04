import { useEffect, useState, type ReactNode } from "react";
import { Navigate, useLocation } from "react-router-dom";
import { useAuth } from "@/contexts/auth";

// The SSO callback always lands on "/", so a signed-out visitor who followed an
// approval URL would lose it. Remember it for this tab and restore it there.
const KEY = "mcp-relay:return-to";
const MAX_AGE_MS = 10 * 60 * 1000;

function readReturnPath(): string | null {
  try {
    const saved = JSON.parse(window.sessionStorage.getItem(KEY) ?? "null") as {
      path?: unknown;
      at?: unknown;
    } | null;
    if (typeof saved?.path !== "string" || typeof saved.at !== "number") return null;
    if (Date.now() - saved.at > MAX_AGE_MS) return null;
    return /^\/approvals(\/|\?|$)/.test(saved.path) ? saved.path : null;
  } catch {
    return null;
  }
}

export function RememberReturnPath({ children }: { children: ReactNode }) {
  const { authenticated, loading } = useAuth();
  const { pathname, search } = useLocation();
  // Written during render: ProtectedRoute redirects before a parent effect could run.
  if (!loading && !authenticated) {
    window.sessionStorage.setItem(KEY, JSON.stringify({ path: pathname + search, at: Date.now() }));
  }
  return <>{children}</>;
}

export function HomeRedirect({ fallback }: { fallback: string }) {
  const { authenticated } = useAuth();
  const [target] = useState(() => (authenticated ? readReturnPath() : null));
  useEffect(() => {
    if (authenticated) window.sessionStorage.removeItem(KEY);
  }, [authenticated]);
  return <Navigate to={target ?? fallback} replace />;
}
