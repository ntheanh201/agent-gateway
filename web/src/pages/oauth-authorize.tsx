import { useEffect, useMemo, useState } from "react";
import { useNavigate, useSearchParams } from "react-router-dom";
import { Check, CircleAlert, FileText, Shield, User } from "lucide-react";
import { useAuth } from "@/contexts/auth";
import { api } from "@/lib/api";
import { cn } from "@/lib/utils";
import { Button } from "@/components/ui/button";
import { Spinner } from "@/components/ui/spinner";

interface ConsentClient {
  id: string;
  name: string;
  uri?: string;
  logo_uri?: string;
}

interface ConsentProfile {
  id?: string;
  name: string;
  description?: string | null;
}

interface ConsentData {
  client: ConsentClient;
  profile?: ConsentProfile | null;
  availableProfiles?: ConsentProfile[];
  permissions: string[];
  authorization?: {
    redirect_uri?: string;
    resource?: string;
    scope?: string;
    state?: string;
    code_challenge?: string;
    code_challenge_method?: string;
    response_type?: string;
  };
}

function consentErrorMessage(error: unknown, fallback: string): string {
  if (error && typeof error === "object" && "response" in error) {
    const response = (
      error as { response?: { data?: { error_description?: string; error?: string } } }
    ).response;
    if (response?.data?.error_description) return response.data.error_description;
    if (response?.data?.error) return response.data.error;
  }
  if (error instanceof Error && error.message) return error.message;
  return fallback;
}

export default function OAuthAuthorizePage() {
  const { authenticated, loading: authLoading } = useAuth();
  const [searchParams] = useSearchParams();
  const navigate = useNavigate();
  const search = searchParams.toString();
  const originalParams = useMemo(() => new URLSearchParams(search), [search]);

  const [consentData, setConsentData] = useState<ConsentData | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [selectedProfile, setSelectedProfile] = useState("");
  const [selectionError, setSelectionError] = useState<string | null>(null);
  const [submitting, setSubmitting] = useState(false);

  const clientId = originalParams.get("client_id") ?? "";

  useEffect(() => {
    if (authLoading) return;
    if (!authenticated) {
      const returnTo = encodeURIComponent(window.location.href);
      window.location.href = `/login?return_to=${returnTo}`;
      return;
    }
    if (!clientId) {
      setError("Missing required OAuth parameter: client_id");
      setLoading(false);
      return;
    }

    let active = true;
    setLoading(true);
    setError(null);
    const query: Record<string, string> = {};
    originalParams.forEach((value, key) => {
      query[key] = value;
    });
    api
      .get<ConsentData>("/api/oauth/consent-data", query)
      .then((data) => {
        if (!active) return;
        setConsentData(data);
        if (!data.profile && data.availableProfiles?.length === 1) {
          setSelectedProfile(data.availableProfiles[0].id ?? "");
        }
      })
      .catch((loadError) => {
        if (!active) return;
        setError(consentErrorMessage(loadError, "Failed to load consent data"));
      })
      .finally(() => {
        if (active) setLoading(false);
      });

    return () => {
      active = false;
    };
  }, [authLoading, authenticated, clientId, originalParams]);

  const submit = async (action: "approve" | "deny") => {
    if (!consentData || submitting) return;
    if (
      action === "approve" &&
      !consentData.profile &&
      !consentData.authorization?.resource &&
      !selectedProfile
    ) {
      setSelectionError("Please select a profile to authorize");
      return;
    }

    setSubmitting(true);
    setError(null);
    setSelectionError(null);
    try {
      const params = new URLSearchParams(originalParams);
      params.set("action", action);
      params.set("client_id", consentData.client.id || clientId);
      const authorization = consentData.authorization ?? {};
      if (authorization.redirect_uri) params.set("redirect_uri", authorization.redirect_uri);
      if (authorization.resource) params.set("resource", authorization.resource);
      if (authorization.scope) params.set("scope", authorization.scope);
      if (authorization.state) params.set("state", authorization.state);
      if (authorization.code_challenge) params.set("code_challenge", authorization.code_challenge);
      if (authorization.code_challenge_method) {
        params.set("code_challenge_method", authorization.code_challenge_method);
      }
      if (authorization.response_type) params.set("response_type", authorization.response_type);
      if (action === "approve" && !authorization.resource && selectedProfile) {
        params.set("selected_profile_id", selectedProfile);
      }

      const response = await fetch("/api/oauth/authorize", {
        method: "POST",
        credentials: "include",
        headers: { "Content-Type": "application/x-www-form-urlencoded" },
        body: params.toString(),
      });
      const data = (await response.json().catch(() => ({}))) as {
        url?: string;
        error?: string;
        error_description?: string;
      };
      if (!response.ok) {
        throw new Error(data.error_description || data.error || `HTTP ${response.status}`);
      }
      if (typeof data.url === "string" && data.url) {
        window.location.href = data.url;
        return;
      }
      if (action === "deny") {
        const redirectUri = authorization.redirect_uri ?? originalParams.get("redirect_uri") ?? "";
        if (!redirectUri) throw new Error("No redirect URL received");
        const denyUrl = new URL(redirectUri);
        denyUrl.searchParams.set("error", "access_denied");
        const state = authorization.state ?? originalParams.get("state");
        if (state) denyUrl.searchParams.set("state", state);
        window.location.href = denyUrl.toString();
        return;
      }
      throw new Error("No redirect URL received");
    } catch (submitError) {
      setError(consentErrorMessage(submitError, "Failed to process consent"));
    } finally {
      setSubmitting(false);
    }
  };

  if (authLoading || (loading && !error)) {
    return (
      <div className="flex min-h-screen items-center justify-center">
        <div className="flex items-center gap-2">
          <Spinner className="size-6" />
          <span>Loading authorization...</span>
        </div>
      </div>
    );
  }

  if (error || !consentData) {
    return (
      <div className="flex min-h-screen items-center justify-center p-4">
        <div className="bg-card w-full max-w-md rounded-lg p-8 text-center shadow-lg">
          <div className="mx-auto mb-4 flex size-12 items-center justify-center rounded-full bg-red-100 text-red-600">
            <CircleAlert className="size-6" />
          </div>
          <h1 className="mb-2 text-xl font-bold">Authorization Error</h1>
          <p className="text-muted-foreground mb-6 text-sm">
            {error ?? "The authorization request could not be loaded."}
          </p>
          <Button
            className="bg-blue-600 text-white hover:bg-blue-700"
            onClick={() => navigate("/")}
          >
            Go Home
          </Button>
        </div>
      </div>
    );
  }

  const hasProfile = Boolean(consentData.profile);
  const authorization = consentData.authorization ?? {};

  return (
    <div className="flex min-h-screen items-center justify-center p-4">
      <div className="bg-card w-full max-w-md rounded-lg p-8 shadow-lg">
        <div className="mb-6 flex flex-col items-center text-center">
          <div className="mb-3 flex size-12 items-center justify-center rounded-full bg-blue-100 text-blue-600">
            <Shield className="size-6" />
          </div>
          <h1 className="text-xl font-bold">Authorize Application</h1>
          <p className="text-muted-foreground text-sm">Grant access to your profile</p>
        </div>

        <div className="mb-6 flex items-center gap-3">
          {consentData.client.logo_uri ? (
            <img
              src={consentData.client.logo_uri}
              alt={consentData.client.name}
              className="size-10 rounded-md object-cover"
            />
          ) : (
            <div className="bg-muted text-muted-foreground flex size-10 items-center justify-center rounded-md">
              <FileText className="size-5" />
            </div>
          )}
          <div className="min-w-0">
            <h2 className="truncate font-semibold">{consentData.client.name}</h2>
            {consentData.client.uri ? (
              <p className="text-muted-foreground truncate text-xs">{consentData.client.uri}</p>
            ) : null}
          </div>
        </div>

        {authorization.redirect_uri || authorization.resource || authorization.scope ? (
          <div className="bg-muted/40 mb-6 space-y-1 rounded-md border p-3 text-xs">
            {authorization.redirect_uri ? (
              <p>
                <span className="text-muted-foreground">Redirect URI: </span>
                <span className="font-mono break-all">{authorization.redirect_uri}</span>
              </p>
            ) : null}
            {authorization.resource ? (
              <p>
                <span className="text-muted-foreground">Resource: </span>
                <span className="font-mono break-all">{authorization.resource}</span>
              </p>
            ) : null}
            {authorization.scope ? (
              <p>
                <span className="text-muted-foreground">Scopes: </span>
                <span className="font-mono break-all">{authorization.scope}</span>
              </p>
            ) : null}
          </div>
        ) : null}

        <div className="mb-6">
          {hasProfile ? (
            <>
              <p className="mb-2 text-sm font-medium">Wants to access your profile:</p>
              <div className="flex items-start gap-3 rounded-md border p-3">
                <User className="text-muted-foreground mt-0.5 size-4 shrink-0" />
                <div>
                  <p className="text-sm font-medium">{consentData.profile?.name}</p>
                  {consentData.profile?.description ? (
                    <p className="text-muted-foreground text-xs">
                      {consentData.profile.description}
                    </p>
                  ) : null}
                </div>
              </div>
            </>
          ) : (
            <>
              <label htmlFor="consent-profile" className="mb-2 block text-sm font-medium">
                Select a profile to authorize:
              </label>
              <select
                id="consent-profile"
                required
                value={selectedProfile}
                onChange={(event) => {
                  setSelectedProfile(event.target.value);
                  if (event.target.value) setSelectionError(null);
                }}
                className={cn(
                  "border-input bg-background h-10 w-full rounded-md border px-3 text-sm",
                  selectionError && !selectedProfile ? "border-red-500" : "",
                )}
              >
                <option value="">Choose a profile...</option>
                {(consentData.availableProfiles ?? []).map((profile) => (
                  <option key={profile.id} value={profile.id}>
                    {profile.name}
                    {profile.description ? ` - ${profile.description}` : ""}
                  </option>
                ))}
              </select>
              {selectionError && !selectedProfile ? (
                <p className="text-destructive mt-1 text-xs">{selectionError}</p>
              ) : null}
            </>
          )}
        </div>

        <div className="mb-6">
          <p className="mb-2 text-sm font-medium">This application will be able to:</p>
          <ul className="space-y-1.5">
            {consentData.permissions.map((permission) => (
              <li key={permission} className="flex items-start gap-2 text-sm">
                <Check className="mt-0.5 size-4 shrink-0 text-green-600" />
                <span>{permission}</span>
              </li>
            ))}
          </ul>
        </div>

        <div className="mb-4 flex gap-3">
          <Button
            variant="outline"
            className="flex-1"
            onClick={() => submit("deny")}
            disabled={submitting}
          >
            {submitting ? "Processing..." : "Deny"}
          </Button>
          <Button className="flex-1" onClick={() => submit("approve")} disabled={submitting}>
            {submitting ? "Processing..." : "Authorize"}
          </Button>
        </div>

        <p className="text-muted-foreground text-center text-xs">
          By authorizing, you allow this application to access your profile's MCP tools and data.
          You can revoke access at any time from your profile settings.
        </p>
      </div>
    </div>
  );
}
