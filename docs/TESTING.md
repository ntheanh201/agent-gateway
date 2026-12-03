# Testing MCP Relay

The project ships three complementary suites.

## 1. Go unit + integration tests

```bash
cd api
go test ./... -count=1
```

- `internal/security` — Iron seal/unseal compatibility with `@hapi/iron` (Node-generated fixture), tamper detection, hashing.
- `internal/app` — end-to-end HTTP tests against a real Postgres database, using a mock OIDC provider:
  - OIDC login → callback → session → logout, PKCE/state/nonce handling
  - first-user Super Admin assignment, RBAC capability checks
  - users, API keys, roles, audit logs, model providers (validation + Iron-sealed storage)
- Handler package tests — route-specific validation, multipart uploads, MCP proxy framing, OAuth flows, task runner.

Each test creates an isolated database (`mcp_relay_test_<nano>`) and drops it afterwards. The admin connection defaults to `postgresql://postgres:password@127.0.0.1:5432/postgres`; override with `TEST_ADMIN_DATABASE_URL`.

## 2. Console tests

```bash
cd web
./node_modules/.bin/vp test --run
```

Vitest + Testing Library + jsdom. API calls are mocked at the `fetch` boundary; tests assert rendered states, form validation, request method/URL/body, capability gating and confirmation flows.

## Garage/S3 integration test

With the dependency stack running (`make deps`), exercise the real S3 client against Garage:

```bash
cd api
GARAGE_TEST_ENDPOINT=http://127.0.0.1:3900 \
GARAGE_TEST_KEY=GK0123456789abcdef \
GARAGE_TEST_SECRET=0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef \
go test ./internal/storage -run Garage -count=1 -v
```

It checks bucket head/create, upload, presigned download and delete. The same test can target AWS S3 or MinIO by changing the endpoint/credentials. It is skipped unless `GARAGE_TEST_ENDPOINT` is set.

## Test database

```bash
docker compose up -d postgres
```

Postgres is exposed on `127.0.0.1:5432` with user `postgres`, password `password`.
