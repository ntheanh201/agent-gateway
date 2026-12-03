# Core API

This document covers configuration, persistence, authentication, authorization,
audit logging and model-provider management. MCP, OAuth and task surfaces are
specified separately.

## Runtime

The API is a single Go binary built from `api/cmd/api`.

- HTTP router: `chi`
- Database driver: `pgx`
- Schema: a single embedded initial schema in `api/migrations`, applied at
  startup and tracked in `_migrations`
- Static SPA: served from `STATIC_DIR`, with `index.html` fallback for HTML
  navigation
- Graceful shutdown on `SIGINT` / `SIGTERM`

## Configuration

Configuration is read from the process environment. A local `.env` file is
loaded when present.

| Variable | Required | Purpose |
| --- | --- | --- |
| `DATABASE_URL` | yes | PostgreSQL connection string |
| `SESSION_SECRET` | yes | session-cookie signing key |
| `IRON_SECRET` | yes | sealing of outbound OAuth tokens and provider secrets |
| `OIDC_ISSUER_URL` | yes | OIDC issuer used for console login |
| `OIDC_CLIENT_ID` | yes | OIDC client identifier |
| `OIDC_CLIENT_SECRET` | yes | OIDC client secret |
| `CORS_ORIGIN` | yes | console origin and base for OAuth redirects/resource URIs |
| `STATIC_DIR` | no | built SPA directory |
| `AWS_REGION` / `AWS_*` | no | S3-compatible storage and optional SES |
| `S3_BUCKET_NAME` | no | logo bucket |
| `WEBHOOK_POLICY_ALLOW_INTERNAL` | no | SSRF allow-list for outbound webhooks and OAuth discovery |
| `TASK_PROCESS_INTERVAL_MS` | no | task polling interval |
| `MAX_TOOL_ROUNDTRIPS` | no | maximum model/tool iterations per run |

Validation happens at startup. Invalid or missing required configuration prevents
the process from serving traffic.

## Database model

The schema is intentionally normalized around a few domains:

- **Identity:** `users`, `user_roles`, `roles`, `sessions`, `api_keys`
- **Registry:** `mcp_servers`, review and tool metadata
- **Profiles:** `profiles`, `profile_servers`, installation credentials
- **OAuth server:** `oauth_clients`, `oauth_authorizations`, `oauth_codes`,
  `oauth_tokens`
- **Tasks:** `tasks`, `task_runs`, run steps and output configuration
- **Audit:** `audit_logs`
- **Providers:** `model_providers`

Foreign keys cascade where ownership deletion implies dependent cleanup. UUID
primary keys are used for domain records; OAuth client IDs and token strings are
opaque, signed values rather than UUIDs.

## Sessions and cookies

The console authenticates with a server-side session:

1. The browser completes the OIDC code flow.
2. The API creates a row in `sessions` and sets an HTTP-only `sessionId` cookie.
3. The cookie value is signed with `SESSION_SECRET`; the session payload lives in
   PostgreSQL and is refreshed with rolling expiry.
4. Logout destroys the session and clears the cookie.

Session-authenticated requests are resolved to an `auth.User` and made available
to handlers. Session cookies are not accepted as API credentials for MCP
resource endpoints.

## OIDC login

`/api/auth/login` redirects to the configured issuer with an authorization-code
request, PKCE and a state/nonce value stored in the session. `/api/auth/callback`
exchanges the code, validates the ID token, and provisions or refreshes the local
user record. The first user provisioned receives the Super Admin role.

Endpoints:

| Method | Path | Purpose |
| --- | --- | --- |
| `GET` | `/api/auth/login` | start OIDC login |
| `GET` | `/api/auth/callback` | complete OIDC login |
| `POST` | `/api/auth/logout` | destroy the session |
| `GET` | `/api/auth/session` | return the current session |
| `POST` | `/api/auth/refresh` | refresh session/OIDC metadata |

## API keys

API keys are issued to authenticated users for programmatic access.

- Format: `mcpr_` followed by a random token.
- Only a SHA-256 hash is stored; the plaintext key is shown once at creation.
- Keys carry scopes and an optional expiry.
- Authentication requires the `mcpr_` prefix, an active key and an unexpired
  record. Key usage updates `last_used_at`.

| Method | Path | Purpose |
| --- | --- | --- |
| `GET` | `/api/api-keys` | list the caller's keys |
| `POST` | `/api/api-keys` | create a key |
| `DELETE` | `/api/api-keys/{keyId}` | delete a key |

## RBAC

Authorization is capability-based:

- Roles carry capability identifiers (for example `manage-registry`,
  `manage-users`, `access-audit`).
- Users may hold multiple roles.
- Route middleware checks a required capability or any of a set.
- The first user is granted **Super Admin**.
- Privilege escalation is blocked: callers cannot grant capabilities they do not
  hold themselves.

Relevant routes:

| Method | Path | Gate |
| --- | --- | --- |
| `GET` | `/api/rbac/me` | authenticated |
| `GET` | `/api/rbac/roles` | any admin capability |
| `POST` | `/api/rbac/assign-role` | role manager |
| `POST` | `/api/rbac/revoke-role` | role manager |
| `POST` | `/api/rbac/bulk-assign-roles` | role manager |

## Audit logging

Audit events record security-relevant actions with actor, action, target,
timestamp and contextual details:

- registry submission, update, approval and rejection
- profile creation, update, deletion and server installation
- API-key and OAuth-client changes
- tool execution, task creation and task-run lifecycle
- role assignment, revocation and denied RBAC checks

Auditors can query the global log, event types and statistics; users can read
their own activity. Audit endpoints require the auditor capability except for
`/api/audit-logs/my`.

## Model providers

Administrators configure LLM providers centrally:

- Anthropic
- OpenAI
- OpenAI-compatible endpoints
- AWS Bedrock

Provider records store model settings, region where relevant, and encrypted
credentials. Secrets are sealed with `IRON_SECRET`, never returned by read
endpoints and never exposed to task owners. Validation performs a minimal
generation request and reports a readable error and the raw provider response
for debugging.

Task runs resolve their provider by ID through the API; provider credentials are
injected server-side.

## Health and errors

| Method | Path | Purpose |
| --- | --- | --- |
| `GET` | `/api/health` | liveness with version metadata |
| `GET` | `/api/ready` | readiness including database connectivity |

Errors are JSON objects. Authentication failures use `401`, authorization
failures `403`, validation failures `400`, missing resources `404`, conflicts
`409` and unexpected failures `500`.
