package orchestrator

import (
	"context"
	"errors"
	"testing"
)

func TestPerUserLimitStopsOwnIdleSandbox(t *testing.T) {
	o, rt, _ := newOrch(0)
	o.cfg.MaxSandboxesPerUser = 1
	ctx := context.Background()
	a, err := o.Acquire(ctx, AcquireRequest{WorkspaceID: "w1", Owner: "u1"})
	if err != nil {
		t.Fatal(err)
	}
	// u1 opens a second workspace: the first has no session, so it is stopped.
	if _, err := o.Acquire(ctx, AcquireRequest{WorkspaceID: "w2", Owner: "u1"}); err != nil {
		t.Fatal(err)
	}
	if rt.alive[a.SandboxID] {
		t.Fatal("idle sandbox of the same user should have been stopped")
	}
	// Another user is unaffected.
	if _, err := o.Acquire(ctx, AcquireRequest{WorkspaceID: "w3", Owner: "u2"}); err != nil {
		t.Fatal(err)
	}
}

func TestPerUserLimitRefusesWhenBusy(t *testing.T) {
	o, _, routes := newOrch(0)
	o.cfg.MaxSandboxesPerUser = 1
	ctx := context.Background()
	a, _ := o.Acquire(ctx, AcquireRequest{WorkspaceID: "w1", Owner: "u1"})
	_ = routes.SessionDelta(ctx, a.SandboxID, 1) // tab still open
	_, err := o.Acquire(ctx, AcquireRequest{WorkspaceID: "w2", Owner: "u1"})
	var le *LimitError
	if !errors.As(err, &le) {
		t.Fatalf("want LimitError, got %v", err)
	}
	// Re-acquiring the running workspace is always fine.
	if _, err := o.Acquire(ctx, AcquireRequest{WorkspaceID: "w1", Owner: "u1"}); err != nil {
		t.Fatal(err)
	}
}

func TestNodeLimitEvictsIdleThenRefuses(t *testing.T) {
	o, rt, routes := newOrch(0)
	o.cfg.MaxSandboxes = 2
	ctx := context.Background()
	a, _ := o.Acquire(ctx, AcquireRequest{WorkspaceID: "w1", Owner: "u1"})
	b, _ := o.Acquire(ctx, AcquireRequest{WorkspaceID: "w2", Owner: "u2"})
	_ = routes.SessionDelta(ctx, b.SandboxID, 1)
	if _, err := o.Acquire(ctx, AcquireRequest{WorkspaceID: "w3", Owner: "u3"}); err != nil {
		t.Fatal(err)
	}
	if rt.alive[a.SandboxID] || !rt.alive[b.SandboxID] {
		t.Fatalf("expected only the idle sandbox to be evicted: %v", rt.alive)
	}
	c, _ := routes.ByWorkspace(ctx, "w3")
	_ = routes.SessionDelta(ctx, c.SandboxID, 1)
	_, err := o.Acquire(ctx, AcquireRequest{WorkspaceID: "w4", Owner: "u4"})
	var le *LimitError
	if !errors.As(err, &le) {
		t.Fatalf("want LimitError at capacity, got %v", err)
	}
}
