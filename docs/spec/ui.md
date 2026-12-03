# Web Console

The web console is a React single-page application in `web/`. It talks only to
the JSON API and renders the management surface for profiles, MCP servers, tasks,
OAuth clients and administration.

## Stack

- React 19
- Vite+ toolchain for dev/build/test/format/lint
- Tailwind CSS v4 with `oklch` design tokens
- Radix primitives for dialogs, menus, tabs, selects and tooltips
- lucide-react icons
- react-router-dom
- Vitest + Testing Library + jsdom for component tests

Development runs on `:5173` and proxies `/api` to the Go API on `:3000`.

## Providers

- `AuthProvider` loads the current session and exposes the user and logout.
- `RBACProvider` loads roles/capabilities and provides capability checks.
- `OAuthClientCredentialsProvider` exposes the OAuth client credentials needed by
  the consent flow.
- `ThemeProvider` persists `light`, `dark` or `auto`, applies the `dark` class to
  `<html>` and follows `prefers-color-scheme` in auto mode.
- `RouterProvider` renders the route tree.

## Routes

| Path | Page |
| --- | --- |
| `/login` | SSO login card |
| `/` | redirect to `/profiles/manage` |
| `/profiles/manage` | profile list |
| `/profiles/create` | create profile |
| `/profiles/:profileId` | profile detail |
| `/profiles/:profileId/edit` | edit profile |
| `/profiles/templates` | profile templates |
| `/mcp-servers/view` | approved server catalog |
| `/mcp-servers/install` | install a server into a profile |
| `/mcp-servers/register` | register or edit a server |
| `/mcp-servers/create` | server creation entry point |
| `/api-keys/manage` | list API keys |
| `/api-keys/create` | create an API key |
| `/client-apps/manage` | authorized clients / agent setup |
| `/tasks/manage` | task list |
| `/tasks/create` | create a task |
| `/tasks/:taskId/edit` | edit a task and view runs |
| `/model-providers/manage` | model providers |
| `/model-providers/create` | create a provider |
| `/admin/server-registry/pending` | registry review queue |
| `/admin/server-registry/manage` | registry management |
| `/admin/server-registry/servers/:serverId` | registry detail |
| `/admin/users/manage` | users and roles |
| `/admin/users/:userId` | user detail |
| `/admin/oauth/clients` | OAuth client administration |
| `/admin/oauth/clients/new` | create OAuth client |
| `/admin/oauth/clients/:id/edit` | edit OAuth client |
| `/admin/activity/platform-audit` | platform audit |
| `/admin/activity/client-overview` | client overview |
| `/admin/activity/server-insights` | server insights |
| `/admin/audit-logs/:logId` | audit log detail |
| `/oauth/authorize` | OAuth consent screen |
| `/docs` | documentation index |
| `/docs/create-profile` | profile guide |
| `/docs/use-mcp-servers` | MCP client guide |
| `/docs/create-mcp-servers` | server registration guide |

## Application shell

Authenticated pages render inside `AppShell`:

- collapsible sidebar on desktop
- drawer sidebar on mobile
- logo and product mark
- breadcrumbs derived from the current route
- section headings and colored navigation icons
- user menu with account details, sign-out and theme switcher
- content area with page header and screens

The shell is not a router layout route; each protected page wraps itself in the
shell through the route helpers. Login and the OAuth consent page use their own
full-page layouts.

## Sidebar

The sidebar has two groups:

- **Your workspace:** Profiles, Tasks, MCP Servers, API Keys, Client Apps,
  Documentation
- **Administration:** Model Providers, Server Registry, Users, OAuth, Activity
  (rendered only when the user has the corresponding capability)

Active links use a solid accent background and a high-contrast foreground. The
section headings are larger and fully opaque for readability. The user menu uses
a light hover surface and keeps the email readable on hover.

## Theme

`ThemeProvider` stores the selection under `mcp-relay-theme` and supports:

- **Light** — light surfaces
- **Dark** — dark teal-slate surfaces with a dark background gradient
- **Auto** — follows the operating system and updates when the preference changes

An inline boot script in `index.html` applies the stored theme before React mounts
to avoid a flash.

## Data layer

`src/lib/api.ts` is the small fetch wrapper used by pages:

- sends cookies with same-origin requests
- serializes JSON bodies
- builds query strings
- decodes JSON and throws an `ApiError` for non-2xx responses
- supports form data and URL-encoded bodies

Page components own their loading, error, empty and success states. There is no
global data cache; lists are refreshed explicitly.

## Access control

- `ProtectedRoute` redirects unauthenticated users to `/login`.
- `RBACProvider` exposes `hasCapability` / `hasAnyCapability`.
- Navigation entries are filtered by capability.
- Admin pages render an access-denied state when the caller lacks the required
  capability; the API enforces the same rule.

## Design system

Design tokens live in `src/index.css`:

- `--background`, `--foreground`, `--card`, `--muted`, `--border`, `--ring`
- `--primary`, `--secondary`, `--accent`, `--destructive`
- sidebar-specific tokens
- `--radius` and the font stack

Reusable primitives live in `src/components/ui/`; page-specific components live
under `src/components/<domain>/`.

## Testing

Component tests use Vitest and Testing Library. HTTP calls are mocked at the
`fetch` boundary. Tests cover:

- rendering and navigation
- form validation and request bodies
- capability-gated UI
- login and OIDC callback states
- OAuth discovery and registration dialogs
- theme switching and persistence
- sidebar rendering with and without admin capabilities

Run them with:

```bash
cd web
npm run test
```
