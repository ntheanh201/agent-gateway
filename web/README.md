# web

React web console for MCP Relay, built with the [Vite+](https://viteplus.dev) toolchain: React 19, TypeScript, Tailwind CSS v4, Radix primitives and lucide icons.

## Development

```bash
pnpm install
pnpm dev           # vp dev, http://127.0.0.1:5173, proxies /api -> :3000
```

The API must be running (`make api`). Configure the proxy target with `API_PROXY_TARGET` if the API is not on `http://127.0.0.1:3000`.

## Build

```bash
pnpm build         # vp build -> dist/
```

The Go API serves `dist/` when `STATIC_DIR` points at it.

## Tests and checks

```bash
pnpm test          # vp test (Vitest + Testing Library, jsdom)
pnpm check         # vp check (Oxfmt, Oxlint, typecheck)
```

Pages are covered by interaction tests that mock the `fetch` boundary and assert rendered states plus request method/URL/body.

## Routes

| Route                                                                                                                              | Purpose                                         |
| ---------------------------------------------------------------------------------------------------------------------------------- | ----------------------------------------------- |
| `/login`                                                                                                                           | SSO login card                                  |
| `/profiles/manage`                                                                                                                 | Default landing page, profile list              |
| `/profiles/create`, `/profiles/:id`, `/profiles/:id/edit`, `/profiles/templates`                                                   | Profile management                              |
| `/mcp-servers/view`, `/mcp-servers/install`, `/mcp-servers/register`, `/mcp-servers/create`                                        | Registry browsing and registration              |
| `/api-keys/create`, `/api-keys/manage`                                                                                             | API keys                                        |
| `/client-apps/manage`                                                                                                              | Authorized clients + agent install instructions |
| `/model-providers/create`, `/model-providers/manage`                                                                               | Model providers (admin)                         |
| `/tasks/create`, `/tasks/manage`, `/tasks/:taskId/edit`                                                                            | AI tasks and runs                               |
| `/admin/server-registry/pending`, `/admin/server-registry/manage`, `/admin/server-registry/servers/:serverId`                      | Registry review                                 |
| `/admin/users/manage`, `/admin/users/:userId`                                                                                      | Users and roles                                 |
| `/admin/activity/platform-audit`, `/admin/audit-logs/:logId`, `/admin/activity/client-overview`, `/admin/activity/server-insights` | Audit/activity                                  |
| `/admin/oauth/clients`, `/admin/oauth/clients/new`, `/admin/oauth/clients/:id/edit`                                                | OAuth client administration                     |
| `/oauth/authorize`                                                                                                                 | OAuth consent screen                            |
| `/docs/create-profile`, `/docs/use-mcp-servers`, `/docs/create-mcp-servers`                                                        | Documentation                                   |

`/` redirects to `/profiles/manage`. The app shell (sidebar, breadcrumbs, user menu) wraps every page except login and the OAuth consent screen.

## Design system

Design tokens live in `src/index.css` (Tailwind v4 `@theme inline`): the dark-teal `--primary`/`--accent`, `--radius: 0.625rem`, sidebar palette and the system font stack. Shared primitives are in `src/components/ui/`.
