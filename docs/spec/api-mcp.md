# MCP Registry, Profiles and Transport

This document covers the MCP server catalog, tool discovery, profile
installations and the profile MCP endpoints used by AI clients.

## Conceptual model

```text
MCP server (registry)  ──install──▶  Profile server installation
      │                                   │
      ├── endpoint / transport            ├── allowed tools
      ├── auth configuration              ├── OAuth credentials
      ├── logo                            └── upstream installation token
      └── discovered tools
                                          Profile
                                            ├── owner
                                            ├── visibility
                                            └── endpoint /api/profiles/<id>/mcp
```

A **server** describes an upstream MCP service. A **profile** is a user's
collection of installed servers. An **installation** connects one server to one
profile and carries its own credentials, enabled tools and configuration.

## Server registry

Each server record contains:

- name, description and optional logo
- remote endpoint and transport (`http`, `sse`, or streamable HTTP)
- authentication type (`none`, `oauth`, `apikey`)
- auth configuration and, for API-key auth, the header name
- status in the review lifecycle
- submitter, reviewer and review note
- discovered tool metadata

### Lifecycle

1. A user registers or updates a server. The change enters `pending`.
2. A registry manager reviews it.
3. Approval publishes the server and makes it installable.
4. Rejection keeps it out of the installable catalog and records the reason.

Admin edits to published servers can create a new pending review instead of
changing the published configuration immediately. The registry manager view
compares proposed changes with the published version.

### Tool discovery

The API connects to the server, performs MCP initialization, lists tools and
stores metadata (name, description, input schema). Tool discovery can be
triggered during registration and refreshed later. Connection testing accepts an
optional API key or an existing OAuth test session.

### Registry endpoints

| Method | Path | Access |
| --- | --- | --- |
| `GET` | `/api/mcp/servers` | authenticated; `status=published` for the catalog |
| `POST` | `/api/mcp/servers` | authenticated; multipart registration |
| `GET` | `/api/mcp/servers/check-name` | authenticated |
| `POST` | `/api/mcp/servers/test-connection` | authenticated |
| `GET` | `/api/mcp/servers/{id}` | authenticated |
| `PUT` | `/api/mcp/servers/{id}` | registry manager |
| `POST` | `/api/mcp/servers/{id}/review` | registry manager |
| `DELETE` | `/api/mcp/servers/{id}` | registry manager |
| `GET` | `/api/mcp/servers/{id}/tools` | authenticated |
| `POST` | `/api/mcp/servers/{id}/tools/refresh` | authenticated |
| `GET` | `/api/mcp/servers/{id}/sse` | SSE stream for the server |

Logo uploads accept PNG, JPEG, GIF, WebP and SVG up to 2 MB. Objects are stored
under `logos/<server-id>/` in the configured bucket; reads use presigned URLs.

## Profiles

A profile belongs to a user and has:

- name, description and visibility (`private` or `public`)
- optional agent instructions
- installed servers and their per-installation state
- an active/inactive state

Public profiles can be listed without authentication. Owners manage their own
profiles; profile managers can deactivate or reactivate profiles.

### Installation

Installing a server into a profile creates an installation with:

- the upstream server reference
- enabled/allowed tools (an allow-list)
- auth configuration and encrypted credentials
- OAuth client registration data when DCR is used
- an optional per-installation OAuth token

The installation endpoint returns the effective configuration without exposing
secrets.

### Profile endpoints

| Method | Path | Purpose |
| --- | --- | --- |
| `GET` | `/api/profiles` | list the caller's profiles |
| `GET` | `/api/profiles/public` | list public profiles |
| `POST` | `/api/profiles` | create a profile |
| `GET` | `/api/profiles/{id}` | profile detail |
| `PUT` | `/api/profiles/{id}` | update a profile |
| `DELETE` | `/api/profiles/{id}` | delete a profile |
| `POST` | `/api/profiles/{id}/servers` | install a server |
| `PUT` | `/api/profiles/{profileId}/servers/{serverId}` | update an installation |
| `DELETE` | `/api/profiles/{profileId}/servers/{serverId}` | remove an installation |
| `GET` | `/api/profiles/{profileId}/servers/{serverId}/config` | effective config |
| `POST` | `/api/profiles/{id}/deactivate` | profile manager |
| `POST` | `/api/profiles/{id}/reactivate` | profile manager |

## Profile MCP endpoint

Each profile exposes a JSON-RPC MCP endpoint:

```text
POST /api/profiles/<profile-id>/mcp
```

The API aggregates the profile's enabled servers and exposes a filtered tool
list. Tool calls are routed to the upstream server that owns the tool. Allowed
tools and enabled/disabled state are enforced at call time, not only in
`tools/list`.

### Authentication

The endpoint accepts:

- a session cookie
- an API key (`Authorization: Bearer mcpr_…`)
- an OAuth 2.1 access token (`Authorization: Bearer mcprelay_at_…`)

OAuth tokens are bound to the profile resource (an RFC 8707 resource URI). A
token issued for one profile cannot call another profile. API keys and sessions
are checked against profile ownership.

When no credentials are supplied, the endpoint returns a `401` with an RFC 9728
`WWW-Authenticate` challenge pointing at the profile's protected-resource
metadata.

### Transport forms

The profile MCP surface supports:

| Method | Path | Purpose |
| --- | --- | --- |
| `POST` | `/api/profiles/{profileId}/mcp` | JSON-RPC request/response |
| `GET` | `/api/mcp/{profileId}` | streamable HTTP GET |
| `POST` | `/api/mcp/{profileId}` | streamable HTTP POST |
| `POST` | `/api/mcp/messages` | SSE message producer |
| `GET` | `/api/mcp/sse` | SSE stream |

`/api/api/mcp/...` variants are also served by the router. New clients should
prefer the `/api/...` paths.

## Upstream authentication

Server installations support three authentication modes:

- **None** — no credentials are attached.
- **API key** — the configured header is sent to the upstream server.
- **OAuth** — the installation performs authorization-code + PKCE with the
  upstream authorization server. If the provider supports Dynamic Client
  Registration, MCP Relay registers a client per installation and stores the
  encrypted client secret. Otherwise the operator supplies a client ID and
  secret.

OAuth credentials are isolated per installation and encrypted with
`IRON_SECRET`. See [`api-oauth.md`](api-oauth.md) for the authorization flow.
