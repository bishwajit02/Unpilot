package sandbox

import (
	"context"
	"errors"
	"net"
)

// SandboxSpec describes a sandbox to boot.
type SandboxSpec struct {
	ID          string
	Image       string
	CPUs        float64
	MemMB       int
	PIDs        int
	DiskGB      int
	AgentToken  string
	WorkspaceID string // bound at boot when the runtime can't hot-attach (Docker dev mode)
	Owner       string // user id (label only, for limits after a restart)
	Template    string // seeded into an empty workspace on first boot
	Network     string // "none" (default) or the internal egress network
	ProxyURL    string // set as HTTP(S)_PROXY when Network is not "none"
}

// SandboxHandle identifies a running sandbox.
type SandboxHandle struct {
	ID          string
	WorkspaceID string
	Owner       string
	Addr        string // agent address for Dial
	AgentToken  string
	Runtime     string
}

type WorkspaceVolume struct {
	WorkspaceID string
}

type SnapshotRef struct {
	Key string
}

var ErrNotSupported = errors.New("sandbox: not supported by this runtime")

// Runtime is the isolation boundary (ADR-002): Docker(+gVisor) in dev and
// single-server deployments, Firecracker in production.
type Runtime interface {
	Boot(ctx context.Context, spec SandboxSpec) (SandboxHandle, error)
	Attach(ctx context.Context, h SandboxHandle, ws WorkspaceVolume) error
	Snapshot(ctx context.Context, h SandboxHandle) (SnapshotRef, error)
	Stop(ctx context.Context, h SandboxHandle) error
	Dial(ctx context.Context, h SandboxHandle) (net.Conn, error)

	// Alive reports whether the sandbox is still running.
	Alive(ctx context.Context, h SandboxHandle) bool
	// List returns sandboxes this runtime owns (for reconciliation after an
	// orchestrator restart).
	List(ctx context.Context) ([]SandboxHandle, error)
	Name() string
}
