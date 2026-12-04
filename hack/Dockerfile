# syntax=docker/dockerfile:1

# Web build
FROM node:26.14.0-trixie-slim AS web
COPY --from=ghcr.io/pnpm/pnpm:12.26.0 /opt/pnpm /opt/pnpm
RUN for bin in pnpm pn pnpx pnx; do ln -s "/opt/pnpm/$bin" "/usr/local/bin/$bin"; done
WORKDIR /src/web
COPY web/package.json web/pnpm-lock.yaml web/pnpm-workspace.yaml ./
RUN pnpm install --frozen-lockfile
COPY web/ ./
RUN pnpm run build

# API build
FROM golang:1.26-bookworm AS api
WORKDIR /src/api
COPY api/go.mod api/go.sum ./
RUN go mod download
COPY api/ ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/mcp-relay ./cmd/api

# Runtime
FROM cgr.dev/chainguard/static:latest

WORKDIR /app
COPY --from=api /out/mcp-relay /app/mcp-relay
COPY --from=web /src/web/dist /app/static
USER 65532:65532

ENV NODE_ENV=production \
    HOST=0.0.0.0 \
    PORT=3000 \
    STATIC_DIR=/app/static

EXPOSE 3000
ENTRYPOINT ["/app/mcp-relay"]
