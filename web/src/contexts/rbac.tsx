import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useState,
  type ReactNode,
} from "react";
import { api } from "@/lib/api";
import type { Capability, RbacMe, Role } from "@/lib/types";
import { useAuth } from "@/contexts/auth";

export const CAPABILITIES = {
  MANAGE_REGISTRY: "manage-registry",
  ACCESS_AUDIT: "access-audit",
  MANAGE_USER_PROFILES: "manage-user-profiles",
  MANAGE_ROLES: "manage-roles",
  MANAGE_MODEL_PROVIDERS: "manage-model-providers",
} as const;

export type CapabilityName = (typeof CAPABILITIES)[keyof typeof CAPABILITIES];

interface RbacContextValue {
  capabilities: Capability[];
  roles: Role[];
  loading: boolean;
  hasCapability: (name: CapabilityName | string) => boolean;
  hasAnyCapability: (names: (CapabilityName | string)[]) => boolean;
  hasAllCapabilities: (names: (CapabilityName | string)[]) => boolean;
  refresh: () => Promise<void>;
}

const RbacContext = createContext<RbacContextValue | undefined>(undefined);

export function RBACProvider({ children }: { children: ReactNode }) {
  const { authenticated, loading: authLoading } = useAuth();
  const [capabilities, setCapabilities] = useState<Capability[]>([]);
  const [roles, setRoles] = useState<Role[]>([]);
  const [loading, setLoading] = useState(true);

  const refresh = useCallback(async () => {
    if (!authenticated) {
      setCapabilities([]);
      setRoles([]);
      setLoading(false);
      return;
    }
    setLoading(true);
    try {
      const data = await api.get<RbacMe>("/api/rbac/me");
      setCapabilities(data.capabilities ?? []);
      setRoles(data.roles ?? []);
    } catch {
      setCapabilities([]);
      setRoles([]);
    } finally {
      setLoading(false);
    }
  }, [authenticated]);

  useEffect(() => {
    if (authLoading) return;
    void refresh();
  }, [authLoading, refresh]);

  const capabilityNames = useMemo(() => new Set(capabilities.map((c) => c.name)), [capabilities]);

  const hasCapability = useCallback(
    (name: CapabilityName | string) => capabilityNames.has(name),
    [capabilityNames],
  );
  const hasAnyCapability = useCallback(
    (names: (CapabilityName | string)[]) => names.some((name) => capabilityNames.has(name)),
    [capabilityNames],
  );
  const hasAllCapabilities = useCallback(
    (names: (CapabilityName | string)[]) => names.every((name) => capabilityNames.has(name)),
    [capabilityNames],
  );

  const value = useMemo(
    () => ({
      capabilities,
      roles,
      loading,
      hasCapability,
      hasAnyCapability,
      hasAllCapabilities,
      refresh,
    }),
    [capabilities, roles, loading, hasCapability, hasAnyCapability, hasAllCapabilities, refresh],
  );

  return <RbacContext.Provider value={value}>{children}</RbacContext.Provider>;
}

export function useRBAC(): RbacContextValue {
  const context = useContext(RbacContext);
  if (!context) throw new Error("useRBAC must be used within an RBACProvider");
  return context;
}
