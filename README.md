<div align="center">

# Unpilot

**A web IDE with zero AI. Just you, your code, and a real terminal.**

Python · JavaScript/TypeScript · C++ · HTML5/CSS · Markdown & friends

`status: pre-alpha (v0.1 core loop working)` · `license: MIT`

</div>

---

## Table of Contents

1. [What is Unpilot?](#what-is-unpilot)
2. [Why no AI?](#why-no-ai)
3. [Features](#features)
4. [Supported Languages & File Types](#supported-languages--file-types)
5. [The AI-Free Guarantee (and its honest limits)](#the-ai-free-guarantee-and-its-honest-limits)
6. [Practice Modes](#practice-modes)
7. [Terminal](#terminal)
8. [Extensions](#extensions)
9. [Performance Targets](#performance-targets)
10. [Tech Stack](#tech-stack)
11. [Repository Layout](#repository-layout)
12. [Getting Started (Local Development)](#getting-started-local-development)
13. [Configuration](#configuration)
14. [Deployment](#deployment)
15. [Roadmap](#roadmap)
16. [Contributing](#contributing)
17. [License](#license)

> The system design lives in **[ARCHITECTURE.md](./ARCHITECTURE.md)**.

---

## What is Unpilot?

Unpilot is a browser-based coding environment for **deliberate practice**. It gives you:

- an editor (Monaco, the editor core used by VS Code),
- a **real Linux terminal** running in an isolated sandbox (bash, `pip`, `npm`, `g++`, `make`, `git`, `tmux`, `apt`),
- fast one-click execution for Python, JavaScript/TypeScript and C++,
- live preview for HTML/CSS and rendered previews for README formats,
- an extension system for themes, snippets, grammars, linters, formatters and language servers,

and it **does not let AI write your code**: no assistant panel, no inline completions from a model, no route from the workspace to any AI API.

The goal is to be a place where every line in your file is one you typed.

## Why no AI?

AI pair programmers are useful at work. For learning, they cut out the part where you have to struggle: recalling syntax, reading error messages, getting the logic wrong and finding out why. Most editors now ship AI by default, and switching it off is a setting you can switch back on in a moment of weakness. Unpilot puts the decision at the infrastructure level, so it is enforced by the network and the extension policy, not by a settings toggle.

## Features

### Editor
- Monaco editor with multi-file tabs, split panes, minimap, multi-cursor, find/replace with regex
- Language intelligence from **deterministic** language servers (no models):
  - Python → `basedpyright` / `pylsp` + `ruff`
  - JavaScript/TypeScript → `typescript-language-server`
  - C++ → `clangd`
  - HTML/CSS/JSON → `vscode-langservers-extracted`
  - Markdown → `marksman`
- Format on save (`ruff format`/`black`, `prettier`, `clang-format`)
- File explorer, quick open (`Ctrl+P`), command palette (`Ctrl+Shift+P`), global search (ripgrep in the sandbox)
- Git integration: status, diff view, stage/commit, branch switch (plus full `git` in the terminal)

### Execution
- **Run button / `Ctrl+Enter`**: runs the current file with sensible defaults per language
- **stdin panel** and **test-case runner**: give inputs and expected outputs, see pass/fail and timing (good for competitive-programming practice)
- **Run configurations** (`.unpilot/run.toml`) for multi-file projects, custom flags and build commands
- Resource and time limits shown for each run (wall time, CPU time, peak memory, exit code)

### Web & Docs
- **Live preview** for HTML/CSS/JS in a sandboxed iframe with hot reload
- **Port forwarding**: start `python -m http.server`, `vite`, `flask`, or `express` in the terminal and open it at a private preview URL
- README previews: GitHub-flavoured Markdown (tables, task lists, footnotes, alerts), Mermaid diagrams, KaTeX math, syntax-highlighted code; reStructuredText, AsciiDoc, Org and plain text

### Workspaces
- Persistent workspaces (files, virtualenvs, `node_modules`, installed tools via `setup.sh`)
- Templates: Python script, Python package, Node CLI, Vite web app, C++ single-file, C++ CMake project, static site
- Import from a Git URL or a `.zip`; export as `.zip`
- Snapshots: save a point-in-time copy of a workspace and restore it later

## Supported Languages & File Types

| Category | Runtime / Tooling (default image) | Package managers | Run behaviour |
|---|---|---|---|
| **Python** | CPython 3.13 (3.12 optional) | `uv`, `pip`, venv per workspace | `python <file>` in the workspace venv |
| **JavaScript** | Node.js 22 LTS | `npm`, `pnpm`, `yarn` (via corepack) | `node <file>` |
| **TypeScript** | Node 22 + `tsx` | same as JS | `tsx <file>` |
| **C++** | GCC 14 and Clang 19, C++20 default, CMake, Ninja, `mold` | `vcpkg`, `conan`, header-only libs | compile (ccache + PCH) → run |
| **C** | GCC / Clang, C17 | — | compile → run |
| **HTML5 / CSS** | Browser | npm (for build tools) | live preview |
| **Markdown** (`.md`, `.markdown`) | markdown-it + Mermaid + KaTeX | — | rendered preview |
| **reStructuredText** (`.rst`) | docutils (in sandbox) | — | rendered preview |
| **AsciiDoc** (`.adoc`) | asciidoctor.js | — | rendered preview |
| **Org** (`.org`), **Plain text** (`.txt`, `README`) | org parser / plain | — | preview |
| **Shell** | bash 5, zsh | `apt` (cached mirror) | `bash <file>` |

Other languages (Go, Rust, Java and so on) can be installed through `apt` or `setup.sh`, but only the languages above get first-class Run, LSP and templates.

## The AI-Free Guarantee (and its honest limits)

Unpilot enforces "no AI" in five layers. Details are in [ARCHITECTURE.md §6](./ARCHITECTURE.md#6-ai-free-enforcement).

| # | Layer | What it does |
|---|---|---|
| 1 | **Product** | No AI features in the codebase. Autocomplete comes only from LSP servers and snippets. |
| 2 | **Network egress** | Sandboxes are **deny-by-default**. Only package registries (PyPI, npm, apt mirror, vcpkg, GitHub for `git clone`) go through an allowlist proxy, and a blocklist of AI endpoints (OpenAI, Anthropic, Google Gemini/Vertex, GitHub Copilot, Mistral, Groq, OpenRouter, Hugging Face, Codeium, Tabnine and others) is applied on top as a second check. `pip install openai` works; `openai.chat.completions.create()` does not. |
| 3 | **Browser CSP** | The IDE page can only connect to its own origin, so neither IDE code nor Unpilot extensions can reach an AI API from the browser. |
| 4 | **Extension policy** | Extensions run in a network-less sandboxed iframe, declare capabilities, and are installed only from a curated registry. Extensions that provide completions must be deterministic (snippet/LSP), and the registry rejects anything AI-backed. |
| 5 | **Edit provenance** | Every change to a document is classified as *typed*, *pasted*, *IDE action* (format, rename, snippet) or *unknown programmatic insert*. Unknown inserts, such as a browser extension injecting code into the editor, are flagged and reverted in strict mode. Large external pastes can be logged, limited or blocked. |

Terminal AI tools (Aider, Claude Code, Gemini CLI, Codex CLI, `gh copilot`) can be installed but cannot reach their APIs. Local models are impractical: model downloads (Hugging Face and similar) are blocked, and sandbox CPU/RAM limits are far below what a usable local LLM needs.

**What Unpilot cannot do:** it cannot stop you opening ChatGPT on your phone or in another browser tab and retyping the answer. No web app can. Unpilot removes AI from *your environment* and makes shortcuts visible (paste log, provenance report). It is a commitment device, not a proctoring system.

## Practice Modes

Set per workspace or per session from the status bar.

| Mode | Autocomplete | Hover docs & diagnostics | Paste from outside | Extras |
|---|---|---|---|---|
| **Normal** | LSP + snippets | On | Allowed, logged | — |
| **Focus** | Off | Diagnostics on Run only | Limited (≤ 200 chars) | Session timer |
| **Interview** | Off | Off | Blocked | Countdown timer, test-case runner, end-of-session report |

The **session report** shows time spent, runs, failed/passed tests, characters typed vs pasted, and any flagged edits. It is stored locally per workspace and can be exported.

## Terminal

The terminal is a real PTY attached to your workspace sandbox, rendered with xterm.js (WebGL renderer).

- bash (default) or zsh, with your `~/.bashrc` persisted in the workspace
- Multiple terminal tabs and split terminals; `tmux` is preinstalled
- Full TTY support: colours, `vim`, `nano`, `htop`, `less`, Ctrl-C/Ctrl-Z, resize
- `sudo apt install …` works (you are root inside your isolated sandbox). Use `.unpilot/setup.sh` to persist system packages across sandbox restarts
- Clickable file paths in compiler errors (`main.cpp:12:5` opens the file at that line)
- Ports opened by your processes are detected and offered as preview URLs

Limits per sandbox (defaults, configurable by the operator): 2 vCPU, 2 GiB RAM, 10 GiB disk, 512 processes, outbound network through the allowlist proxy only.

## Extensions

Unpilot has its own extension API, designed so that extensions can make the editor nicer without letting them write code for you.

**Supported contribution points**

| Type | Example | Runs where |
|---|---|---|
| Color & icon themes | Dracula, Catppuccin | Static (no code) |
| TextMate grammars & language configs | Syntax for a new language | Static |
| Snippets | `for`/`class` templates | Static |
| Keybindings & keymaps | Vim, Emacs (via `monaco-vim` / `monaco-emacs`) | Static + built-in |
| Formatters & linters | `ruff`, `eslint`, `cpplint` | CLI inside the sandbox |
| Language servers | `rust-analyzer`, `gopls` | Binary inside the sandbox |
| Commands & panels | Regex tester, ASCII table, Pomodoro | Sandboxed iframe, **no network** |

**VS Code compatibility:** you can import a `.vsix` file. Its *static* parts (themes, grammars, snippets, language configuration) are installed, and JavaScript code that needs the VS Code extension host is dropped. Full VS Code extension-host compatibility is a possible later addition (see ADR-004 in the architecture doc).

Extension authors start from `packages/extension-sdk`; see [`docs/extensions.md`](./docs/extensions.md).

## Performance Targets

These are the design budgets the system is built and load-tested against. They are targets, not measured results yet.

| Action | Target (p50) | Target (p95) | How |
|---|---|---|---|
| Open workspace (warm pool) | < 1.5 s | < 3 s | pre-booted sandboxes + lazy file hydration |
| Python "hello world" Run | < 150 ms | < 400 ms | sandbox already running; agent `exec`, no container start |
| Node "hello world" Run | < 150 ms | < 400 ms | same |
| C++ single-file compile + run | < 900 ms | < 2 s | PCH for `<bits/stdc++.h>`, `ccache`, `mold`, `-O0 -g` default |
| C++ unchanged re-run | < 100 ms | < 250 ms | content-addressed binary cache |
| Terminal keystroke echo | < 30 ms + network RTT | < 60 ms + RTT | binary WebSocket frames, no JSON on the hot path |
| HTML/CSS preview refresh | < 100 ms | < 250 ms | in-browser, no server round trip |
| `uv pip install requests` (cached) | < 1 s | < 2 s | local PyPI cache proxy |

## Tech Stack

| Layer | Choice |
|---|---|
| Frontend | React 19, TypeScript, Vite, Monaco Editor, xterm.js, Zustand, TanStack Query, Tailwind CSS |
| Editor language features | `monaco-languageclient` ↔ LSP servers in the sandbox |
| Previews | markdown-it, Mermaid, KaTeX, asciidoctor.js, Shiki |
| Control plane | Go 1.26+ services (API, gateway, orchestrator) |
| Sandbox agent | Go static binary inside each sandbox (PTY, files, runs, LSP bridge) |
| Isolation | **Dev:** Docker + gVisor (`runsc`). **Prod:** Firecracker microVMs on KVM hosts |
| Data | PostgreSQL 16, Redis 7 (Valkey compatible), S3-compatible object storage (MinIO in dev) |
| Egress & caches | Envoy/Squid allowlist proxy, devpi (PyPI cache), Verdaccio (npm cache), apt-cacher-ng, vcpkg binary cache |
| Auth | OIDC (GitHub/Google login) + email magic link; session cookies (HttpOnly, SameSite=Strict) |
| Observability | OpenTelemetry, Prometheus, Grafana, Loki |
| Edge | Caddy (automatic TLS, wildcard preview subdomains) |

## Repository Layout

```
unpilot/
├── apps/
│   └── web/                    # React + Monaco + xterm.js frontend
├── services/
│   ├── api/                    # REST API: auth, users, workspaces, extensions, reports
│   ├── gateway/                # WebSocket gateway: terminal, fs, LSP, run streams
│   ├── orchestrator/           # Sandbox lifecycle, warm pools, scheduling
│   └── registry/               # Curated extension registry + review pipeline
├── agent/                      # In-sandbox agent (Go): PTY, fs, exec, LSP bridge
├── images/
│   ├── base/                   # Base sandbox rootfs (Python, Node, GCC/Clang, tools)
│   └── lsp/                    # Language-server layer
├── packages/
│   ├── protocol/               # Shared wire protocol (msgpack schemas, TS + Go codegen)
│   ├── extension-sdk/          # Extension authoring SDK + CLI (`unpilot-ext`)
│   └── ui/                     # Shared UI components
├── infra/
│   ├── compose/                # docker-compose for local dev
│   ├── egress/                 # Proxy allowlist & AI blocklist
│   ├── terraform/              # Cloud/bare-metal provisioning
│   └── ansible/                # KVM host + Firecracker setup
├── docs/                       # ADRs, extension guide, ops runbooks
├── ARCHITECTURE.md
└── README.md
```

## Getting Started (Local Development)

### Prerequisites
- Docker 25+. On Linux, register the **gVisor** runtime (`runsc`) for a real isolation boundary. Docker Desktop (Windows/macOS) works for development with `SANDBOX_RUNTIME=docker`, but that is **not** a safe boundary for untrusted code
- Go 1.26+ (services; the sandbox agent builds with 1.23+), Node.js 22+, pnpm 9+
- ~8 GB free RAM, ~15 GB disk (sandbox image + caches)

### 1. Clone and install
```bash
git clone https://github.com/<you>/unpilot.git
cd unpilot
pnpm install
```

### 2. Build the sandbox image
```bash
make image            # images/base → unpilot/sandbox:dev (~2.2 GB)
```

### 3. Start the services
```bash
make dev              # api + gateway + orchestrator in one process (in-memory store) + vite
                      # Docker Desktop: SANDBOX_RUNTIME=docker make dev
make dev-full         # production topology: separate services on Postgres + Redis (cp .env.example .env first)
```

No `make` (e.g. on Windows)? [docs/development.md](./docs/development.md) has the plain commands.

### 4. Open the app
Go to `http://localhost:5173`, sign in with the dev login, create a workspace from a template, and press **Run**.

### Useful commands
```bash
make test             # Go + TS unit tests
make smoke            # drives a running stack end to end, prints run latencies, fails if an AI endpoint is reachable
make e2e              # Playwright end-to-end tests against a running stack (real sandbox)
make egress-test      # verifies the AI blocklist: every AI endpoint must be unreachable
make bench            # run-latency benchmarks against the performance targets (phase 7)
make lint             # go vet + tsc
```

`make egress-test` runs in CI on every commit. A build fails if any blocked AI endpoint becomes reachable from a sandbox.

## Configuration

All configuration is via environment variables (see `.env.example`). Key settings:

| Variable | Default | Description |
|---|---|---|
| `UNPILOT_PUBLIC_URL` | `http://localhost:5173` | Public URL of the web app |
| `UNPILOT_PREVIEW_DOMAIN` | `preview.localhost` | Wildcard domain for port previews (separate origin) |
| `DATABASE_URL` | `postgres://unpilot:unpilot@localhost:5432/unpilot` | PostgreSQL DSN |
| `REDIS_URL` | `redis://localhost:6379` | Redis/Valkey |
| `S3_ENDPOINT` / `S3_BUCKET` | MinIO / `unpilot-workspaces` | Workspace snapshot storage |
| `SANDBOX_RUNTIME` | `gvisor` | `gvisor` or `firecracker` |
| `SANDBOX_CPU` / `SANDBOX_MEM_MB` / `SANDBOX_DISK_GB` | `2` / `2048` / `10` | Per-sandbox limits |
| `SANDBOX_IDLE_TIMEOUT` | `20m` | Idle sandboxes are snapshotted and stopped |
| `WARM_POOL_SIZE` | `2` | Pre-booted sandboxes per node |
| `RUN_TIMEOUT_DEFAULT` | `10s` | Default wall-time limit for the Run button |
| `EGRESS_ALLOWLIST` | `infra/egress/allowlist.txt` | Domains sandboxes may reach |
| `EGRESS_AI_BLOCKLIST` | `infra/egress/ai-blocklist.txt` | Always-blocked AI endpoints (checked after the allowlist) |
| `PASTE_POLICY` | `log` | `allow`, `log`, `limit`, `block` (practice modes can override) |
| `GITHUB_CLIENT_ID` / `GITHUB_CLIENT_SECRET` | — | GitHub OAuth app; callback `<public URL>/api/auth/github/callback` |
| `GOOGLE_CLIENT_ID` / `GOOGLE_CLIENT_SECRET` | — | Google OAuth client; callback `<public URL>/api/auth/google/callback` |
| `UNPILOT_ALLOWED_USERS` | empty (anyone) | Invite list: emails, `@domain.com`, `github:<login>` |
| `MAX_WORKSPACES_PER_USER` / `SESSIONS_PER_HOUR` | `10` / `60` | Per-user API limits |
| `MAX_SANDBOXES` / `MAX_SANDBOXES_PER_USER` | `0` (unlimited) / `1` | Running sandboxes per node / per user; idle ones are stopped to make room |
| `SANDBOX_NETWORK` / `SANDBOX_PROXY_URL` | `none` / — | Sandbox network and the egress proxy that is its only exit |

## Deployment

You can deploy in two stages:

1. **Single server (you and the people you invite):** one Linux VM with Docker + gVisor. `sudo bash infra/scripts/install.sh` installs everything and starts `infra/compose/prod.yml`: Caddy (TLS), api, gateway, orchestrator, egress proxy, Postgres, Valkey, nightly backups. Sign-in is GitHub/Google OAuth with an invite list. **[docs/deploy.md](./docs/deploy.md) walks through doing this for free** (Oracle Cloud Always Free + DuckDNS + GitHub OAuth).
2. **Multi-node (public):** control plane (api, gateway, orchestrator, Postgres, Redis) on small VMs, plus one or more **bare-metal KVM hosts** running Firecracker microVMs (most cloud VMs do not expose nested virtualisation; use dedicated servers or `.metal` instances).

See [ARCHITECTURE.md §11](./ARCHITECTURE.md#11-deployment-topology) and `docs/ops/`.

## Roadmap

- [ ] **v0.1 — Core loop:** editor, file tree, workspace persistence, terminal, Run for Python/JS/C++, Docker+gVisor sandboxes, egress allowlist + AI blocklist. *Done. The egress proxy (`services/cmd/egress`) is used in production; local dev still defaults to `SANDBOX_NETWORK=none`.*
- [ ] **v0.2 — Intelligence & previews:** LSP for all core languages, formatters, HTML live preview, Markdown/RST/AsciiDoc preview, port forwarding
- [ ] **v0.3 — Practice:** practice modes, test-case runner, edit provenance, paste policy, session reports
- [ ] **v0.4 — Extensions:** extension SDK, curated registry, `.vsix` static import, Vim/Emacs keymaps
- [ ] **v0.5 — Speed:** warm pools, C++ PCH + binary cache, package cache proxies, latency benchmarks in CI
- [ ] **v1.0 — Deploy:** *single-server deploy done* (GitHub/Google OAuth + invite list, per-user limits, prod compose, backups, [free hosting guide](./docs/deploy.md)); still to come: Firecracker runtime, multi-node scheduling, snapshots, disk quotas, monitoring
- [ ] Later: practice problem sets, offline mode (Pyodide + in-browser JS), collaborative read-only sharing of finished work

## Contributing

1. Read `docs/adr/` before changing anything in the sandbox or egress layers.
2. Any PR that adds an outbound network path (browser or sandbox) must update `infra/egress/` and pass `make egress-test`.
3. **PRs that add AI features will be closed.** That's the point of the project.
4. Conventional commits (`feat:`, `fix:`, `docs:`), one logical change per PR, tests required for services and the agent.

## License

MIT © Bishwajit Karmakar. Third-party components keep their own licenses (Monaco, xterm.js: MIT; gVisor, Firecracker: Apache-2.0).