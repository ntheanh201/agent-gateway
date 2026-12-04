# Deploying Agent Gateway on one Docker host

A small, persistent install for a team: the gateway, Postgres, Dex for sign-in, Garage for S3 storage and Jaeger
for traces, on one machine with Docker Compose. For integrating agents once it runs, see
[`docs/agent-integration.md`](../docs/agent-integration.md).

## What runs where

| Service | Listens on | Notes |
| --- | --- | --- |
| app (console + API) | `BIND_ADDR:APP_PORT` (8820) | Host network. |
| dex (OIDC sign-in) | `BIND_ADDR:DEX_PORT` (8821) | Host network; static users, see below. |
| jaeger (trace UI) | `BIND_ADDR:JAEGER_UI_PORT` (8832) | OTLP/HTTP on `127.0.0.1:OTLP_PORT` (8833) for the gateway only. In memory. |
| postgres | `127.0.0.1:POSTGRES_PORT` (8835) | Volume `pgdata`. |
| garage (S3) | `127.0.0.1:GARAGE_PORT` (8836) | Volume `garage`. |

## Install

```sh
# 1. Build the image (or load one you built elsewhere with docker save | docker load)
docker build -f hack/Dockerfile -t agent-gateway:latest .

# 2. Write .env, dex.yaml and garage.toml with fresh secrets (never overwrites them)
cd deploy
PUBLIC_HOST=gateway.internal ./init.sh        # the host name or IP people open in the browser

# 3. Create your own login first: the first user to sign in becomes super admin
./add-user.sh you@example.org

# 4. Start
docker compose up -d
```

`init.sh` takes the ports above, `BIND_ADDR` (defaults to `PUBLIC_HOST`), `NETWORK_SUBNET` (the Compose network;
set it when the host has run out of Docker's default address pools), `ALLOW_INTERNAL` (internal hosts or CIDR
prefixes the gateway may reach for A2A agents and OpenAPI specs; default the RFC 1918 ranges) and
`ADMIN_EMAIL_DOMAIN` (email suffixes allowed to manage OAuth clients).

## Users

Sign-in goes through Dex with static users. `./add-user.sh <email>` adds one and prints a generated password once;
`./remove-user.sh <email>` removes the login (the gateway keeps the user's agents and audit history; suspend
their agents in the console if needed). To use your company's identity provider instead, replace `dex.yaml` with
a Dex connector (LDAP, SAML, OIDC) or point `OIDC_ISSUER_URL`, `OIDC_CLIENT_ID` and `OIDC_CLIENT_SECRET` in `.env`
at any OIDC provider, with redirect URI `http://PUBLIC_HOST:APP_PORT/api/auth/callback`.

Roles are managed in the console (**Roles**, **Users**). Give `manage-registry` to the people who approve agents
and MCP servers.

## LLM plane

Off by default. Either add a connection in the console (**Gateway → Connections**) or set `AIGW_BASE_URL`,
`AIGW_MASTER_KEY` and optionally `AIGW_PUBLIC_BASE_URL` in `.env`. The gateway creates and blocks keys on that
LiteLLM-compatible gateway with the master key, so use one you are allowed to manage.

## Operate

```sh
docker compose ps
docker compose logs -f app
docker compose up -d app                     # after loading a new agent-gateway image; migrations run on start
docker compose exec postgres pg_dump -U postgres agent_gateway | gzip > backup-$(date +%F).sql.gz
```

`.env`, `dex.yaml` and `garage.toml` hold secrets: keep them mode 600 and out of version control (they are in
`.gitignore`). Put a TLS-terminating reverse proxy in front of the console and Dex before exposing them beyond
a trusted network, and then use `https://` in `PUBLIC_HOST`-derived URLs (`CORS_ORIGIN`, `OIDC_ISSUER_URL`, the
Dex issuer and redirect URI). Session cookies become `Secure` once `CORS_ORIGIN` is `https://`; force it
either way with `SESSION_COOKIE_SECURE=true|false`.
