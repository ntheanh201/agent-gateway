# api

Go server for MCP Relay: REST API, OAuth 2.1 authorization server, MCP proxy, session handling and task runner.

## Layout

```
cmd/api/                 entrypoint (env loading, schema, graceful shutdown)
internal/
  app/                   router wiring and integration tests
  config/                environment validation and defaults
  database/              pgx pool, transactions, embedded schema runner
  httpx/                 JSON/error/timestamp helpers, middleware, SPA static serving
  session/               server-side cookie sessions (Postgres)
  oidc/                  OIDC discovery, authorization-code + PKCE + nonce
  auth/                  session + API-key authentication
  rbac/                  roles, capabilities, privilege-escalation rules
  audit/                 audit-log writes and queries
  security/              secret encryption, hashing, randomness
  storage/               S3-compatible uploads and presigned URLs (Garage/MinIO/AWS)
  email/                 SES v2 / Resend task output
  ai/                    OpenAI-compatible, Anthropic and Bedrock clients
  modelproviders/        provider CRUD + encryption + validation
  mcpclient/             MCP protocol client (streamable HTTP + SSE fallback)
  profilemcp/            profile aggregation, allowed-tool filtering, tool executor
  tasks/                 background runner, mustache, output actions, SSRF policy
  handlers/<domain>/     HTTP handlers, each with a Register(r chi.Router)
migrations/              initial database schema (embedded)
```

## Running

```bash
cp ../hack/env.example .env
go run ./cmd/api
```

On boot the server applies the embedded initial schema, validates the
environment, initialises the S3 bucket (warning only on failure), starts the
task runner and listens on `PORT`/`HOST`.

## Tests

```bash
go test ./... -count=1
```

Integration tests create isolated Postgres databases and a mock OIDC provider; no
external services are required besides Postgres. See
[`../docs/TESTING.md`](../docs/TESTING.md).

## Runtime conventions

- JSON timestamps are ISO 8601 UTC strings with millisecond precision.
- Error responses use `{statusCode, error, message}`; validation failures use
  HTTP 400 and include the offending field in `message`.
- Audit statistics expose `COUNT(*)` values as strings.
- The session cookie is named `sessionId`, signed with HMAC-SHA256, backed by the
  Postgres `sessions` table and refreshed with rolling expiry.
- OAuth and provider secrets are encrypted/sealed with `IRON_SECRET`; salted
  hashes protect client secrets, authorization codes and token secrets.
