import { createContext, useContext, useMemo, useState, type ReactNode } from "react";

interface OAuthClientCredentials {
  clientSecret: string | null;
  setClientSecret: (value: string | null) => void;
}

const OAuthClientCredentialsContext = createContext<OAuthClientCredentials | undefined>(undefined);

export function OAuthClientCredentialsProvider({ children }: { children: ReactNode }) {
  const [clientSecret, setClientSecret] = useState<string | null>(null);
  const value = useMemo(() => ({ clientSecret, setClientSecret }), [clientSecret]);
  return (
    <OAuthClientCredentialsContext.Provider value={value}>
      {children}
    </OAuthClientCredentialsContext.Provider>
  );
}

export function useOAuthClientCredentials(): OAuthClientCredentials {
  const context = useContext(OAuthClientCredentialsContext);
  if (!context) throw new Error("useOAuthClientCredentials must be used within its provider");
  return context;
}
