// Package session serves gateway connections: each connection is one
// browser session multiplexing control, fs, terminal and run channels over
// length-prefixed msgpack frames (ARCHITECTURE.md §9).
package session

import (
	"crypto/subtle"
	"log/slog"
	"net"
	"sync"

	"github.com/unpilot/unpilot/agent/internal/fsvc"
	"github.com/unpilot/unpilot/agent/internal/runner"
	"github.com/unpilot/unpilot/agent/internal/term"
	"github.com/unpilot/unpilot/packages/protocol/go"
)

type Config struct {
	SandboxID string
	Token     string // required agent.auth token; empty disables auth (tests only)
	Version   string
}

// Agent holds the sandbox-wide services shared by all sessions.
type Agent struct {
	cfg     Config
	FS      *fsvc.Service
	Terms   *term.Manager
	Planner *runner.Planner
	Log     *slog.Logger

	mu       sync.Mutex
	sessions map[*Session]struct{}
	ports    map[int]bool
}

func NewAgent(cfg Config, fs *fsvc.Service, terms *term.Manager, planner *runner.Planner, log *slog.Logger) *Agent {
	return &Agent{
		cfg: cfg, FS: fs, Terms: terms, Planner: planner, Log: log,
		sessions: map[*Session]struct{}{}, ports: map[int]bool{},
	}
}

func (a *Agent) checkToken(tok string) bool {
	if a.cfg.Token == "" {
		return true
	}
	return subtle.ConstantTimeCompare([]byte(tok), []byte(a.cfg.Token)) == 1
}

// Serve accepts connections until l is closed.
func (a *Agent) Serve(l net.Listener) error {
	for {
		c, err := l.Accept()
		if err != nil {
			return err
		}
		s := newSession(a, c)
		go s.run()
	}
}

func (a *Agent) add(s *Session) {
	a.mu.Lock()
	a.sessions[s] = struct{}{}
	a.mu.Unlock()
}

func (a *Agent) remove(s *Session) {
	a.mu.Lock()
	delete(a.sessions, s)
	a.mu.Unlock()
}

// Broadcast sends a frame to every authenticated session.
func (a *Agent) Broadcast(f protocol.Frame) {
	a.mu.Lock()
	targets := make([]*Session, 0, len(a.sessions))
	for s := range a.sessions {
		targets = append(targets, s)
	}
	a.mu.Unlock()
	for _, s := range targets {
		s.send(f)
	}
}

// FSChanged is the watcher callback.
func (a *Agent) FSChanged(c protocol.FSChanged) {
	a.Broadcast(protocol.MustNew(protocol.ChannelFS, protocol.MsgFsChanged, 0, c))
}

// PortsChanged is the port watcher callback.
func (a *Agent) PortsChanged(opened, closed []int) {
	a.mu.Lock()
	for _, p := range opened {
		a.ports[p] = true
	}
	for _, p := range closed {
		delete(a.ports, p)
	}
	a.mu.Unlock()
	for _, p := range opened {
		a.Broadcast(protocol.MustNew(protocol.ChannelControl, protocol.MsgPortOpened, 0, protocol.Port{Port: p}))
	}
	for _, p := range closed {
		a.Broadcast(protocol.MustNew(protocol.ChannelControl, protocol.MsgPortClosed, 0, protocol.Port{Port: p}))
	}
}

func (a *Agent) openPorts() []int {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]int, 0, len(a.ports))
	for p := range a.ports {
		out = append(out, p)
	}
	return out
}
