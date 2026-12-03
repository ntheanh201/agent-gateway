export interface ApiErrorBody {
  error?: string;
  message?: string;
  [key: string]: unknown;
}

export class ApiError extends Error {
  response: { data: ApiErrorBody; status: number };

  constructor(message: string, response: { data: ApiErrorBody; status: number }) {
    super(message);
    this.name = "ApiError";
    this.response = response;
  }
}

type RequestOptions = Omit<RequestInit, "body"> & {
  body?: unknown;
  query?: Record<string, string | number | boolean | null | undefined>;
};

function buildQuery(query?: RequestOptions["query"]): string {
  if (!query) return "";
  const params = new URLSearchParams();
  for (const [key, value] of Object.entries(query)) {
    if (value === undefined || value === null || value === "") continue;
    params.set(key, String(value));
  }
  const serialized = params.toString();
  return serialized ? `?${serialized}` : "";
}

async function request<T>(path: string, options: RequestOptions = {}): Promise<T> {
  const { body, query, headers, ...rest } = options;
  const requestHeaders = new Headers(headers);
  let payload: BodyInit | undefined;

  if (body instanceof FormData || body instanceof URLSearchParams) {
    payload = body;
  } else if (body !== undefined) {
    requestHeaders.set("Content-Type", "application/json");
    payload = JSON.stringify(body);
  }

  const response = await fetch(`${path}${buildQuery(query)}`, {
    ...rest,
    body: payload,
    credentials: "include",
    headers: requestHeaders,
  });

  if (response.status === 204) {
    return {} as T;
  }

  const data = (await response.json().catch(() => ({ error: "Request failed" }))) as T &
    ApiErrorBody;

  if (!response.ok) {
    throw new ApiError(data.error || `HTTP ${response.status}`, {
      data,
      status: response.status,
    });
  }

  return data;
}

export const api = {
  request,
  get: <T>(path: string, query?: RequestOptions["query"]) =>
    request<T>(path, { method: "GET", query }),
  post: <T>(path: string, body?: unknown) => request<T>(path, { method: "POST", body }),
  put: <T>(path: string, body?: unknown) => request<T>(path, { method: "PUT", body }),
  del: <T>(path: string, body?: unknown) => request<T>(path, { method: "DELETE", body }),
  postForm: <T>(path: string, body: FormData) => request<T>(path, { method: "POST", body }),
  postUrlEncoded: <T>(path: string, body: URLSearchParams) =>
    request<T>(path, {
      method: "POST",
      body,
      headers: { "Content-Type": "application/x-www-form-urlencoded" },
    }),
};
