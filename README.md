<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="web/public/logo-horizontal-dark.png">
    <img src="web/public/logo-horizontal.png" alt="MCP Relay" width="420">
  </picture>
</p>

# MCP Relay

[English](README.md) · [Tiếng Việt](README.vi.md)

[![CI](https://github.com/tuananh/mcp-relay/actions/workflows/ci.yml/badge.svg)](https://github.com/tuananh/mcp-relay/actions/workflows/ci.yml)

MCP Relay is a self-hosted platform for managing MCP (Model Context Protocol) servers, profiles, API keys, OAuth clients and AI tasks. This repository contains:

| Directory | Description |
| --- | --- |
| [`api/`](api) | Go API server: REST endpoints, OAuth 2.1 authorization server, MCP proxy and task runner |
| [`web/`](web) | React web console built with the [Vite+](https://viteplus.dev) toolchain, React 19, Tailwind v4 and Radix UI; typography uses [Recursive](https://fonts.google.com/specimen/Recursive) from Google Fonts |
| [`docs/spec/`](docs/spec) | API and UI specifications |

## Architecture

![MCP Relay architecture](docs/screenshots/architecture.png)

MCP Relay sits between AI clients, identity providers and MCP servers. LLM clients connect through a governed profile endpoint, users sign in through OIDC, and every tool call is authorized, proxied and audited.

### Agent Gateway

![Agent Gateway architecture](docs/screenshots/agent-gateway-architecture.png)

Agent Gateway adds an agent layer on top of the same relay. People keep using the profile MCP endpoint, while agents get their own `agt_` keys and three more entry points: the agent API (`/agent/v1`), an A2A proxy (`/a2a/{agent}`) and OTLP trace ingest (`/v1/traces`), plus an optional LLM plane through an LLM gateway. Every entry point shares one control layer: agent registry, grants, a risk gate that turns writes into proposals a human approves, CEL policies, guardrails, audit and a kill switch. Agents and MCP servers are published through ARD discovery, and traces flow to your tracing backend.

![Agent Gateway call paths](docs/screenshots/agent-gateway-call-paths.png)

A caller first finds a resource through ARD, then calls it through the profile MCP, the agent API or the A2A proxy. All three paths pass the same gate. See [Integrating your agent](docs/agent-integration.md).

## Screenshots

| Login | Profiles |
| --- | --- |
| ![Login](docs/screenshots/login.png) | ![Manage Profiles](docs/screenshots/profiles.png) |

| Task editor | MCP server registration |
| --- | --- |
| ![Create task](docs/screenshots/task-create.png) | ![Register server](docs/screenshots/register.png) |

## Why MCP Relay

Organizations adopting MCP quickly run into practical questions: which servers are approved, who can use which tools, how each person authenticates to each upstream service, and how to audit what happened. MCP Relay is built around those requirements.

- **A curated, approved catalog.** Admins register and review MCP servers, publish them to the registry and control the tools each one exposes. Users browse a catalog of servers that have been approved for use.
- **A personal MCP endpoint per user.** Each user installs approved servers into their own profiles. Every profile exposes its own MCP endpoint (`/api/profiles/<profile>/mcp`) that can be connected to an AI chat client or agent.
- **Per-user credentials, never shared.** Upstream OAuth is handled per installation: MCP Relay runs authorization-code + PKCE flows and supports Dynamic Client Registration (DCR) where the provider allows it. Client secrets and tokens are encrypted at rest, bound to the profile resource, and used only for that profile's endpoint.
- **Identity and access control.** OIDC login, session/API-key authentication and RBAC capabilities determine who can publish servers, manage users, run tasks or administer OAuth clients.
- **Audit logging.** Profile changes, server installations, registry reviews, tool calls and task runs are recorded in the audit log.
- **Centralized LLM providers.** Admins configure OpenAI, OpenAI-compatible, Anthropic and Bedrock credentials once. Provider secrets stay server-side and are never distributed to end users; tasks use the configured provider under the user's permissions.
- **Automation without exposing credentials.** Tasks combine prompts, MCP tools and output actions — structured output, email, webhooks or task chains — while credentials and policy remain on the server.
- **Self-hosted by design.** Runs on Postgres, an S3-compatible object store and your existing OIDC provider, with no external control plane.

## Quick start

Prerequisites: Go 1.26+, Node 22.22+ (or 24.15+/26+), Docker (for Postgres, Dex and Garage).

```bash
# 1. Start Postgres, Dex (OIDC) and Garage (S3)
make deps

# 2. Configure and run the Go API
cp hack/env.example api/.env
make api            # http://127.0.0.1:3000, applies migrations on boot

# 3. In another terminal, run the console
make web-install
make web            # http://127.0.0.1:5173 (proxies /api to :3000)
```

Sign in with the Dex demo account:

- email: `admin@example.com`
- password: `password`

The first account created is automatically granted the **Super Admin** role.

### Production-style build

```bash
make build
STATIC_DIR=web/dist ./api/bin/mcp-relay
```

The dependency stack uses Docker host networking (Linux) so Postgres, Dex and Garage are reachable on `127.0.0.1`; on Docker Desktop, swap `network_mode: host` for the equivalent `ports:` mappings (5432, 5556, 3900-3903). Garage uses its official image directly: `server --single-node --default-bucket` bootstraps the layout and creates the deterministic development access key and asset bucket.

Postgres 19 stores its data under `/var/lib/postgresql/<major>/docker`. An existing `mcp-relay-pgdata` volume from the Postgres 16 setup is not readable by the 19 image (the container refuses to start instead of silently re-initialising). Remove just the Postgres volume to start fresh, keeping Garage data: `docker compose down && docker volume rm mcp-relay_mcp-relay-pgdata`.

The Go server serves the built SPA and falls back to `index.html` for client-side routes (HTML requests), while unknown API routes return JSON 404s.

## Environment

All variables and defaults are documented in [`api/internal/config/config.go`](api/internal/config/config.go) and [`hack/env.example`](hack/env.example). The API loads `.env` when present.

Highlights:

- `SESSION_SECRET` / `IRON_SECRET` (≥32 chars) — cookie signing and secret sealing. Iron output is byte-compatible with `@hapi/iron`.
- `DATABASE_URL` — Postgres. Migrations are embedded and applied automatically, tracked in the `_migrations` table.
- `OIDC_ISSUER_URL`, `OIDC_CLIENT_ID`, `OIDC_CLIENT_SECRET` — OIDC login (authorization code + PKCE + nonce).
- `CORS_ORIGIN` — the console origin; also used to build the OIDC `redirect_uri` and post-login redirect.
- `AWS_*`, `S3_*` — S3-compatible storage for server logos. The compose stack starts [Garage](https://garagehq.deuxfleurs.fr/) and pre-creates the `mcp-relay-assets` bucket; any S3-compatible store works.
- `TASK_PROCESS_INTERVAL_MS`, `MAX_TOOL_ROUNDTRIPS` — task-runner tuning.
- `AWS_SES_FROM` or `RESEND_API_KEY`/`RESEND_FROM` — task email output.
- `WEBHOOK_POLICY_ALLOW_INTERNAL` — SSRF allow-list for webhook output actions.

## API

The API includes:

- Session/OIDC auth (`/api/auth/*`), API-key auth (`mcpr_…` bearer tokens), users, RBAC and audit logs
- MCP server registry, review workflow, tool discovery, SSE/streamable MCP proxy and profiles
- Profile installations (allowed-tool filtering, DCR/OAuth configuration)
- OAuth 2.1 authorization server: DCR, PKCE authorization, consent, tokens, refresh, revocation, well-known documents
- Task templates, runs, background task runner, tool-call loop, structured/log/email/webhook/task-chained outputs
- Model providers (OpenAI, OpenAI-compatible, Anthropic, Bedrock) with Iron-sealed secrets
- S3 presigned logo URLs and multipart uploads

See [`docs/spec/`](docs/spec) for the exact request/response contract.

### Wire identifiers

Protocol-level identifiers use fixed values: API keys use the `mcpr_` prefix, OAuth artifacts use `mcprelay_*`, and the session cookie is `sessionId`. API keys must be reissued, and OAuth clients/tokens using the previous identifiers must re-register or re-authenticate.

## Console

The console includes:

- Profiles (create/manage/detail/edit/templates)
- MCP servers (browse/install/register/create) and admin registry review
- API keys, client apps, documentation
- Tasks (create/manage/edit, run history)
- Model providers (admin)
- Users, roles, audit logs and activity
- OAuth client administration and the OAuth consent screen

It uses Tailwind v4 `oklch` design tokens, Radix primitives and lucide icons, with the Vite+ toolchain for dev/build/test/format/lint.

## Testing

```bash
make test-go          # Go unit + integration tests (real Postgres, mock OIDC)
make test-web         # Vitest component tests
```

`make test-go` requires a local Postgres reachable at `postgresql://postgres:password@127.0.0.1:5432/postgres` (override with `TEST_ADMIN_DATABASE_URL`). Each test creates and drops its own database.

## Documentation

- [`docs/spec/`](docs/spec) — API and UI specifications
- [`docs/TESTING.md`](docs/TESTING.md) — test setup and integration tests
- [`docs/agent-integration.md`](docs/agent-integration.md) — integrating your agent with Agent Gateway (MCP tools, A2A, LLM, traces)
- [`deploy/`](deploy) — running Agent Gateway for a team on one Docker host

## License

MIT
