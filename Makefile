# Unpilot developer commands (README "Useful commands").
# Windows without make: every target is a plain command; see docs/development.md.

SHELL := bash
GO    ?= go
PNPM  ?= pnpm
IMAGE ?= unpilot/sandbox:dev
SANDBOX_RUNTIME ?= gvisor
export SANDBOX_RUNTIME

.PHONY: help gen image dev dev-full infra test test-go test-agent-linux test-ts e2e smoke egress-test bench lint clean prod-up prod-logs prod-down

PROD := docker compose --env-file .env -f infra/compose/prod.yml

help: ## show targets
	@grep -E '^[a-z-]+:.*##' $(MAKEFILE_LIST) | awk -F':.*## ' '{printf "  %-18s %s\n", $$1, $$2}'

gen: ## regenerate protocol code from packages/protocol/spec
	node packages/protocol/scripts/gen.mjs

image: ## build the sandbox image (images/base)
	docker build -f images/base/Dockerfile -t $(IMAGE) .

dev: ## all-in-one backend (in-memory store) + vite; needs only Docker
	@trap 'kill 0' EXIT; \
	  (cd services && $(GO) run ./cmd/unpilot-dev) & \
	  $(PNPM) dev:web

infra: ## start Postgres + Redis for the full topology
	docker compose -f infra/compose/dev.yml up -d --wait

dev-full: infra ## api, gateway, orchestrator as separate processes on Postgres + Redis
	@set -a; [ -f .env ] && . ./.env; set +a; trap 'kill 0' EXIT; \
	  (cd services && $(GO) run ./cmd/orchestrator) & \
	  (cd services && $(GO) run ./cmd/api) & \
	  (cd services && $(GO) run ./cmd/gateway) & \
	  $(PNPM) dev:web

test: test-go test-ts ## unit tests (Go + TS)

test-go:
	cd packages/protocol/go && $(GO) test ./...
	cd services && $(GO) test ./...
	cd agent && $(GO) test ./...

test-agent-linux: ## agent tests incl. PTY/limits, in a Linux container (for macOS/Windows hosts)
	docker run --rm -v "$(CURDIR):/src" -w /src/agent -e GOWORK=off golang:1.23-bookworm go test -race ./...

test-ts:
	node packages/protocol/scripts/gen.mjs --check
	$(PNPM) test

smoke: ## drive a running stack end to end via API + gateway
	cd services && $(GO) run ./cmd/unpilot-smoke

e2e: ## Playwright against a running stack (make dev in another shell)
	cd apps/web && npx playwright test

egress-test: ## egress proxy rules: AI endpoints refused, registries allowed
	cd services && $(GO) test ./internal/egress/...

bench: ## latency vs README targets (phase 7)
	@echo "phase 7: k6 + harness; for now 'make smoke' prints client-observed run latencies"

lint:
	cd services && $(GO) vet ./...
	cd agent && $(GO) vet ./... && GOOS=linux $(GO) vet ./...
	$(PNPM) lint

prod-up: ## build + (re)start the production stack (first time: sudo infra/scripts/install.sh)
	docker build -f images/base/Dockerfile -t unpilot/sandbox:latest .
	$(PROD) up -d --build --remove-orphans

prod-logs: ## follow production logs
	$(PROD) logs -f --tail 100

prod-down: ## stop the production stack (data volumes are kept)
	$(PROD) down

clean:
	rm -rf bin apps/web/dist apps/web/test-results
