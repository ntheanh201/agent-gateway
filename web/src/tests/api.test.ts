import { afterEach, describe, expect, it, vi } from "vitest";
import { api, ApiError } from "@/lib/api";

function mockFetch(response: Response) {
  const fn = vi.fn().mockResolvedValue(response);
  vi.stubGlobal("fetch", fn);
  return fn;
}

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("api client", () => {
  it("sends credentialed JSON requests and parses the response", async () => {
    const fetchMock = mockFetch(
      new Response(JSON.stringify({ ok: true }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      }),
    );

    const result = await api.post<{ ok: boolean }>("/api/thing", { a: 1 });

    expect(result).toEqual({ ok: true });
    expect(fetchMock).toHaveBeenCalledOnce();
    const [url, init] = fetchMock.mock.calls[0];
    expect(url).toBe("/api/thing");
    expect(init).toBeDefined();
    expect(init?.credentials).toBe("include");
    expect(init?.method).toBe("POST");
    const headers = init?.headers as Headers | undefined;
    expect(headers?.get("Content-Type")).toBe("application/json");
    expect(init?.body).toBe(JSON.stringify({ a: 1 }));
  });

  it("serializes query parameters and omits empty values", async () => {
    const fetchMock = mockFetch(
      new Response(JSON.stringify({}), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      }),
    );

    await api.get("/api/search", { q: "hello world", limit: 10, empty: "", skip: undefined });

    expect(fetchMock.mock.calls[0][0]).toBe("/api/search?q=hello+world&limit=10");
  });

  it("returns an empty object for 204 responses", async () => {
    mockFetch(new Response(null, { status: 204 }));
    await expect(api.del("/api/thing")).resolves.toEqual({});
  });

  it("throws ApiError with the server message and status", async () => {
    mockFetch(
      new Response(JSON.stringify({ error: "Nope" }), {
        status: 403,
        headers: { "Content-Type": "application/json" },
      }),
    );

    try {
      await api.get("/api/nope");
      throw new Error("expected rejection");
    } catch (error) {
      expect(error).toBeInstanceOf(ApiError);
      const apiError = error as ApiError;
      expect(apiError.message).toBe("Nope");
      expect(apiError.response.status).toBe(403);
    }
  });

  it("falls back to an HTTP status message when the body has no error", async () => {
    mockFetch(new Response(JSON.stringify({}), { status: 500 }));
    await expect(api.get("/api/broken")).rejects.toThrow("HTTP 500");
  });

  it("posts FormData without overriding the content type", async () => {
    const fetchMock = mockFetch(
      new Response(JSON.stringify({}), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      }),
    );
    const form = new FormData();
    form.append("name", "logo");
    await api.postForm("/api/upload", form);

    const headers = fetchMock.mock.calls[0][1]?.headers as Headers;
    expect(headers.get("Content-Type")).toBeNull();
  });
});
