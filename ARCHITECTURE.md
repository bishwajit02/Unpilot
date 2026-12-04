# Unpilot — System Architecture

> Version 0.1 (design) · Companion to [README.md](./README.md)

## Contents

1. [Goals & Non-Goals](#1-goals--non-goals)
2. [Architecture at a Glance](#2-architecture-at-a-glance)
3. [Components](#3-components)
4. [Sandbox Design](#4-sandbox-design)
5. [Execution Pipeline (Fast Runs)](#5-execution-pipeline-fast-runs)
6. [AI-Free Enforcement](#6-ai-free-enforcement)
7. [Terminal Subsystem](#7-terminal-subsystem)
8. [Extension System](#8-extension-system)
9. [Wire Protocol](#9-wire-protocol)
10. [Data Model & Storage](#10-data-model--storage)
11. [Deployment Topology](#11-deployment-topology)
12. [Security & Threat Model](#12-security--threat-model)
13. [Observability](#13-observability)
14. [Testing Strategy](#14-testing-strategy)
15. [Architecture Decision Records](#15-architecture-decision-records)
16. [Build Plan](#16-build-plan)

---

## 1. Goals & Non-Goals

### Goals
| ID | Goal | Measured by |
|---|---|---|
| G1 | No AI assistance can reach the user's code through the product, its extensions, or the sandbox network | `make egress-test`, CSP tests, extension review |
| G2 | A real terminal that behaves like a local Linux shell | PTY parity tests (vim, htop, tmux, job control) |
| G3 | First-class Python, JS/TS, C++, HTML/CSS, README formats, including packages | Templates and package installs pass in CI |
| G4 | Run latency low enough to feel local | p50 targets in README §Performance |
| G5 | Useful extension support without opening an AI back door | Contribution points list; no-network extension runtime |
| G6 | Runs on one server for personal use, scales out later without a rewrite | Same services in compose and multi-node |

### Non-Goals
- **Proctoring.** The system cannot see the user's other devices or tabs (see §6.7).
- Real-time multi-user co-editing (possibly later, not v1).
- Full VS Code extension-host compatibility in v1 (ADR-004).
- GPU workloads.

---

## 2. Architecture at a Glance

### 2.1 System context

```mermaid
flowchart LR
    U[Developer<br/>browser] -->|HTTPS / WSS| EDGE[Caddy edge<br/>TLS, routing]
    EDGE --> WEB[Static web app<br/>React + Monaco + xterm.js]
    EDGE --> API[API service]
    EDGE --> GW[Gateway<br/>WebSocket]
    EDGE --> PRV[Preview proxy<br/>*.preview domain]

    API --> PG[(PostgreSQL)]
    API --> RD[(Redis)]
    API --> ORCH[Orchestrator]
    GW --> RD
    GW -->|vsock / unix socket| AG
    PRV --> AG

    ORCH --> NODE

    subgraph NODE[Sandbox host node]
        direction TB
        POOL[Warm pool]
        subgraph SB[Workspace sandbox  gVisor or Firecracker]
            AG[unpilot-agent]
            SH[bash / PTY]
            LSP[Language servers]
            USER[User processes]
        end
    end

    SB -->|only egress path| EGR[Egress proxy<br/>allowlist + AI blocklist]
    EGR --> CACHE[Package caches<br/>devpi · Verdaccio · apt · vcpkg]
    CACHE --> NET[(Public registries)]
    API --> S3[(Object storage<br/>workspace snapshots)]
    AG --> S3
    REG[Extension registry] --> S3
    API --> REG
```

### 2.2 Design principles
1. **Enforce at the lowest layer you control.** "No AI" is a network and runtime property, not a UI setting.
2. **Keep the sandbox warm; never start a container on the Run hot path.** Runs are `exec` calls into a sandbox that is already running.
3. **One connection per workspace session.** A single multiplexed WebSocket carries terminal, files, LSP and run streams.
4. **Stateless control plane, stateful sandboxes.** API, gateway and orchestrator can restart freely; workspace state lives in the sandbox disk and its snapshots.
5. **Same topology in dev and prod.** The only difference is the isolation runtime (gVisor vs Firecracker), behind one interface.

---

## 3. Components

### 3.1 Web app (`apps/web`)
| Module | Responsibility |
|---|---|
| `editor/` | Monaco instances, models per file, tab/split layout, keymaps (default, Vim, Emacs) |
| `lsp/` | `monaco-languageclient` per language; JSON-RPC carried over the session socket |
| `terminal/` | xterm.js (+ WebGL, fit, search, web-links, unicode11 addons), tab and split manager |
| `run/` | Run button, stdin panel, test-case runner, run history |
| `preview/` | HTML live preview iframe; Markdown/RST/AsciiDoc/Org renderers |
| `provenance/` | Edit classifier, paste policy, flagged-edit reverts, session report (§6.5) |
| `extensions/` | Extension host (sandboxed iframes), contribution loader, settings UI |
| `session/` | Session socket client, channel multiplexer, reconnect + resume |
| `fs/` | Virtual file tree mirrored from the agent; OPFS cache for instant reopen |

State: Zustand for UI state, TanStack Query for REST data. The file tree and open buffers are kept in an in-memory store, synced with the agent via `fs.*` messages.

### 3.2 API service (`services/api`, Go)
REST/JSON for everything that is not a live stream:
- `POST /auth/*`: OIDC callback, magic link, logout
- `GET/POST/PATCH/DELETE /workspaces`: CRUD, templates, import (Git URL/zip), export
- `POST /workspaces/:id/sessions`: asks the orchestrator for a sandbox and returns `{session_id, gateway_url, token}`
- `GET/POST /workspaces/:id/snapshots`
- `GET /extensions`, `POST /me/extensions`: registry browse and install
- `GET /practice/reports`: session reports
- `GET /admin/*`: quotas, users, node health (operator only)

### 3.3 Gateway (`services/gateway`, Go)
- Terminates the session WebSocket, validates the short-lived session token (JWT, 5 min, bound to workspace + sandbox)
- Looks up `sandbox_id → node` in Redis and opens a stream to that node's agent (vsock via the node daemon for Firecracker, unix socket for gVisor)
- Pure byte relay for terminal channels; light inspection for control channels (rate limits, quotas)
- Supports **resume**: on reconnect within 60 s, the client sends `last_seq` per channel and the agent replays buffered output from its ring buffer

### 3.4 Orchestrator (`services/orchestrator`, Go)
- Keeps a **warm pool** per node (`WARM_POOL_SIZE`), replenished in the background
- `Acquire(workspace)`: takes a warm sandbox, binds the workspace (§4.3), returns its address
- Idle detection (no session + no foreground process for `SANDBOX_IDLE_TIMEOUT`) → snapshot → stop
- Node registry and placement: picks the node with the most free memory that has the workspace's last snapshot cached (locality first)
- Exposes a `Runtime` interface with two implementations:

```go
type Runtime interface {
    Boot(ctx context.Context, spec SandboxSpec) (SandboxHandle, error)
    Attach(ctx context.Context, h SandboxHandle, ws WorkspaceVolume) error
    Snapshot(ctx context.Context, h SandboxHandle) (SnapshotRef, error)
    Stop(ctx context.Context, h SandboxHandle) error
    Dial(ctx context.Context, h SandboxHandle) (net.Conn, error) // to the agent
}
// impls: runtime/gvisor (Docker + runsc), runtime/firecracker (firecracker-go-sdk)
```

### 3.5 Sandbox agent (`agent/`, Go, static binary, PID 1's child)
Runs inside every sandbox and is the only thing the gateway talks to.
| Subsystem | Detail |
|---|---|
| PTY manager | `creack/pty`; one PTY per terminal tab; 256 KB ring buffer per PTY for resume |
| FS service | read/write/rename/delete, `fsnotify` watch → push events, ripgrep-backed search |
| Exec service | Run requests with cgroup-scoped limits, stdin feed, streamed stdout/stderr, timing + memory stats |
| LSP bridge | Spawns language servers on demand, pipes stdio JSON-RPC to a session channel; one server per language per workspace |
| Port watcher | Polls `/proc/net/tcp{,6}` for LISTEN sockets and reports new ports to the gateway for preview routing |
| Hydrator | Restores the workspace from a snapshot on bind; incremental sync back to storage (§4.3) |

### 3.6 Extension registry (`services/registry`)
Stores extension packages (`.upx` = zip + manifest + signature), metadata, review status. Review pipeline: §8.4.

### 3.7 Egress proxy & caches (`infra/egress`)
- Envoy (or Squid for the single-server version) as an **explicit HTTP(S) CONNECT proxy**; SNI/host-based allow decisions, no TLS interception
- Sandboxes have no default route; the only reachable address is the proxy (§6.2)
- Caches behind it: devpi (PyPI), Verdaccio (npm), apt-cacher-ng (Debian), vcpkg binary cache (HTTP), plus a Git smart-HTTP pass-through for `github.com`, `gitlab.com` and `codeberg.org` (clone/pull only)

---

## 4. Sandbox Design

### 4.1 Isolation runtimes
| | Dev / single server | Production |
|---|---|---|
| Runtime | Docker + **gVisor** (`runsc`) | **Firecracker** microVM |
| Boundary | User-space kernel intercepting syscalls | Hardware virtualization (KVM) |
| Boot | ~300–800 ms container start | ~125 ms VM boot, or restore from snapshot |
| Host needs | Any Linux | Bare metal / `.metal` with `/dev/kvm` |
| Why | Easy, works on a cheap VPS | Strongest isolation for untrusted public users |

Both run the same rootfs image built from `images/base`.

### 4.2 Base image contents (`images/base`)
- Debian 12 slim, non-root `coder` user with passwordless `sudo` (root *inside* the sandbox only)
- Python 3.13 (+3.12), `uv`, `pip`, `pipx`, `ruff`, `black`, `pytest`, docutils
- Node 22 LTS, corepack (pnpm/yarn), `tsx`, `typescript`, `prettier`, `eslint`
- GCC 14, Clang 19, `clangd`, `clang-format`, CMake, Ninja, `mold`, `ccache`, `gdb`, `valgrind`, vcpkg (bootstrap), PCH for `<bits/stdc++.h>` pre-built for the default flag sets
- git, bash, zsh, tmux, vim, nano, less, htop, ripgrep, fd, jq, curl, wget, make, unzip
- Language servers: basedpyright, typescript-language-server, vscode-langservers-extracted, marksman
- `unpilot-agent` at `/usr/local/bin`, started by a minimal init (`tini`)

Package managers are preconfigured to use the caches through the proxy (`PIP_INDEX_URL`, `npm config set registry`, `/etc/apt/sources.list`, `VCPKG_BINARY_SOURCES`).

### 4.3 Workspace binding & persistence

```mermaid
stateDiagram-v2
    [*] --> Warm: Boot (background)
    Warm --> Binding: Acquire(workspace)
    Binding --> Active: Hydrate files + run setup.sh layer
    Active --> Active: session open / runs / terminal
    Active --> Idle: no session & no fg process
    Idle --> Active: session reopens (< timeout)
    Idle --> Snapshotting: idle timeout
    Snapshotting --> Stopped: snapshot stored
    Stopped --> Binding: next open (new warm sandbox)
    Stopped --> [*]
```

- **Workspace disk** = a per-workspace ext4 image (Firecracker: attached at bind time via a drive slot reserved at boot and updated before the guest mounts it; gVisor: bind-mounted at container create in dev mode, so dev skips the warm pool for binding).
- **Snapshots**: the workspace image is snapshotted to object storage as zstd-compressed, content-defined chunks (dedup across snapshots). Only changed chunks upload.
- **Large dependency dirs** (`.venv`, `node_modules`, `build/`, `vcpkg_installed/`) are stored in the same image, so reopening a workspace on the same node restores them instantly. Cross-node moves fall back to lockfile rebuilds (`uv sync`, `pnpm install --offline`) from the local caches.
- **System packages**: `.unpilot/setup.sh` (apt installs and so on) runs once; the resulting overlay layer is cached by `sha256(setup.sh)` per node and reused on every boot.

### 4.4 Resource limits
cgroup v2 per sandbox and, nested, per Run:
| Limit | Sandbox | Single Run (default) |
|---|---|---|
| CPU | 2 vCPU | inherited, CPU time limit 10 s |
| Memory | 2 GiB | 512 MiB (OOM kill → reported as `MLE`) |
| PIDs | 512 | 128 |
| Disk | 10 GiB quota | — |
| Wall time | — | 10 s (configurable up to 120 s) |
| Output | — | 4 MiB stdout+stderr, then truncated |

Long-running processes (servers, watchers) belong in the terminal, which has no wall-time limit.

---

## 5. Execution Pipeline (Fast Runs)

### 5.1 Run request flow

```mermaid
sequenceDiagram
    participant B as Browser
    participant G as Gateway
    participant A as Agent (in sandbox)
    participant C as Cache (ccache/bin cache)

    B->>B: flush dirty buffers (fs.write batched)
    B->>G: run.start {file, lang, stdin, limits}
    G->>A: relay
    A->>A: resolve run config (.unpilot/run.toml or defaults)
    alt C++
        A->>C: lookup sha256(src + headers + flags)
        alt hit
            C-->>A: cached binary
        else miss
            A->>A: g++ -include-pch + ccache + mold
            A->>C: store binary
        end
    end
    A->>A: spawn in run cgroup (limits)
    loop streaming
        A-->>G: run.stdout / run.stderr chunks
        G-->>B: relay
    end
    A-->>B: run.exit {code, signal, wall_ms, cpu_ms, max_rss_kb, verdict}
```

### 5.2 Per-language defaults
| Language | Command | Notes |
|---|---|---|
| Python | `.venv/bin/python -X frozen_modules=on <file>` | venv auto-created on first run with `uv venv` |
| JavaScript | `node <file>` | ESM vs CJS from `package.json` |
| TypeScript | `tsx <file>` | `tsc --noEmit` available as a "Type-check" action |
| C++ | `g++ -std=c++20 -O0 -g -Wall -Wextra -fuse-ld=mold` + PCH → `./a.out` | "Release" profile uses `-O2`; Clang selectable |
| C | `gcc -std=c17 -O0 -g -Wall` | — |
| HTML/CSS | no server run; browser preview | — |

### 5.3 Where the latency goes (and how each part is removed)
| Cost | Typical naïve cost | Mitigation |
|---|---|---|
| Container/VM start | 0.5–2 s | Warm pool; sandbox lives for the whole session |
| File upload before run | 50–300 ms | Edits are streamed continuously; Run only flushes the dirty tail |
| Interpreter startup | 20–60 ms | Unavoidable; kept small with frozen modules and no wrapper scripts |
| C++ headers parse | 0.5–1.5 s for `bits/stdc++.h` | Precompiled header matching flags |
| C++ link | 100–400 ms | `mold` linker |
| C++ unchanged re-run | full rebuild | Content-addressed binary cache + `ccache` |
| Package install | network-bound | Local registry caches on the node |
| Output delivery | JSON-encoding overhead | msgpack binary frames, 16 ms coalescing window |

### 5.4 Test-case runner
`run.batch` sends N `{stdin, expected}` pairs; the agent runs the (cached) binary or script N times in the same cgroup and returns verdicts (`AC`, `WA`, `TLE`, `MLE`, `RE`) with a diff for `WA`. The comparison ignores trailing whitespace by default.

---

## 6. AI-Free Enforcement

### 6.1 Layered model

```mermaid
flowchart TB
    subgraph L1[Layer 1: Product]
        P1[No AI code paths<br/>Completion = LSP + snippets only]
    end
    subgraph L2[Layer 2: Sandbox network]
        P2[No default route] --> P3[Allowlist proxy] --> P4[AI blocklist re-check]
    end
    subgraph L3[Layer 3: Browser]
        P5[CSP connect-src self + gateway]
    end
    subgraph L4[Layer 4: Extensions]
        P6[Curated registry] --> P7[iframe sandbox, CSP default-src none] --> P8[Capability RPC]
    end
    subgraph L5[Layer 5: Edit provenance]
        P9[Classify every edit] --> P10[Flag / revert unknown inserts] --> P11[Paste policy + report]
    end
```

### 6.2 Sandbox network (Layer 2)
- Each sandbox gets its own network namespace with **no default route**. A single veth (gVisor) or tap device (Firecracker) reaches only the node-local proxy and DNS resolver. iptables/nftables on the host drop everything else, including other sandboxes and the host's metadata endpoint (`169.254.169.254`).
- **DNS**: a node-local resolver (CoreDNS) answers only for allowlisted names and returns `NXDOMAIN` for everything else. This also stops DNS tunnelling.
- **Proxy**: `HTTPS_PROXY`/`HTTP_PROXY` are set system-wide. CONNECT is allowed only if the host matches `allowlist.txt` **and** does not match `ai-blocklist.txt`. Direct IP connects are refused.
- **Default allowlist** (operator-editable):
  ```
  # Python
  pypi.org  files.pythonhosted.org
  # Node
  registry.npmjs.org
  # Debian
  deb.debian.org  security.debian.org
  # C++
  github.com  codeload.github.com  objects.githubusercontent.com   # vcpkg ports, git clone
  # Git hosts (clone/pull only)
  gitlab.com  codeberg.org  bitbucket.org
  ```
  In practice most of these are served by the node caches, and the proxy only lets the caches out.
- **AI blocklist** (checked even if a name is later allowlisted by mistake; kept in `infra/egress/ai-blocklist.txt`):
  ```
  *.openai.com  chatgpt.com  *.oaiusercontent.com
  *.anthropic.com  claude.ai
  generativelanguage.googleapis.com  aiplatform.googleapis.com  gemini.google.com
  *.githubcopilot.com  copilot-proxy.githubusercontent.com  api.individual.githubcopilot.com
  api.mistral.ai  api.cohere.ai  api.cohere.com  api.groq.com  api.together.xyz
  openrouter.ai  api.deepseek.com  api.x.ai  api.perplexity.ai  api.fireworks.ai
  huggingface.co  *.hf.co  cdn-lfs.huggingface.co
  *.codeium.com  *.windsurf.com  *.tabnine.com  *.supermaven.com  *.sourcegraph.com
  *.cursor.sh  *.cursor.com  replicate.com  *.replicate.delivery  ollama.com
  ```
- **GitHub subtlety**: `github.com` is allowed for `git clone`, but `api.github.com` is not, which also blocks `gh copilot`. Raw file hosts that could serve model weights (`objects.githubusercontent.com`) get a per-response size cap (200 MB) at the proxy.
- **Local models**: blocked model hosts, plus 2 GiB RAM and no GPU, make running a useful local LLM impractical. Heuristic alert if a process maps a file > 1 GiB with a GGUF/safetensors header.

### 6.3 Browser CSP (Layer 3)
The IDE origin serves:
```
Content-Security-Policy:
  default-src 'self';
  script-src 'self' 'wasm-unsafe-eval';
  connect-src 'self' wss://gw.<domain>;
  frame-src https://*.preview.<domain> https://ext.<usercontent-domain>;
  img-src 'self' data: blob:;
  style-src 'self' 'unsafe-inline';
  worker-src 'self' blob:;
  object-src 'none'; base-uri 'none'; frame-ancestors 'none'
```
- **Previews** (HTML/CSS live preview, port forwarding) live on a separate wildcard origin (`<id>.preview.<domain>`) so user code can never read IDE cookies or the session socket. The preview origin has the same AI blocklist enforced by a `connect-src` that excludes AI domains, plus the edge refuses to proxy them.
- **Practical effect**: no script running in the IDE page, including any bug or third-party dependency, can call an AI API.

### 6.4 Browser-extension injection
Browser extensions (for example AI autocompletion extensions that work on any web page) run content scripts that CSP does not block. Unpilot handles this in Layer 5 rather than trying to block extensions outright:
- **Detection**: a `MutationObserver` on the editor container flags DOM nodes that Unpilot did not create; known extension signatures (custom elements, injected style tags, `chrome-extension://` resources) are detected and shown as a banner: "A browser extension is modifying the editor."
- **Neutralisation**: any change to a Monaco model that is not matched to a trusted source (§6.5) is reverted in Focus/Interview modes.
- Recommended setup in the docs: use a dedicated browser profile without extensions for practice.

### 6.5 Edit provenance (Layer 5)
Every `onDidChangeModelContent` event is matched with the input event that caused it:
| Source | Detected from | Treatment |
|---|---|---|
| `typed` | `beforeinput` / keydown with matching inserted text (incl. IME composition) | trusted |
| `ide_action` | change issued by Unpilot code: snippet, LSP rename/format/code-action, undo/redo, find-replace | trusted |
| `paste_internal` | paste whose text hash matches the IDE's internal clipboard ring (copied from inside the workspace) | trusted |
| `paste_external` | paste not in the internal ring | per `PASTE_POLICY`: allow / log / limit / block |
| `drop` | drag-and-drop text | same as `paste_external` |
| `unknown` | model change with no matching input event within the same task | flagged; reverted in Focus/Interview |
| `file_change` | agent `fs.changed` from terminal tools (`git checkout`, `sed`, code generators) | logged as "changed outside editor" with a diff |

Events are aggregated client-side into per-session counters (chars typed, chars pasted, flagged count) and stored with the practice report. Raw keystrokes are never stored or sent.

### 6.6 Extension policy (Layer 4)
See §8.3–8.4. Summary: no extension can reach the network, and the registry rejects anything whose purpose is generating code.

### 6.7 What is explicitly out of scope
The user can always use AI on another device and retype the result. Unpilot doesn't try to detect this (no webcam, no screen recording, no tab-focus surveillance). The design goal is "no AI *in the environment*, and shortcuts are visible to the user", which is what matters for honest self-practice.

---

## 7. Terminal Subsystem

```mermaid
sequenceDiagram
    participant X as xterm.js
    participant G as Gateway
    participant A as Agent
    participant P as PTY (bash)

    X->>G: term.open {cols, rows, shell}
    G->>A: relay
    A->>P: forkpty + exec bash -l
    A-->>X: term.opened {term_id}
    X->>G: term.in (raw bytes)
    G->>A: relay (no parsing)
    A->>P: write
    P-->>A: output bytes
    A-->>G: term.out {seq, bytes} (16 ms / 32 KB coalescing)
    G-->>X: relay
    X->>G: term.resize {cols, rows}
    A->>P: TIOCSWINSZ
    Note over X,A: On reconnect: term.resume {term_id, last_seq} → agent replays ring buffer
```

- Terminals survive browser reloads and short disconnects: PTYs are owned by the agent, not by the socket.
- Flow control: the agent pauses reading the PTY when the per-channel unacknowledged buffer exceeds 1 MB (xterm.js write-callback acks), so `yes` or `cat bigfile` cannot freeze the tab.
- Link detection: `file:line:col` patterns become clickable and open the file in Monaco; `http://localhost:PORT` links open the preview URL.
- Shell integration (OSC 133 sequences in the default `.bashrc`) marks command boundaries for "jump to previous command" and exit-code badges.

---

## 8. Extension System

### 8.1 Package format
`.upx` = zip with:
```
unpilot-extension.json     # manifest
static/                    # themes, grammars, snippets, icons
ui/                        # optional: panel/command code (HTML+JS), runs in sandboxed iframe
sandbox/                   # optional: install script for CLI tools / language servers
SIGNATURE                  # registry signature (ed25519)
```

### 8.2 Manifest
```json
{
  "id": "acme.regex-tester",
  "version": "1.2.0",
  "engines": { "unpilot": "^0.4.0" },
  "contributes": {
    "themes":     [{ "id": "acme-dark", "path": "static/dark.json", "uiTheme": "dark" }],
    "snippets":   [{ "language": "python", "path": "static/py.json" }],
    "grammars":   [{ "language": "toml", "scopeName": "source.toml", "path": "static/toml.tmLanguage.json" }],
    "commands":   [{ "id": "regex.open", "title": "Regex Tester: Open" }],
    "panels":     [{ "id": "regex.panel", "title": "Regex", "entry": "ui/index.html" }],
    "formatters": [{ "language": "toml", "command": ["taplo", "fmt", "-"] }],
    "languageServers": [{ "language": "rust", "command": ["rust-analyzer"] }]
  },
  "capabilities": ["editor.readSelection", "editor.insertSnippet"],
  "sandboxInstall": "sandbox/install.sh"
}
```

### 8.3 Runtime isolation
- **Static contributions** (themes, grammars, snippets, keymaps) are data only, loaded into Monaco by Unpilot.
- **UI code** runs in an `<iframe sandbox="allow-scripts">` served from a separate origin (`ext.<usercontent-domain>`) with `Content-Security-Policy: default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'`. It has **no network** (`connect-src` defaults to `'none'`), no cookies, no access to the IDE DOM.
- It talks to the IDE through a `postMessage` RPC. Each call is checked against declared `capabilities`:

| Capability | Allows |
|---|---|
| `editor.readSelection` / `editor.readDocument` | Read text |
| `editor.insertSnippet` | Insert text, **only in response to a user gesture in the panel**, tagged `ide_action:extension:<id>`, capped at 2 KB per gesture |
| `workspace.readFile` | Read files via agent |
| `terminal.sendText` | Type into a terminal (user-visible, needs confirmation once) |
| `ui.statusBar`, `ui.notify` | UI elements |

- **Sandbox contributions** (formatters, linters, language servers) are installed into the workspace by `sandboxInstall` and run inside the sandbox, so they're subject to the same egress policy as user code.

### 8.4 Registry review pipeline
1. **Automated checks**: manifest schema; size limits; static scan of `ui/` and `sandbox/` for AI SDK imports and endpoint strings (matched against `ai-blocklist.txt`), `fetch`/`XMLHttpRequest`/`WebSocket` usage (pointless without network, but flagged), and `completionItemProvider`-style insertion patterns.
2. **Behavioural check**: install in a throwaway sandbox, run its commands, record attempted network connections (all must be zero or registry-only).
3. **Manual approval** by the operator (it's a curated registry).
4. **Signing**: approved packages are signed; the client refuses unsigned packages, except local dev installs that are clearly marked "unverified" and disabled in Interview mode.

### 8.5 `.vsix` import
The importer reads `package.json` `contributes` from a VS Code extension and converts `themes`, `iconThemes`, `grammars`, `snippets`, `languages` and `keybindings` into an Unpilot manifest. `main`/`browser` JavaScript is dropped. The user sees what was kept and what was skipped.

---

## 9. Wire Protocol

### 9.1 Session socket
- One `wss://gw.<domain>/session?token=…` per open workspace tab
- Frames are **msgpack** arrays: `[channel:u16, type:u8, seq:u32, payload]`
- Channel 0 = control; each terminal, LSP server, run and fs watch gets its own channel id
- Heartbeat every 15 s; reconnect with exponential backoff (250 ms → 8 s); `resume` replays per-channel buffers by `seq`

### 9.2 Message types (excerpt)
| Channel kind | Client → agent | Agent → client |
|---|---|---|
| control | `hello`, `ping`, `resume` | `welcome {sandbox, limits}`, `pong`, `port.opened {port}` |
| fs | `fs.list`, `fs.read`, `fs.write {path, patch?}`, `fs.rename`, `fs.delete`, `fs.search` | `fs.changed {path, kind}`, results |
| term | `term.open`, `term.in`, `term.resize`, `term.close` | `term.opened`, `term.out`, `term.exit` |
| lsp | `lsp.start {lang}`, `lsp.msg` (raw JSON-RPC bytes) | `lsp.msg` |
| run | `run.start`, `run.stdin`, `run.kill`, `run.batch` | `run.stdout`, `run.stderr`, `run.exit`, `run.verdicts` |

Schemas live in `packages/protocol` with code generation for TypeScript and Go, so both ends stay in sync.

### 9.3 Writes
`fs.write` sends either full content (small files) or a list of Monaco edits as a patch against a known version (large files). The agent rejects patches against a stale version, and the client resends full content.

---

## 10. Data Model & Storage

### 10.1 PostgreSQL (control-plane data only; file contents are never stored here)
```sql
users(id uuid pk, email citext unique, display_name, auth_provider, created_at)
workspaces(id uuid pk, owner_id fk, name, template, language_hint,
           practice_mode text check (practice_mode in ('normal','focus','interview')),
           paste_policy, disk_quota_gb, last_snapshot_id, last_node_id, created_at, updated_at)
snapshots(id uuid pk, workspace_id fk, manifest_key, size_bytes, reason, created_at)
sandboxes(id uuid pk, workspace_id fk null, node_id, runtime, state, booted_at, bound_at, stopped_at)
sessions(id uuid pk, workspace_id fk, sandbox_id fk, user_id fk, started_at, ended_at, client_info jsonb)
runs(id bigserial pk, session_id fk, lang, entry, verdict, wall_ms, cpu_ms, max_rss_kb, exit_code, created_at)
practice_reports(id uuid pk, session_id fk, mode, duration_s, chars_typed, chars_pasted_ext,
                 flagged_edits, runs_total, tests_passed, tests_failed, created_at)
extensions(id text pk, publisher, latest_version, status, created_at)
extension_versions(extension_id fk, version, package_key, sha256, signature, review jsonb, published_at)
user_extensions(user_id fk, extension_id fk, version, enabled, settings jsonb)
nodes(id text pk, runtime, cpu_total, mem_total_mb, state, last_heartbeat)
```

### 10.2 Redis
- `sandbox:<id> → {node, addr, workspace}` (gateway routing)
- `pool:<node>`: list of warm sandbox ids
- `session:<id>`: presence, resume tokens
- Rate-limit buckets per user (runs/min, sessions, package installs)

### 10.3 Object storage
```
workspaces/<workspace_id>/chunks/<sha256>          # content-defined chunks, zstd
workspaces/<workspace_id>/snapshots/<snapshot_id>.manifest
layers/setup/<sha256(setup.sh)>.tar.zst            # cached setup layers
extensions/<id>/<version>.upx
```

---

## 11. Deployment Topology

### 11.1 Stage 1: single server (personal practice)
```mermaid
flowchart LR
    I[Internet] --> C[Caddy :443]
    subgraph VPS[One Linux VPS  e.g. 4 vCPU / 8 GB]
        C --> W[web static]
        C --> API
        C --> GW
        API & GW --> ORCH
        ORCH --> D[Docker + gVisor sandboxes]
        D --> E[egress proxy]
        API --> PG[(Postgres)] & R[(Redis)] & M[(MinIO)]
    end
```
- `infra/compose/prod.yml` (installed by `infra/scripts/install.sh`; guide in `docs/deploy.md`), daily `pg_dump` into `backups/`
- Sandboxes join the internal `unpilot-egress` network (bridge `unpilot-sbx`); the Go egress proxy (`services/cmd/egress`) at 172.30.0.2 is its only exit, and host rules (`infra/scripts/sandbox-firewall.sh`) drop sandbox-to-sandbox and sandbox-to-host traffic
- Single hostname: the API is served at `/api` and the gateway at `/gw` on the app origin, so one DNS name (a free DuckDNS name works) and one certificate suffice
- Handles a few concurrent sandboxes comfortably at the default limits

### 11.2 Stage 2: multi-node (public)
```mermaid
flowchart TB
    LB[Load balancer / Caddy cluster] --> APIx[API ×2] & GWx[Gateway ×2] & WEB[CDN: web assets]
    APIx --> PGHA[(Postgres primary + replica)]
    APIx & GWx --> RDHA[(Redis / Valkey)]
    APIx --> ORCHx[Orchestrator ×2  leader election]
    ORCHx --> N1 & N2 & N3
    subgraph N1[KVM host 1]
        ND1[node daemon] --> FC1[Firecracker VMs]
        EP1[egress proxy + caches]
    end
    subgraph N2[KVM host 2]
        ND2[node daemon] --> FC2[Firecracker VMs]
        EP2[egress proxy + caches]
    end
    subgraph N3[KVM host N]
        ND3[node daemon] --> FC3[Firecracker VMs]
        EP3[egress proxy + caches]
    end
    GWx -->|mTLS| ND1 & ND2 & ND3
    N1 & N2 & N3 --> S3[(S3-compatible storage)]
```
- KVM hosts must be bare metal (dedicated servers or `.metal` cloud instances), because Firecracker needs `/dev/kvm`
- Each node runs its own egress proxy and caches, so package traffic stays local
- Gateway ↔ node daemon over mTLS; the daemon forwards to each VM's agent over vsock
- Infrastructure as code: Terraform (servers, DNS, buckets) + Ansible (KVM hosts, Firecracker, jailer, nftables)

### 11.3 Domains (multi-node)
| Domain | Purpose |
|---|---|
| `app.<domain>` | IDE web app + API |
| `gw.<domain>` | Session WebSocket |
| `*.preview.<domain>` | Port forwarding and HTML preview (separate origin, wildcard TLS) |
| `ext.<usercontent-domain>` | Extension UI iframes (different registrable domain) |

---

## 12. Security & Threat Model

| Threat | Example | Mitigation |
|---|---|---|
| Sandbox escape | Kernel exploit from user code | gVisor / Firecracker boundary; Firecracker `jailer` (chroot, seccomp, unprivileged uid); hosts patched; no host mounts besides the workspace image |
| Lateral movement | Sandbox scanning other sandboxes | Per-sandbox netns, host nftables drop inter-sandbox traffic, no default route |
| Cloud metadata theft | `curl 169.254.169.254` | Dropped at host; no route |
| AI bypass via network | `openai` SDK, CLI agents, custom HTTP | §6.2 allowlist + blocklist + DNS NXDOMAIN |
| AI bypass via extension | Extension calling an LLM | No-network iframe, review pipeline, signatures |
| AI bypass via browser extension | Inline completion injected into Monaco | Provenance detection + revert (§6.4–6.5) |
| Resource abuse | Fork bombs, crypto mining, disk fill | cgroup pids/cpu/mem, disk quotas, CPU-saturation alerts with auto-suspend, egress deny |
| XSS from previews | User HTML stealing IDE session | Previews on separate origin; HttpOnly SameSite=Strict cookies; session token scoped to gateway |
| Session hijack | Stolen WS token | 5-min JWT bound to workspace + sandbox, single use for connect, origin check |
| Abuse as proxy/scanner | Outbound attacks | Only registry hosts reachable; rate limits on proxy |
| Data loss | Node failure | Snapshots on idle + every 10 min of activity; chunked incremental uploads |

---

## 13. Observability

- **Tracing** (OpenTelemetry): one trace per Run, spanning browser `run.start` → gateway → agent compile/exec → `run.exit`, so latency regressions show where the time went
- **Metrics** (Prometheus): `run_latency_ms{lang,phase}`, `pool_warm_available{node}`, `sandbox_boot_ms`, `session_ws_reconnects_total`, `egress_denied_total{host}`, `egress_ai_block_total{host}`, `provenance_flagged_total`
- **Logs** (Loki): structured JSON; user code output is never logged server-side
- **Dashboards** (Grafana): latency vs targets, pool health, node capacity, egress denials
- **Alerts**: p95 Run latency above target for 10 min; warm pool empty; any `egress_ai_block_total` spike (could indicate an extension or bypass attempt); node heartbeat loss

---

## 14. Testing Strategy

| Level | What | Tooling |
|---|---|---|
| Unit | Go services, agent subsystems, provenance classifier, protocol codecs | `go test`, Vitest |
| Contract | Protocol schemas round-trip TS ↔ Go | generated fixtures |
| Integration | Agent inside a real gVisor sandbox: PTY behaviour, run limits (TLE/MLE), fs watch | Docker + runsc in CI |
| **Egress** | Every host in `ai-blocklist.txt` is unreachable from a sandbox via curl, Python `requests`, Node `fetch`, raw sockets, DNS lookups; allowlisted registries do work | `make egress-test` (required check) |
| CSP | Headless browser asserts that IDE and extension iframes cannot connect to AI domains | Playwright |
| Provenance | Simulated typing, paste, IME, LSP edits, and synthetic DOM/Monaco injections are classified correctly | Playwright |
| E2E | Create workspace → install packages → run Python/JS/C++ → preview HTML → snapshot → reopen | Playwright |
| Performance | Run latency per language vs README targets; boot-from-pool time | `make bench` (k6 + custom harness), tracked per commit |
| Security | Container escape regression suite, fork bomb, disk fill, metadata access | scripted adversarial tests |

---

## 15. Architecture Decision Records

| ADR | Decision | Alternatives considered | Why |
|---|---|---|---|
| 001 | **Server-side sandboxes** as the primary execution engine | Browser-only (Pyodide, WebContainers, Wasm Clang) | A "real terminal", `apt`, native C++ toolchains and arbitrary pip/npm packages need a real Linux. WebContainers also needs a commercial license for production use. Browser runtimes are kept as a future *offline mode*. |
| 002 | **gVisor in dev, Firecracker in prod** behind one `Runtime` interface | Plain Docker; Kata Containers; only Firecracker | Plain Docker is not a safe boundary for untrusted code. gVisor works on any VPS, so development and Stage 1 stay cheap; Firecracker gives VM-level isolation and fast snapshot restore when it goes public. |
| 003 | **Monaco + custom shell** | OpenVSCode Server / code-server; Eclipse Theia; CodeMirror 6 | Full control over every code path that can insert text, which "no AI" requires. Monaco gives VS Code-level editing without the VS Code extension host. |
| 004 | **Own extension API + static `.vsix` import**; full VS Code extension host deferred | Run OpenVSCode Server per workspace with Open VSX | Open VSX includes many AI extensions, and VS Code extensions run with full network access, which would need constant policing. A small, capability-based API is enforceable. Revisit if users need specific code-heavy extensions. |
| 005 | **Go** for control plane and agent | Node.js/TypeScript; Rust | Static binaries for the agent, strong concurrency for socket relaying, mature Firecracker and Docker SDKs. TypeScript stays on the frontend. |
| 006 | **Single multiplexed WebSocket** per session | Separate sockets per terminal/LSP; gRPC-web | Fewer connections and handshakes, one auth check, one resume mechanism. |
| 007 | **Deny-by-default egress with allowlist, plus AI blocklist** | Blocklist only | A blocklist alone loses to any new AI provider or relay. The allowlist is the real control; the blocklist protects against allowlist mistakes. |
| 008 | **Provenance tracking instead of blocking browser extensions** | Detect and refuse to load when extensions exist | Pages can't reliably enumerate browser extensions. Neutralising unknown edits is enforceable and covers unknown extensions too. |

---

## 16. Build Plan

A suggested order for one developer, matching the README roadmap.

| Phase | Weeks | Deliverables | Exit criteria |
|---|---|---|---|
| 0. Skeleton | 1 | Monorepo, compose stack, protocol package, CI | `make dev` brings up everything |
| 1. Sandbox + terminal | 2–3 | Base image, agent PTY + fs, gVisor runtime, gateway relay, xterm.js | `vim`, `htop`, `tmux` work; reload keeps terminals |
| 2. Editor + Run | 2 | Monaco, file tree, fs sync, Run for Python/JS/C++, stdin, limits | Hello-world runs within 2× the targets |
| 3. Egress lockdown | 1 | netns, proxy, DNS, caches, `make egress-test` in CI | All blocklisted hosts unreachable; `pip`/`npm`/`apt` work |
| 4. LSP + previews | 2 | LSP bridge + 5 servers, formatters, HTML preview, README renderers, port forwarding | Diagnostics and go-to-definition in all core languages |
| 5. Practice layer | 2 | Practice modes, test-case runner, provenance, paste policy, reports | Synthetic injection tests reverted in Focus mode |
| 6. Extensions | 2–3 | SDK, iframe host, capability RPC, registry + review, `.vsix` import | A theme, a snippet pack, a panel and an LSP extension install and work |
| 7. Speed | 1–2 | Warm pool, PCH, binary cache, coalescing, `make bench` | p50 targets met on the Stage 1 server |
| 8. Deploy | 1–2 | Stage 1 production compose, backups, monitoring, then Firecracker runtime | Public URL, TLS, alerts firing in staging |

Roughly 14–18 weeks part-time to a deployable v1. Phases 1–3 alone give a usable private practice environment.