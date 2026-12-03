import { MemoryRouter, Route, Routes } from "react-router-dom";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { OAuthClientCredentialsProvider } from "@/contexts/oauth-credentials";
import OAuthClientsNewPage from "@/pages/oauth-clients/new";
import OAuthClientsListPage from "@/pages/oauth-clients/list";
import OAuthAuthorizePage from "@/pages/oauth-authorize";

const mocks = vi.hoisted(() => ({
  auth: {
    user: {
      id: "admin",
      email: "owner@example.com",
      username: "admin",
      name: "Admin User",
    },
    loading: false,
    authenticated: true,
    login: vi.fn(),
    logout: vi.fn(),
    refreshAuth: vi.fn(),
    refreshToken: vi.fn(),
  },
}));

vi.mock("@/contexts/auth", () => ({
  useAuth: () => mocks.auth,
}));

const CREATED_CLIENT = {
  id: "c1",
  clientId: "mcprelay_ci_created",
  name: "My App",
  redirectUris: ["https://app.example/callback"],
  grantTypes: ["authorization_code", "refresh_token"],
  responseTypes: ["code"],
  tokenEndpointAuthMethod: "client_secret_post",
  ownerEmail: "owner@example.com",
  createdAt: "2026-01-06T10:00:00.000Z",
  authorizationCount: 0,
  activeTokenCount: 0,
};

const CONSENT_DATA = {
  client: { id: "mcprelay_ci_created", name: "My App", uri: "https://app.example" },
  profile: { id: "p1", name: "Work Tools", description: "Everyday tools" },
  availableProfiles: [{ id: "p1", name: "Work Tools", description: "Everyday tools" }],
  permissions: [
    'Access MCP tools and resources in the "Work Tools" profile',
    "Execute MCP requests on your behalf",
  ],
  authorization: {
    redirect_uri: "https://app.example/callback",
    resource: "https://mcp-relay.example/api/profiles/p1/mcp",
    scope: "",
    state: "state-123",
    code_challenge: "challenge",
    code_challenge_method: "S256",
    response_type: "code",
  },
};

function jsonResponse(data: unknown, status = 200) {
  return {
    ok: status >= 200 && status < 300,
    status,
    json: async () => data,
    text: async () => JSON.stringify(data),
  } as unknown as Response;
}

function requestUrl(input: RequestInfo | URL): URL {
  const value = typeof input === "string" ? input : input.toString();
  return new URL(value, "http://localhost");
}

const fetchMock = vi.fn();
vi.stubGlobal("fetch", fetchMock);

beforeEach(() => {
  fetchMock.mockReset();
});

function renderApp(entry: string) {
  return render(
    <OAuthClientCredentialsProvider>
      <MemoryRouter initialEntries={[entry]}>
        <Routes>
          <Route path="/admin/oauth/clients" element={<OAuthClientsListPage />} />
          <Route path="/admin/oauth/clients/new" element={<OAuthClientsNewPage />} />
          <Route path="/oauth/authorize" element={<OAuthAuthorizePage />} />
        </Routes>
      </MemoryRouter>
    </OAuthClientCredentialsProvider>,
  );
}

describe("Create OAuth client", () => {
  it("submits the form, reveals the secret, and navigates to the list", async () => {
    const user = userEvent.setup();
    fetchMock.mockImplementation((input: RequestInfo | URL, init?: RequestInit) => {
      const url = requestUrl(input);
      const method = init?.method ?? "GET";
      if (url.pathname === "/api/admin/oauth/clients" && method === "POST") {
        return Promise.resolve(
          jsonResponse(
            {
              id: "c1",
              client_id: "mcprelay_ci_created",
              client_secret: "mcprelay_cs_secret_value",
              client_name: "My App",
              redirect_uris: ["https://app.example/callback"],
            },
            201,
          ),
        );
      }
      if (url.pathname === "/api/admin/oauth/clients" && method === "GET") {
        return Promise.resolve(jsonResponse({ clients: [CREATED_CLIENT] }));
      }
      return Promise.resolve(jsonResponse({ error: "Not found" }, 404));
    });

    renderApp("/admin/oauth/clients/new");

    await user.type(screen.getByPlaceholderText("My Application"), "My App");
    await user.type(
      screen.getByPlaceholderText("https://example.com/callback"),
      "https://app.example/callback",
    );
    await user.click(screen.getByRole("button", { name: "Create Client" }));

    expect(
      await screen.findByText(
        "Please copy the following secret to a secure location. We will not display it again.",
      ),
    ).toBeInTheDocument();
    expect(screen.getByLabelText("Client secret")).toHaveValue("mcprelay_cs_secret_value");
    expect(await screen.findByText("My App")).toBeInTheDocument();

    const postCall = fetchMock.mock.calls.find(([input, init]) => {
      const url = requestUrl(input);
      return (
        url.pathname === "/api/admin/oauth/clients" &&
        (init as RequestInit | undefined)?.method === "POST"
      );
    });
    const body = JSON.parse(String((postCall?.[1] as RequestInit | undefined)?.body));
    expect(body.client_name).toBe("My App");
    expect(body.redirect_uris).toEqual(["https://app.example/callback"]);
    expect(body.token_endpoint_auth_method).toBe("client_secret_post");
    expect(body.grant_types).toEqual(["authorization_code", "refresh_token"]);
    expect(body.response_types).toEqual(["code"]);
    expect(body.owner_email).toBe("owner@example.com");
  });
});

describe("OAuth consent", () => {
  it("posts an authorize request with the original parameters", async () => {
    const user = userEvent.setup();
    fetchMock.mockImplementation((input: RequestInfo | URL, init?: RequestInit) => {
      const url = requestUrl(input);
      const method = init?.method ?? "GET";
      if (url.pathname === "/api/oauth/consent-data") {
        return Promise.resolve(jsonResponse(CONSENT_DATA));
      }
      if (url.pathname === "/api/oauth/authorize" && method === "POST") {
        return Promise.resolve(jsonResponse({ url: "" }));
      }
      return Promise.resolve(jsonResponse({ error: "Not found" }, 404));
    });

    renderApp(
      "/oauth/authorize?client_id=mcprelay_ci_created&redirect_uri=https%3A%2F%2Fapp.example%2Fcallback&response_type=code&state=state-123&code_challenge=challenge&code_challenge_method=S256",
    );

    expect(
      await screen.findByRole("heading", { name: "Authorize Application" }),
    ).toBeInTheDocument();
    expect(screen.getByText("My App")).toBeInTheDocument();
    expect(screen.getByText("Work Tools")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Authorize" }));

    await waitFor(() => {
      const postCall = fetchMock.mock.calls.find(([input, init]) => {
        const url = requestUrl(input);
        return (
          url.pathname === "/api/oauth/authorize" &&
          (init as RequestInit | undefined)?.method === "POST"
        );
      });
      expect(postCall).toBeTruthy();
    });
    const postCall = fetchMock.mock.calls.find(([input, init]) => {
      const url = requestUrl(input);
      return (
        url.pathname === "/api/oauth/authorize" &&
        (init as RequestInit | undefined)?.method === "POST"
      );
    });
    const body = new URLSearchParams(String((postCall?.[1] as RequestInit | undefined)?.body));
    expect(body.get("action")).toBe("approve");
    expect(body.get("client_id")).toBe("mcprelay_ci_created");
    expect(body.get("redirect_uri")).toBe("https://app.example/callback");
    expect(body.get("state")).toBe("state-123");
    expect(body.get("code_challenge")).toBe("challenge");
    expect(body.get("code_challenge_method")).toBe("S256");
    expect(body.get("response_type")).toBe("code");
  });
});
