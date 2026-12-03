import { api } from "@/lib/api";

export interface OAuthDiscoveryResult {
  authorizationEndpoint: string;
  tokenEndpoint: string;
  revokeEndpoint: string;
  registrationEndpoint: string;
  supportsDCR: boolean;
  supportedPkceMethods: string[];
  discoveredScopes: string[];
}

function isHttpUrl(value: string): boolean {
  try {
    const url = new URL(value);
    return url.protocol === "http:" || url.protocol === "https:";
  } catch {
    return false;
  }
}

/**
 * Discover OAuth endpoints through the API. Discovery runs server-side so
 * providers whose well-known documents omit CORS headers (GitLab, Supabase)
 * work the same as GitHub, Notion and friends.
 */
export async function discoverOAuthSettings(remoteUrl: string): Promise<OAuthDiscoveryResult> {
  if (!remoteUrl || !isHttpUrl(remoteUrl)) {
    throw new Error("Invalid URL provided");
  }
  return api.post<OAuthDiscoveryResult>("/api/oauth/discover", { url: remoteUrl });
}
