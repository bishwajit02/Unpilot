# Developing Unpilot

## What runs where

```
browser ──► Vite :5173 ──/api──► api :8080 ──► orchestrator ──► docker run unpilot/sandbox:dev
                       └─/gw───► gateway :8081 ──docker exec -i <ctr> unpilot-agent bridge──► agent (in sandbox)
```

- `services/cmd/unpilot-dev` runs **api + gateway + orchestrator in one process**. It uses an in-memory store and router by default, so Docker is its only dependency. The standalone `api`, `gateway` and `orchestrator` binaries are the production topology and need Postgres and Redis (`make dev-full`).
- The agent runs inside every sandbox and listens on `/run/unpilot/agent.sock`. Docker sandboxes are reached via a `docker exec` stdio bridge, so they need no ports and run with `--network none` ([ADR-009](./adr/009-docker-exec-agent-transport.md)).

## Prerequisites

- Docker 25+ (Docker Desktop on Windows/macOS is fine for development)
- Go 1.26+, Node.js 22+, pnpm 9 (`npm i -g pnpm@9` or `corepack enable`)
- For a real isolation boundary on Linux: gVisor (`runsc install`), then `SANDBOX_RUNTIME=gvisor` (the default). Docker Desktop can't run gVisor, so use `SANDBOX_RUNTIME=docker` there. The UI then shows `sandbox: docker` in amber as a reminder that it's not a safe boundary for untrusted code.

## First run

```bash
pnpm install
docker build -f images/base/Dockerfile -t unpilot/sandbox:dev .   # ~2.2 GB; first build ~10 min

# terminal 1 — backend (use SANDBOX_RUNTIME=gvisor on Linux with runsc)
cd services && SANDBOX_RUNTIME=docker go run ./cmd/unpilot-dev

# terminal 2 — frontend
pnpm dev:web
```

Open <http://localhost:5173>, sign in with any name, pick a template and press **Run** (`Ctrl+Enter`).

With `make`: `make image`, then `make dev`.

## Tests

| What | Command | Notes |
|---|---|---|
| Go unit tests | `cd services && go test ./...`, same in `agent/` and `packages/protocol/go/` | Agent PTY/limit tests are Linux-only |
| Agent on Linux from macOS/Windows | `make test-agent-linux` (or the `docker run … golang:1.23-bookworm go test -race ./...` it wraps) | |
| TS unit tests | `pnpm test` | |
| Protocol codegen in sync | `pnpm gen:check` | Run `pnpm gen` after editing `packages/protocol/spec/messages.json` |
| End-to-end smoke (API → gateway → sandbox) | `cd services && go run ./cmd/unpilot-smoke` | Prints client-observed run latencies; fails if an AI endpoint is reachable from the sandbox |
| Browser e2e | `cd apps/web && npx playwright install chromium && npx playwright test` | Needs the stack running |

## Changing the wire protocol

1. Edit `packages/protocol/spec/messages.json`.
2. `pnpm gen` regenerates `ts/src/generated.ts` and `go/messages_gen.go` (gofmt must be on PATH).
3. Update payload types in `go/payloads.go` and `ts/src/payloads.ts` (same msgpack keys).
4. Rebuild the sandbox image if the agent changed.

## Layout of this implementation

| Path | What |
|---|---|
| `packages/protocol` | Frame codec (msgpack `[channel, type, seq, payload]`), message spec + generator, payload types |
| `agent/internal/term` | PTY manager, 256 KB replay ring, leading-edge 16 ms/32 KB coalescing, 1 MB flow-control window |
| `agent/internal/fsvc` | Confined file ops, recursive watcher, ripgrep search, template seeding |
| `agent/internal/runner` | Per-language plans, content-addressed C/C++ binary cache, CPU/wall/memory/output limits, verdicts, batch test runner |
| `agent/internal/session` | Per-connection dispatcher; `agent.auth` handshake |
| `services/internal/gateway` | WebSocket ↔ agent relay; single-use 5-minute tokens; origin check; drops browser-sent `agent.auth` |
| `services/internal/orchestrator` | Acquire/reuse/reap sandboxes; reconcile after restart; HTTP API + client |
| `services/internal/sandbox` | `Runtime` interface, Docker(+gVisor) runtime, agent dialer |
| `services/internal/api` | REST: dev login, workspaces, sessions; CSRF guard |
| `services/internal/store`, `router` | Postgres / Redis implementations and in-memory twins |
| `apps/web` | React + Monaco + xterm.js IDE |
