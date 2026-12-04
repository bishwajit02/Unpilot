package orchestrator

import (
	"context"
	"io"
	"log/slog"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/unpilot/unpilot/services/internal/router"
	"github.com/unpilot/unpilot/services/internal/sandbox"
)

type fakeRT struct {
	mu    sync.Mutex
	boots int
	alive map[string]bool
}

func (f *fakeRT) Name() string { return "fake" }
func (f *fakeRT) Boot(_ context.Context, s sandbox.SandboxSpec) (sandbox.SandboxHandle, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.boots++
	f.alive[s.ID] = true
	return sandbox.SandboxHandle{ID: s.ID, WorkspaceID: s.WorkspaceID, Addr: "tcp://x", AgentToken: s.AgentToken, Runtime: "fake"}, nil
}
func (f *fakeRT) Attach(context.Context, sandbox.SandboxHandle, sandbox.WorkspaceVolume) error {
	return nil
}
func (f *fakeRT) Snapshot(context.Context, sandbox.SandboxHandle) (sandbox.SnapshotRef, error) {
	return sandbox.SnapshotRef{}, sandbox.ErrNotSupported
}
func (f *fakeRT) Stop(_ context.Context, h sandbox.SandboxHandle) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.alive, h.ID)
	return nil
}
func (f *fakeRT) Dial(context.Context, sandbox.SandboxHandle) (net.Conn, error) { return nil, nil }
func (f *fakeRT) Alive(_ context.Context, h sandbox.SandboxHandle) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.alive[h.ID]
}
func (f *fakeRT) List(context.Context) ([]sandbox.SandboxHandle, error) { return nil, nil }

func newOrch(idle time.Duration) (*Orchestrator, *fakeRT, *router.Memory) {
	rt := &fakeRT{alive: map[string]bool{}}
	routes := router.NewMemory()
	o := New(Config{Image: "img", CPUs: 2, MemMB: 2048, PIDs: 512, IdleTimeout: idle}, rt, routes, slog.New(slog.NewTextHandler(io.Discard, nil)))
	return o, rt, routes
}

func TestAcquireReusesRunningSandbox(t *testing.T) {
	o, rt, _ := newOrch(0)
	ctx := context.Background()
	a, err := o.Acquire(ctx, AcquireRequest{WorkspaceID: "w1", Template: "python"})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := o.Acquire(ctx, AcquireRequest{WorkspaceID: "w1", Template: "python"})
	if a.SandboxID != b.SandboxID || rt.boots != 1 {
		t.Fatalf("expected reuse, got %s %s boots=%d", a.SandboxID, b.SandboxID, rt.boots)
	}
	if a.AgentToken == "" {
		t.Fatal("agent token must be set")
	}
}

func TestAcquireReplacesDeadSandbox(t *testing.T) {
	o, rt, _ := newOrch(0)
	ctx := context.Background()
	a, _ := o.Acquire(ctx, AcquireRequest{WorkspaceID: "w1", Template: ""})
	_ = rt.Stop(ctx, sandbox.SandboxHandle{ID: a.SandboxID})
	b, _ := o.Acquire(ctx, AcquireRequest{WorkspaceID: "w1", Template: ""})
	if a.SandboxID == b.SandboxID || rt.boots != 2 {
		t.Fatal("expected a new sandbox after the old one died")
	}
}

func TestConcurrentAcquireBootsOnce(t *testing.T) {
	o, rt, _ := newOrch(0)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = o.Acquire(context.Background(), AcquireRequest{WorkspaceID: "w1", Template: ""})
		}()
	}
	wg.Wait()
	if rt.boots != 1 {
		t.Fatalf("boots=%d", rt.boots)
	}
}

func TestReapIdle(t *testing.T) {
	o, rt, routes := newOrch(time.Minute)
	ctx := context.Background()
	a, _ := o.Acquire(ctx, AcquireRequest{WorkspaceID: "w1", Template: ""})
	b, _ := o.Acquire(ctx, AcquireRequest{WorkspaceID: "w2", Template: ""})
	_ = routes.SessionDelta(ctx, b.SandboxID, 1) // w2 has an open session
	n := o.ReapIdle(ctx, time.Now().Add(2*time.Minute))
	if n != 1 || rt.alive[a.SandboxID] || !rt.alive[b.SandboxID] {
		t.Fatalf("reaped=%d alive=%v", n, rt.alive)
	}
}
