# ADR-009: Reach Docker sandboxes through a `docker exec` stdio bridge

- Status: accepted (v0.1)
- Context: ARCHITECTURE.md §3.3, §4.1, §6.2

## Context

The architecture has the gateway reach the agent over a unix socket (gVisor)
or vsock (Firecracker). In Docker-based deployments, and especially on
Docker Desktop (macOS/Windows), a container's unix socket isn't reachable
from the host. Publishing a TCP port would work, but it needs a network
attached to the container, which conflicts with deny-by-default egress
before the egress proxy exists (phase 3).

## Decision

- The agent always listens on its in-sandbox unix socket
  `/run/unpilot/agent.sock`, and is long-lived (it owns the PTYs).
- For the Docker runtime the agent address is `docker-exec://<container>`.
  The gateway dials it by running
  `docker exec -i <container> unpilot-agent bridge`, a small relay between
  stdio and the socket.
- Sandboxes run with `--network none` by default (`SANDBOX_NETWORK`).

## Consequences

- No ports are published and sandboxes have no network at all until the
  phase-3 proxy lands. That's the safest possible default: AI APIs are
  unreachable, though so are PyPI and npm.
- Connecting costs one `docker exec` per session (about 100–200 ms, once).
  Runs and terminal traffic aren't affected.
- The gateway needs Docker CLI access to the sandbox host. Multi-node
  production uses the Firecracker runtime with a node daemon over mTLS
  (`tcp://`), so this applies only to single-host deployments.
- The gateway → agent `agent.auth` token is still required. Gateways never
  forward an `agent.auth` frame from a browser.
