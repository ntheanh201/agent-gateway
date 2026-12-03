import { afterEach, describe, expect, it, vi } from "vitest";
import {
  discoverOAuthSettings,
  type OAuthDiscoveryResult,
} from "@/components/servers/oauth-discovery";

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

const gitlabResult: OAuthDiscoveryResult = {
  authorizationEndpoint: "https://gitlab.com/oauth/authorize",
  tokenEndpoint: "https://gitlab.com/oauth/token",
  revokeEndpoint: "https://gitlab.com/oauth/revoke",
  registrationEndpoint: "https://gitlab.com/oauth/register",
  supportsDCR: true,
  supportedPkceMethods: ["plain", "S256"],
  discoveredScopes: ["mcp", ""],
};

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("discoverOAuthSettings", () => {
  it("delegates discovery to the API so CORS does not block providers", async () => {
    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      expect(String(input)).toBe("/api/oauth/discover");
      expect(init?.method).toBe("POST");
      expect(JSON.parse(String(init?.body))).toEqual({
        url: "https://gitlab.com/api/v4/mcp",
      });
      return jsonResponse(gitlabResult);
    });
    vi.stubGlobal("fetch", fetchMock);

    await expect(
      discoverOAuthSettings("https://gitlab.com/api/v4/mcp"),
    ).resolves.toEqual(gitlabResult);
    expect(fetchMock).toHaveBeenCalledOnce();
  });

  it("rejects invalid URLs without calling the API", async () => {
    const fetchMock = vi.fn();
    vi.stubGlobal("fetch", fetchMock);

    await expect(discoverOAuthSettings("not-a-url")).rejects.toThrow("Invalid URL provided");
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it("surfaces discovery errors from the API", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async () =>
        jsonResponse(
          { error: "No valid OAuth metadata found. Enter the OAuth endpoints manually." },
          502,
        ),
      ),
    );

    await expect(discoverOAuthSettings("https://example.com/mcp")).rejects.toThrow(
      "No valid OAuth metadata found. Enter the OAuth endpoints manually.",
    );
  });
});
