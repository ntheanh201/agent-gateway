# OAuth 2.1 and OIDC

MCP Relay uses OAuth in two directions:

1. **Authorization server for MCP clients.** AI clients authenticate users and
   obtain tokens bound to a profile MCP resource.
2. **OAuth client to upstream providers.** Installed MCP servers may require
   their own OAuth authorization; MCP Relay performs that flow per installation.

The console itself authenticates with OIDC, documented in
[`api-core.md`](api-core.md).

## Authorization server

### Metadata

Public discovery documents:

| Method | Path | Document |
| --- | --- | --- |
| `GET` | `/.well-known/oauth-authorization-server` | authorization-server metadata |
| `GET` | `/.well-known/oauth-protected-resource` | generic protected resource |
| `GET` | `/api/profiles/{profileId}/.well-known/oauth-protected-resource` | profile resource metadata |
| `GET` | `/.well-known/oauth-protected-resource/api/profiles/{profileId}/mcp` | profile resource shim |

The profile resource URI is:

```text
<CORS_ORIGIN>/api/profiles/<profile-id>/mcp
```

### Dynamic client registration

`POST /api/oauth/register` accepts client metadata and returns a client ID and
secret. Registration is open to MCP clients; no console session is required.

Supported metadata includes redirect URIs, client name, logo/URI, grant types,
response types, token endpoint auth method and scopes. Public clients may omit a
secret when PKCE is used.

Client identifiers use the `mcprelay_ci_` prefix; secrets use `mcprelay_cs_`.

### Authorization flow

```text
MCP client                        MCP Relay                      User
    │                                │                            │
    │ GET /api/oauth/authorize ─────▶│                            │
    │  client_id, redirect_uri,      │                            │
    │  resource, PKCE challenge      │                            │
    │                                │ consent screen / session ─▶│
    │                                │◀──────── approve ──────────│
    │◀── 302 redirect_uri?code=… ────│                            │
    │                                │                            │
    │ POST /api/oauth/token ────────▶│                            │
    │  code + code_verifier          │                            │
    │◀── access_token + refresh ─────│                            │
```

Rules:

- Only the `code` response type is supported.
- PKCE is required for public clients (and supported for confidential clients).
- `resource` is stored with the authorization and bound to issued tokens.
- Consent is persisted per user, client and resource.
- Authorization codes are single-use, short-lived and stored hashed.
- Access tokens are resource-bound; refresh tokens rotate on use.

### Token and revocation endpoints

| Method | Path | Purpose |
| --- | --- | --- |
| `GET` | `/api/oauth/authorize` | render/redirect authorization request |
| `POST` | `/api/oauth/authorize` | approve or deny consent |
| `GET` | `/api/oauth/consent-data` | data for the consent screen |
| `POST` | `/api/oauth/token` | authorization-code and refresh grants |
| `POST` | `/api/oauth/revoke` | revoke access or refresh token |
| `GET` | `/api/oauth/clients` | list the user's authorized clients |
| `DELETE` | `/api/oauth/clients/revoke` | revoke a user's authorization |

Admin routes under `/api/admin/oauth/clients` manage client records and
software statements.

## Token format

OAuth values are signed, opaque strings:

```text
mcprelay_<kind>_<base64url payload>.<base64url HMAC>
```

| Kind | Prefix | Use |
| --- | --- | --- |
| client ID | `mcprelay_ci_` | OAuth client identifier |
| client secret | `mcprelay_cs_` | client authentication |
| access token | `mcprelay_at_` | profile MCP access |
| refresh token | `mcprelay_rt_` | token refresh |
| authorization code | `mcprelay_ac_` | code exchange |

The payload contains a 16-byte identifier, an 8-byte timestamp and 24 random
bytes. The HMAC uses the server signing key. Prefixes are not part of the signed
payload.

The database stores:

- client IDs as text
- authorization codes and access/refresh token strings for display and lookup
- salted hashes of client secrets, code secrets and token secrets
- token identifiers for indexed validation

Secrets are never returned after creation.

## Protected-resource middleware

MCP profile endpoints validate bearer tokens as follows:

1. Require the `Bearer` scheme.
2. Recognize an OAuth access token by prefix.
3. Verify the signature and lookup the token identifier.
4. Verify the salted token secret and revocation state.
5. Require the token's resource URI to match the requested profile.
6. Require the token user to own the profile.

Failures return `401 invalid_token` or `403 insufficient_scope` with an
RFC 9728 `WWW-Authenticate` challenge.

## Outbound OAuth

Upstream MCP servers may require OAuth. The API supports:

- authorization-code + PKCE
- Dynamic Client Registration
- encrypted client credentials per installation
- refresh and revocation
- provider error reporting for debugging

### Discovery proxy

`POST /api/oauth/discover` resolves OAuth endpoints for an upstream MCP URL:

- accepts `{ "url": "https://..." }`
- posts an MCP `initialize` probe to read the `WWW-Authenticate` challenge
- falls back to RFC 9728 protected-resource metadata locations
- resolves authorization-server metadata using RFC 8414 path insertion and
  appended forms
- returns authorization, token, revoke and registration endpoints, PKCE methods
  and resource scopes

Discovery runs server-side to avoid browser CORS restrictions. Every URL fetched
during discovery passes the SSRF policy; redirects are not followed.

### Outbound client registration

When the provider advertises a registration endpoint, the API registers a
client with:

- the console callback `<CORS_ORIGIN>/api/oauth/callback`
- client name **MCP Relay**
- client URI and logo from the console origin
- authorization-code and refresh grants
- `client_secret_post` authentication
- PKCE where supported

The resulting client secret is sealed with `IRON_SECRET` and stored with the
installation. When no registration endpoint exists, the operator supplies a
client ID and secret.

### Outbound flow endpoints

| Method | Path | Purpose |
| --- | --- | --- |
| `GET` | `/api/oauth/login/{serverId}` | start upstream authorization |
| `GET` | `/api/oauth/login/installation/{installationId}` | start installation authorization |
| `GET` | `/api/oauth/callback` | complete upstream authorization |
| `GET` | `/api/oauth/test/authorize` | test authorization popup |
| `GET` | `/api/oauth/test/status` | poll test status |
| `GET` | `/api/oauth/status/installation/{installationId}` | installation token status |
| `POST` | `/api/oauth/revoke/installation/{installationId}` | revoke installation token |

## Security invariants

- OAuth access tokens are scoped to one profile resource.
- Token secrets are verified against salted hashes before use.
- Client secrets and upstream tokens are sealed at rest.
- Redirect URIs are normalized and matched exactly.
- Expired or revoked tokens are rejected.
- Authorization codes cannot be reused.
- Downstream token responses include only scopes granted by the user.
