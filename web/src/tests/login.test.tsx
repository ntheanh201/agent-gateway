import { MemoryRouter, Route, Routes } from "react-router-dom";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import LoginPage from "@/pages/login";

const mocks = vi.hoisted(() => ({
  login: vi.fn(),
  state: {
    authenticated: false,
    loading: false,
    user: null,
  },
}));

vi.mock("@/contexts/auth", () => ({
  useAuth: () => ({
    ...mocks.state,
    login: mocks.login,
    logout: vi.fn(),
    refreshAuth: vi.fn(),
    refreshToken: vi.fn(),
  }),
}));

function renderLogin(entry = "/login") {
  return render(
    <MemoryRouter initialEntries={[entry]}>
      <Routes>
        <Route path="/login" element={<LoginPage />} />
        <Route path="/" element={<div>Home page</div>} />
      </Routes>
    </MemoryRouter>,
  );
}

beforeEach(() => {
  mocks.state.authenticated = false;
  mocks.state.loading = false;
  mocks.login.mockClear();
});

describe("LoginPage", () => {
  it("renders the SSO login card and calls login on click", async () => {
    const user = userEvent.setup();
    renderLogin();

    expect(screen.getByAltText("MCP Relay")).toHaveAttribute("src", "/logo.png");
    expect(screen.getByText("Sign in to your MCP control plane")).toBeInTheDocument();
    expect(screen.getByText(/MCP Relay/)).toBeInTheDocument();
    expect(screen.getByText(new RegExp(String(new Date().getFullYear())))).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Sign in with SSO" }));
    expect(mocks.login).toHaveBeenCalledTimes(1);
  });

  it("shows a destructive alert when both error and message are present", () => {
    renderLogin("/login?error=access_denied&message=Your%20session%20expired");

    expect(screen.getByRole("alert")).toHaveTextContent("Your session expired");
  });

  it("does not show the alert when only error is present", () => {
    renderLogin("/login?error=access_denied");

    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("redirects authenticated users to the home route", () => {
    mocks.state.authenticated = true;
    renderLogin();

    expect(screen.getByText("Home page")).toBeInTheDocument();
  });
});
