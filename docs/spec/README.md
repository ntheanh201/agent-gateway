# MCP Relay — Architecture and Specifications

This directory documents how MCP Relay is designed and how its public surfaces
behave. The specifications describe the current Go API, the React web console and
their shared contracts.

## System context

MCP Relay is a self-hosted platform for giving people controlled access to MCP
servers. It sits between an organization's identity provider, its LLM providers,
its users and the upstream MCP servers those users need.

```text
                       ┌──────────────────────────────┐
                       │        Web console           │
                       │  React 19 · Vite+ · Radix    │
                       └──────────────┬───────────────┘
                                      │ JSON / multipart
                       ┌──────────────▼───────────────┐
                       │           Go API             │
                       │ REST · OAuth 2.1 · MCP proxy │
                       │ task runner · audit · RBAC   │
                       └───┬────────┬────────┬────────┘
                           │        │        │
              ┌────────────▼─┐ ┌────▼─────┐ ┌▼─────────────────┐
              │  PostgreSQL  │ │  Object  │ │  Upstream MCP    │
              │ sessions,    │ │  storage │ │  servers + OAuth │
              │ registry,    │ │  (S3)    │ │  providers       │
              │ runs, audit  │ │          │ │                  │
              └──────────────┘ └──────────┘ └──────────────────┘
                           │
                  ┌────────▼─────────┐
                  │   OIDC provider  │
                  │      (Dex…)      │
                  └──────────────────┘
```

## Components

| Component | Responsibility |
| --- | --- |
| `api/` | Go HTTP API, OAuth 2.1 authorization server, MCP proxy, task runner |
| `web/` | React console for profiles, registry, tasks, API keys, OAuth clients and administration |
| PostgreSQL | Users, sessions, registry, profiles, installations, OAuth state, tasks, runs and audit events |
| S3-compatible storage | MCP server logos and presigned downloads |
| OIDC provider | Human login for the console |
| Upstream MCP servers | MCP endpoints that profiles aggregate and expose to AI clients |

## Design principles

1. **Approved by default.** MCP servers enter the registry through a review
   workflow. Only published servers are installable, and each installation can
   be restricted to an allow-list of tools.
2. **Per-user access paths.** A user's profile is the unit of access. Each
   profile exposes its own MCP endpoint and profiles are owned by users.
3. **Credentials stay server-side.** Upstream OAuth tokens, OAuth client
   secrets, API-key hashes and LLM provider credentials are held by the API.
   End users never receive provider credentials.
4. **Explicit authorization.** Sessions, API keys, OAuth access tokens and RBAC
   capabilities are validated independently for each route.
5. **Auditable activity.** Security-relevant changes and runtime actions emit
   audit events.
6. **Boring deployment.** One Go binary, PostgreSQL, an S3-compatible store and
   an OIDC issuer. No external control plane is required.

## Authentication modes

| Mode | Used by | Transport |
| --- | --- | --- |
| Session cookie | Web console | HTTP-only signed session cookie |
| API key | Scripts and integrations | `Authorization: Bearer mcpr_…` |
| OAuth 2.1 access token | MCP clients using profile endpoints | `Authorization: Bearer mcprelay_at_…` |
| Signed webhook URL | Task webhooks | URL signature + expiry |

## Shared conventions

- JSON request and response bodies use `application/json`; uploads use
  `multipart/form-data`.
- Timestamps are ISO 8601 UTC strings with millisecond precision.
- Missing or expired credentials return `401`; insufficient capabilities return
  `403`; validation failures return `400`.
- Errors use a stable JSON shape with `error` and, where applicable,
  `error_description` or validation details.
- State-changing routes require an authenticated principal and, for
  administrative actions, the relevant RBAC capability.

## Specification map

| Document | Covers |
| --- | --- |
| [`api-core.md`](api-core.md) | configuration, database, sessions, OIDC, API keys, RBAC, audit, model providers |
| [`api-mcp.md`](api-mcp.md) | registry, tool discovery, profiles, installations and MCP transport |
| [`api-oauth.md`](api-oauth.md) | authorization server, DCR, token lifecycle, discovery proxy and outbound OAuth |
| [`api-tasks.md`](api-tasks.md) | tasks, runs, webhooks, output actions and task chains |
| [`ui.md`](ui.md) | web console routes, layout, providers, theming and testing |
