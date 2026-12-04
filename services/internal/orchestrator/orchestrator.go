// Package orchestrator manages sandbox lifecycle (ARCHITECTURE.md §3.4):
// acquire a sandbox for a workspace, reuse it while it lives, reap it when
// idle. Warm pools (Phase 7) slot in behind Acquire.
package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/unpilot/unpilot/services/internal/router"
	"github.com/unpilot/unpilot/services/internal/sandbox"
	"github.com/unpilot/unpilot/services/internal/token"
)

type Config struct {
	Node        string
	Image       string
	CPUs        float64
	MemMB       int
	PIDs        int
	DiskGB      int
	IdleTimeout time.Duration
	Network     string
	ProxyURL    string // HTTP(S)_PROXY for sandboxes on an egress network

	MaxSandboxes        int // running sandboxes on this node; 0 = unlimited
	MaxSandboxesPerUser int // running sandboxes per owner; 0 = unlimited
}

// AcquireRequest names the workspace to bind a sandbox to.
type AcquireRequest struct {
	WorkspaceID string `json:"workspace_id"`
	Template    string `json:"template"`
	Owner       string `json:"owner"` // user id, for per-user limits
}

// LimitError means a sandbox limit was hit and nothing could be stopped to
// make room. Msg is safe to show to the user.
type LimitError struct{ Msg string }

func (e *LimitError) Error() string { return e.Msg }

type Orchestrator struct {
	cfg    Config
	rt     sandbox.Runtime
	routes router.Router
	log    *slog.Logger

	mu    sync.Mutex
	locks map[string]*sync.Mutex // per workspace: one Acquire at a time

	capMu   sync.Mutex // serialises capacity checks
	booting int        // boots in flight, counted against MaxSandboxes
	bootOwn map[string]int
}

func New(cfg Config, rt sandbox.Runtime, routes router.Router, log *slog.Logger) *Orchestrator {
	if cfg.Node == "" {
		cfg.Node = "local"
	}
	return &Orchestrator{cfg: cfg, rt: rt, routes: routes, log: log, locks: map[string]*sync.Mutex{}, bootOwn: map[string]int{}}
}

func (o *Orchestrator) wsMutex(ws string) *sync.Mutex {
	o.mu.Lock()
	defer o.mu.Unlock()
	l, ok := o.locks[ws]
	if !ok {
		l = &sync.Mutex{}
		o.locks[ws] = l
	}
	return l
}

func (o *Orchestrator) lock(ws string) func() {
	l := o.wsMutex(ws)
	l.Lock()
	return l.Unlock
}

// reserve claims a boot slot under the node-wide and per-owner limits. When
// a limit is reached it stops sandboxes with no open session (the owner's
// own first, then anyone's, least recently active first). The returned
// release must be called once the boot has finished either way.
func (o *Orchestrator) reserve(ctx context.Context, self, owner string) (func(), error) {
	o.capMu.Lock()
	defer o.capMu.Unlock()
	if o.cfg.MaxSandboxes > 0 || (o.cfg.MaxSandboxesPerUser > 0 && owner != "") {
		all, err := o.routes.List(ctx)
		if err != nil {
			return nil, err
		}
		var mine []router.Route
		for _, r := range all {
			if r.Node == o.cfg.Node && r.WorkspaceID != self {
				mine = append(mine, r)
			}
		}
		sort.Slice(mine, func(i, j int) bool { return mine[i].LastActive.Before(mine[j].LastActive) })
		stopped := map[string]bool{}
		// evict stops one idle sandbox matching keep, reporting success.
		evict := func(match func(router.Route) bool) bool {
			for _, r := range mine {
				if stopped[r.SandboxID] || r.Sessions > 0 || !match(r) {
					continue
				}
				// Skip workspaces that are mid-Acquire rather than wait on them.
				l := o.wsMutex(r.WorkspaceID)
				if !l.TryLock() {
					continue
				}
				err := o.Release(ctx, r.SandboxID)
				l.Unlock()
				if err != nil {
					o.log.Warn("evict failed", "sandbox", r.SandboxID, "err", err)
					continue
				}
				o.log.Info("stopped idle sandbox to make room", "sandbox", r.SandboxID, "for_owner", owner)
				stopped[r.SandboxID] = true
				return true
			}
			return false
		}
		count := func(match func(router.Route) bool) int {
			n := 0
			for _, r := range mine {
				if !stopped[r.SandboxID] && match(r) {
					n++
				}
			}
			return n
		}
		ownerOf := func(r router.Route) bool { return r.Owner == owner }
		anyone := func(router.Route) bool { return true }

		if lim := o.cfg.MaxSandboxesPerUser; lim > 0 && owner != "" {
			for count(ownerOf)+o.bootOwn[owner] >= lim {
				if !evict(ownerOf) {
					return nil, &LimitError{Msg: fmt.Sprintf("you can run at most %d workspace(s) at once; close another workspace's tab and wait a moment", lim)}
				}
			}
		}
		if lim := o.cfg.MaxSandboxes; lim > 0 {
			for count(anyone)+o.booting >= lim {
				if !evict(func(r router.Route) bool { return r.Owner == owner }) && !evict(anyone) {
					return nil, &LimitError{Msg: "the server is at capacity right now; please try again in a few minutes"}
				}
			}
		}
	}
	o.booting++
	o.bootOwn[owner]++
	return func() {
		o.capMu.Lock()
		o.booting--
		if o.bootOwn[owner]--; o.bootOwn[owner] <= 0 {
			delete(o.bootOwn, owner)
		}
		o.capMu.Unlock()
	}, nil
}

func handleOf(r router.Route) sandbox.SandboxHandle {
	return sandbox.SandboxHandle{ID: r.SandboxID, WorkspaceID: r.WorkspaceID, Owner: r.Owner, Addr: r.Addr, AgentToken: r.AgentToken, Runtime: r.Runtime}
}

// Acquire returns the running sandbox bound to req.WorkspaceID, booting one
// if necessary. req.Template seeds an empty workspace on first boot.
func (o *Orchestrator) Acquire(ctx context.Context, req AcquireRequest) (router.Route, error) {
	workspaceID, template := req.WorkspaceID, req.Template
	unlock := o.lock(workspaceID)
	defer unlock()

	if r, err := o.routes.ByWorkspace(ctx, workspaceID); err == nil {
		if o.rt.Alive(ctx, handleOf(r)) {
			_ = o.routes.Touch(ctx, r.SandboxID)
			return r, nil
		}
		o.log.Info("dropping stale route", "sandbox", r.SandboxID)
		_ = o.routes.Delete(ctx, r.SandboxID)
	} else if !errors.Is(err, router.ErrNotFound) {
		return router.Route{}, err
	}

	release, err := o.reserve(ctx, workspaceID, req.Owner)
	if err != nil {
		return router.Route{}, err
	}
	defer release()

	spec := sandbox.SandboxSpec{
		ID:          token.RandomID("sb_")[:19],
		Image:       o.cfg.Image,
		CPUs:        o.cfg.CPUs,
		MemMB:       o.cfg.MemMB,
		PIDs:        o.cfg.PIDs,
		DiskGB:      o.cfg.DiskGB,
		AgentToken:  token.RandomID(""),
		WorkspaceID: workspaceID,
		Owner:       req.Owner,
		Template:    template,
		Network:     o.cfg.Network,
		ProxyURL:    o.cfg.ProxyURL,
	}
	start := time.Now()
	h, err := o.rt.Boot(ctx, spec)
	if err != nil {
		return router.Route{}, fmt.Errorf("boot sandbox: %w", err)
	}
	if err := o.rt.Attach(ctx, h, sandbox.WorkspaceVolume{WorkspaceID: workspaceID}); err != nil {
		_ = o.rt.Stop(context.Background(), h)
		return router.Route{}, fmt.Errorf("attach workspace: %w", err)
	}
	r := router.Route{
		SandboxID: h.ID, WorkspaceID: workspaceID, Owner: req.Owner, Node: o.cfg.Node,
		Addr: h.Addr, AgentToken: h.AgentToken, Runtime: h.Runtime, LastActive: time.Now(),
	}
	if err := o.routes.Put(ctx, r); err != nil {
		_ = o.rt.Stop(context.Background(), h)
		return router.Route{}, err
	}
	o.log.Info("sandbox booted", "sandbox", h.ID, "workspace", workspaceID, "runtime", h.Runtime, "boot_ms", time.Since(start).Milliseconds())
	return r, nil
}

// Release stops a sandbox. Workspace data persists.
func (o *Orchestrator) Release(ctx context.Context, sandboxID string) error {
	r, err := o.routes.Get(ctx, sandboxID)
	if err != nil {
		return err
	}
	if err := o.rt.Stop(ctx, handleOf(r)); err != nil {
		return err
	}
	return o.routes.Delete(ctx, sandboxID)
}

// ReleaseWorkspace stops the workspace's sandbox if one is running.
func (o *Orchestrator) ReleaseWorkspace(ctx context.Context, workspaceID string) error {
	r, err := o.routes.ByWorkspace(ctx, workspaceID)
	if errors.Is(err, router.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return o.Release(ctx, r.SandboxID)
}

// PurgeWorkspace stops the workspace's sandbox and deletes its data, when
// the runtime keeps workspace data locally (Docker volumes).
func (o *Orchestrator) PurgeWorkspace(ctx context.Context, workspaceID string) error {
	unlock := o.lock(workspaceID)
	defer unlock()
	if r, err := o.routes.ByWorkspace(ctx, workspaceID); err == nil {
		if err := o.Release(ctx, r.SandboxID); err != nil {
			return err
		}
	}
	if d, ok := o.rt.(interface {
		DeleteWorkspaceData(context.Context, string) error
	}); ok {
		return d.DeleteWorkspaceData(ctx, workspaceID)
	}
	return nil
}

// Reconcile re-registers sandboxes that are still running (e.g. after an
// orchestrator restart with an in-memory router) and drops dead routes.
func (o *Orchestrator) Reconcile(ctx context.Context) error {
	hs, err := o.rt.List(ctx)
	if err != nil {
		return err
	}
	running := map[string]bool{}
	for _, h := range hs {
		running[h.ID] = true
		if _, err := o.routes.Get(ctx, h.ID); errors.Is(err, router.ErrNotFound) {
			_ = o.routes.Put(ctx, router.Route{
				SandboxID: h.ID, WorkspaceID: h.WorkspaceID, Owner: h.Owner, Node: o.cfg.Node,
				Addr: h.Addr, AgentToken: h.AgentToken, Runtime: h.Runtime, LastActive: time.Now(),
			})
			o.log.Info("reconciled running sandbox", "sandbox", h.ID)
		}
	}
	routes, err := o.routes.List(ctx)
	if err != nil {
		return err
	}
	for _, r := range routes {
		if r.Node == o.cfg.Node && !running[r.SandboxID] {
			_ = o.routes.Delete(ctx, r.SandboxID)
		}
	}
	return nil
}

// ReapIdle stops sandboxes with no sessions for longer than IdleTimeout.
// TODO(phase-7): also require "no foreground process" (§3.4) via an agent
// query, so long builds in a closed tab aren't killed.
func (o *Orchestrator) ReapIdle(ctx context.Context, now time.Time) int {
	if o.cfg.IdleTimeout <= 0 {
		return 0
	}
	routes, err := o.routes.List(ctx)
	if err != nil {
		return 0
	}
	n := 0
	for _, r := range routes {
		if r.Node != o.cfg.Node || r.Sessions > 0 || now.Sub(r.LastActive) < o.cfg.IdleTimeout {
			continue
		}
		unlock := o.lock(r.WorkspaceID)
		if err := o.Release(ctx, r.SandboxID); err != nil {
			o.log.Warn("reap failed", "sandbox", r.SandboxID, "err", err)
		} else {
			o.log.Info("reaped idle sandbox", "sandbox", r.SandboxID)
			n++
		}
		unlock()
	}
	return n
}

// Run reconciles once and then reaps idle sandboxes until ctx ends.
func (o *Orchestrator) Run(ctx context.Context) {
	if err := o.Reconcile(ctx); err != nil {
		o.log.Warn("reconcile", "err", err)
	}
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			o.ReapIdle(ctx, now)
		}
	}
}
