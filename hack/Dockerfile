# syntax=docker/dockerfile:1

# --- Web build -------------------------------------------------------------
FROM node:24-bookworm-slim AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json* ./
RUN npm install --no-audit --no-fund
COPY web/ ./
RUN ./node_modules/.bin/vp build

# --- Go build --------------------------------------------------------------
FROM golang:1.26-bookworm AS api
WORKDIR /src/api
COPY api/go.mod api/go.sum ./
RUN go mod download
COPY api/ ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/mcp-relay-api ./cmd/api

# --- Runtime ---------------------------------------------------------------
FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates && \
    rm -rf /var/lib/apt/lists/* && useradd --system --uid 10001 --create-home mcprelay

WORKDIR /app
COPY --from=api /out/mcp-relay-api /app/mcp-relay-api
COPY --from=web /src/web/dist /app/static
RUN chown -R mcprelay:mcprelay /app
USER mcprelay

ENV NODE_ENV=production \
    HOST=0.0.0.0 \
    PORT=3000 \
    STATIC_DIR=/app/static

EXPOSE 3000
ENTRYPOINT ["/app/mcp-relay-api"]
