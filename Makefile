# MCP Relay developer tasks

SHELL := /bin/bash
API_DIR := api
WEB_DIR := web
PNPM := npx --yes $(shell node -p "require('./$(WEB_DIR)/package.json').packageManager")

.PHONY: help deps deps-down api web web-install build test test-go test-web lint fmt

help:
	@echo "make deps            Start postgres + dex + garage (S3)"
	@echo "make deps-down       Stop the dependency stack"
	@echo "make web-install     Install web dependencies"
	@echo "make api             Run the Go API on :3000"
	@echo "make web             Run the Vite+ dev server on :5173"
	@echo "make build           Build web assets and the Go binary"
	@echo "make test            Run all Go and web tests"
	@echo "make fmt             Format Go and web sources"

deps:
	docker compose up -d postgres dex garage

deps-down:
	docker compose down

web-install:
	cd $(WEB_DIR) && $(PNPM) install --frozen-lockfile

api:
	cd $(API_DIR) && go run ./cmd/api

web:
	cd $(WEB_DIR) && ./node_modules/.bin/vp dev

build:
	cd $(WEB_DIR) && ./node_modules/.bin/vp build
	cd $(API_DIR) && mkdir -p bin && go build -o bin/mcp-relay ./cmd/api

test: test-go test-web

test-go:
	cd $(API_DIR) && go test ./... -count=1

test-web:
	cd $(WEB_DIR) && ./node_modules/.bin/vp test --run

lint:
	cd $(API_DIR) && go vet ./...
	cd $(WEB_DIR) && ./node_modules/.bin/vp check --no-fmt src

fmt:
	cd $(API_DIR) && gofmt -w .
	cd $(WEB_DIR) && ./node_modules/.bin/vp fmt
