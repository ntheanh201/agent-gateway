import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { api } from "@/lib/api";
import type { SessionResponse, User } from "@/lib/types";

interface AuthContextValue {
  user: User | null;
  loading: boolean;
  authenticated: boolean;
  login: () => void;
  logout: () => Promise<void>;
  refreshAuth: () => Promise<void>;
  refreshToken: () => Promise<void>;
}

const AuthContext = createContext<AuthContextValue | undefined>(undefined);

const REFRESH_WINDOW_MS = 5 * 60 * 1000;
const POLL_INTERVAL_MS = 60 * 1000;

export function AuthProvider({ children }: { children: ReactNode }) {
  const [user, setUser] = useState<User | null>(null);
  const [loading, setLoading] = useState(true);
  const [authenticated, setAuthenticated] = useState(false);
  const mounted = useRef(true);

  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);

  const refreshToken = useCallback(async () => {
    try {
      await api.post("/api/auth/refresh");
    } catch (error) {
      console.error("Failed to refresh token:", error);
    }
  }, []);

  const refreshAuth = useCallback(async () => {
    try {
      const session = await api.get<SessionResponse>("/api/auth/session");
      if (!mounted.current) return;
      if (session.authenticated && session.user) {
        setUser(session.user);
        setAuthenticated(true);
        const expiresAt = session.expires_at;
        if (typeof expiresAt === "number") {
          const msLeft = expiresAt * 1000 - Date.now();
          if (msLeft > 0 && msLeft < REFRESH_WINDOW_MS) {
            await refreshToken();
          }
        }
      } else {
        setUser(null);
        setAuthenticated(false);
      }
    } catch {
      if (!mounted.current) return;
      setUser(null);
      setAuthenticated(false);
    } finally {
      if (mounted.current) setLoading(false);
    }
  }, [refreshToken]);

  useEffect(() => {
    void refreshAuth();
    const interval = window.setInterval(() => {
      void refreshAuth();
    }, POLL_INTERVAL_MS);
    return () => window.clearInterval(interval);
  }, [refreshAuth]);

  const login = useCallback(() => {
    window.location.href = `${window.location.origin}/api/auth/login`;
  }, []);

  const logout = useCallback(async () => {
    try {
      const data = await api.post<{ logoutUrl?: string }>("/api/auth/logout");
      if (data.logoutUrl) {
        window.location.href = data.logoutUrl;
      } else {
        window.location.href = "/";
      }
    } catch (error) {
      console.error("Logout failed:", error);
      window.location.href = "/";
    }
  }, []);

  const value = useMemo(
    () => ({ user, loading, authenticated, login, logout, refreshAuth, refreshToken }),
    [user, loading, authenticated, login, logout, refreshAuth, refreshToken],
  );

  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>;
}

export function useAuth(): AuthContextValue {
  const context = useContext(AuthContext);
  if (!context) throw new Error("useAuth must be used within an AuthProvider");
  return context;
}
