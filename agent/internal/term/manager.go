// Package term owns the sandbox's PTYs. PTYs belong to the agent, not to a
// connection, so terminals survive browser reloads and short disconnects
// (ARCHITECTURE.md §7).
package term

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"sort"
	"sync"
	"time"

	"github.com/unpilot/unpilot/packages/protocol/go"
)

const (
	RingSize      = 256 << 10 // replay buffer per PTY
	MaxChunk      = 32 << 10  // coalescing: max bytes per term.out frame
	CoalesceDelay = 16 * time.Millisecond
	MaxUnacked    = 1 << 20 // pause reading the PTY above this many unacked bytes
)

// Sink receives frames for an attached terminal. It returns false if the
// connection is gone.
type Sink func(protocol.Frame) bool

// Options configures new shells.
type Options struct {
	Shell string   // default /bin/bash
	Args  []string // default ["-l"]
	Dir   string
	Env   []string
}

type Manager struct {
	opts  Options
	mu    sync.Mutex
	terms map[string]*Term
}

func NewManager(opts Options) *Manager {
	if opts.Shell == "" {
		opts.Shell = "/bin/bash"
		if opts.Args == nil {
			opts.Args = []string{"-l"}
		}
	}
	return &Manager{opts: opts, terms: map[string]*Term{}}
}

// Term is one PTY plus the shell running in it.
type Term struct {
	ID    string
	Title string

	ptmx *os.File
	cmd  *exec.Cmd

	mu       sync.Mutex
	cond     *sync.Cond
	ring     *Ring
	sink     Sink
	owner    any // identifies the attached connection
	channel  uint16
	sentUpTo uint64 // absolute offset of data handed to the current sink
	ackedTo  uint64
	alive    bool
	exitCode int
	closed   bool
}

func newID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return "t_" + hex.EncodeToString(b[:])
}

// Open starts a new shell. shell overrides the default if non-empty
// (only bash, sh and zsh are accepted).
func (m *Manager) Open(cols, rows uint16, shell string) (*Term, error) {
	name, args := m.opts.Shell, m.opts.Args
	switch shell {
	case "", "bash":
	case "zsh", "sh":
		p, err := exec.LookPath(shell)
		if err != nil {
			return nil, err
		}
		name, args = p, []string{"-l"}
	default:
		return nil, errors.New("unsupported shell")
	}
	cmd := exec.Command(name, args...)
	cmd.Dir = m.opts.Dir
	cmd.Env = append(os.Environ(), m.opts.Env...)
	cmd.Env = append(cmd.Env, "TERM=xterm-256color", "COLORTERM=truecolor")
	ptmx, err := startPTY(cmd, cols, rows)
	if err != nil {
		return nil, err
	}
	t := &Term{ID: newID(), Title: "bash", ptmx: ptmx, cmd: cmd, ring: NewRing(RingSize), alive: true}
	if shell != "" {
		t.Title = shell
	}
	t.cond = sync.NewCond(&t.mu)
	m.mu.Lock()
	m.terms[t.ID] = t
	m.mu.Unlock()
	go t.pump()
	go t.wait()
	return t, nil
}

func (m *Manager) Get(id string) *Term {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.terms[id]
}

func (m *Manager) List() []protocol.TermInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]protocol.TermInfo, 0, len(m.terms))
	for _, t := range m.terms {
		t.mu.Lock()
		out = append(out, protocol.TermInfo{TermID: t.ID, Title: t.Title, Alive: t.alive})
		t.mu.Unlock()
	}
	sort.Slice(out, func(i, j int) bool { return out[i].TermID < out[j].TermID })
	return out
}

// Close kills the shell and forgets the terminal.
func (m *Manager) Close(id string) {
	m.mu.Lock()
	t := m.terms[id]
	delete(m.terms, id)
	m.mu.Unlock()
	if t != nil {
		t.kill()
	}
}

// CloseAll kills every terminal (agent shutdown).
func (m *Manager) CloseAll() {
	m.mu.Lock()
	ids := make([]string, 0, len(m.terms))
	for id := range m.terms {
		ids = append(ids, id)
	}
	m.mu.Unlock()
	for _, id := range ids {
		m.Close(id)
	}
}

// Attach binds the terminal to a sink on channel, replaying output after
// lastSeq. Any previous sink is detached (one viewer per terminal).
func (t *Term) Attach(owner any, channel uint16, sink Sink, lastSeq uint32) {
	t.mu.Lock()
	defer t.mu.Unlock()
	from := t.unwrap(lastSeq)
	t.sink, t.owner, t.channel = sink, owner, channel
	data, _ := t.ring.Since(from)
	end := t.ring.Total()
	for len(data) > 0 {
		n := min(len(data), MaxChunk)
		off := end - uint64(len(data)) + uint64(n)
		sink(protocol.MustNew(channel, protocol.MsgTermOut, uint32(off), data[:n]))
		data = data[n:]
	}
	t.sentUpTo, t.ackedTo = end, end
	if !t.alive {
		sink(protocol.MustNew(channel, protocol.MsgTermExit, 0, protocol.TermExit{Code: t.exitCode}))
	}
	t.cond.Broadcast()
}

// unwrap converts a 32-bit wire seq to an absolute offset, assuming it is
// within 4 GiB of the current end. Caller holds t.mu.
func (t *Term) unwrap(seq uint32) uint64 {
	total := t.ring.Total()
	base := total &^ 0xffffffff
	v := base | uint64(seq)
	if v > total {
		if base == 0 {
			return 0
		}
		v -= 1 << 32
	}
	return v
}

// Detach unbinds the terminal if owner is the attached connection. The
// shell keeps running and output keeps accumulating in the ring.
func (t *Term) Detach(owner any) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.sink != nil && t.owner == owner {
		t.sink, t.owner = nil, nil
		t.cond.Broadcast()
	}
}

// AttachedTo reports whether owner currently views this terminal on channel.
func (t *Term) AttachedTo(owner any, channel uint16) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.sink != nil && t.owner == owner && t.channel == channel
}

// Ack records that the client has rendered output up to seq.
func (t *Term) Ack(seq uint32) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if v := t.unwrap(seq); v > t.ackedTo {
		t.ackedTo = v
		t.cond.Broadcast()
	}
}

func (t *Term) Write(p []byte) error {
	_, err := t.ptmx.Write(p)
	return err
}

func (t *Term) Resize(cols, rows uint16) error { return resizePTY(t.ptmx, cols, rows) }

// pump reads the PTY and forwards output with leading-edge coalescing: the
// first chunk after a quiet period goes out immediately (keystroke echo
// latency), later chunks within CoalesceDelay are merged up to MaxChunk.
func (t *Term) pump() {
	chunks := make(chan []byte, 64)
	go func() {
		defer close(chunks)
		buf := make([]byte, MaxChunk)
		for {
			n, err := t.ptmx.Read(buf)
			if n > 0 {
				c := make([]byte, n)
				copy(c, buf[:n])
				t.waitForWindow()
				chunks <- c
			}
			if err != nil {
				return // EOF, or EIO once the shell exits
			}
		}
	}()

	var pending []byte
	var timer <-chan time.Time
	flush := func() {
		if len(pending) > 0 {
			t.emit(pending)
			pending = nil
		}
	}
	for {
		select {
		case c, ok := <-chunks:
			if !ok {
				flush()
				return
			}
			if timer == nil {
				t.emit(c)
				timer = time.After(CoalesceDelay)
				continue
			}
			pending = append(pending, c...)
			if len(pending) >= MaxChunk {
				flush()
			}
		case <-timer:
			if len(pending) > 0 {
				flush()
				timer = time.After(CoalesceDelay)
			} else {
				timer = nil
			}
		}
	}
}

// waitForWindow blocks the PTY reader while the attached client has more
// than MaxUnacked bytes outstanding, so `yes` cannot flood the browser.
func (t *Term) waitForWindow() {
	t.mu.Lock()
	defer t.mu.Unlock()
	for t.sink != nil && !t.closed && t.sentUpTo-t.ackedTo > MaxUnacked {
		t.cond.Wait()
	}
}

func (t *Term) emit(data []byte) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.ring.Write(data)
	if t.sink == nil {
		return
	}
	end := t.ring.Total()
	if !t.sink(protocol.MustNew(t.channel, protocol.MsgTermOut, uint32(end), data)) {
		t.sink, t.owner = nil, nil
		return
	}
	t.sentUpTo = end
}

func (t *Term) wait() {
	err := t.cmd.Wait()
	code := 0
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code = ee.ExitCode()
		} else {
			code = -1
		}
	}
	// Give pump a moment to drain the final output before reporting exit.
	time.Sleep(50 * time.Millisecond)
	t.mu.Lock()
	t.alive = false
	t.exitCode = code
	if t.sink != nil {
		t.sink(protocol.MustNew(t.channel, protocol.MsgTermExit, 0, protocol.TermExit{Code: code}))
	}
	t.cond.Broadcast()
	t.mu.Unlock()
}

func (t *Term) kill() {
	t.mu.Lock()
	t.closed = true
	t.sink = nil
	t.cond.Broadcast()
	t.mu.Unlock()
	if t.cmd.Process != nil {
		killGroup(t.cmd.Process.Pid)
	}
	_ = t.ptmx.Close()
}
