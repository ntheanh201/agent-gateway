import type { ReactNode } from "react";
import { Navigate } from "react-router-dom";
import { useAuth } from "@/contexts/auth";
import { FullPageSpinner } from "@/components/ui/spinner";

export function ProtectedRoute({ children }: { children: ReactNode }) {
  const { authenticated, loading } = useAuth();
  if (loading) return <FullPageSpinner />;
  return authenticated ? <>{children}</> : <Navigate to="/login" replace />;
}
