package session

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/unpilot/unpilot/agent/internal/runner"
	"github.com/unpilot/unpilot/agent/internal/term"
	"github.com/unpilot/unpilot/packages/protocol/go"
)

const (
	outQueue    = 1024
	authTimeout = 10 * time.Second
	idleTimeout = 60 * time.Second // client pings every 15 s
)

// Session is one gateway connection.
type Session struct {
	a    *Agent
	conn net.Conn
	out  chan []byte
	done chan struct{}
	once sync.Once
	seq  atomic.Uint32

	ctx    context.Context
	cancel context.CancelFunc

	mu    sync.Mutex
	terms map[uint16]*term.Term
	runs  map[uint16]*runState
}

type runState struct {
	mu   sync.Mutex
	proc *runner.Proc
	dead bool
}

func newSession(a *Agent, c net.Conn) *Session {
	ctx, cancel := context.WithCancel(context.Background())
	return &Session{
		a: a, conn: c,
		out:   make(chan []byte, outQueue),
		done:  make(chan struct{}),
		ctx:   ctx,
		cancel: cancel,
		terms: map[uint16]*term.Term{},
		runs:  map[uint16]*runState{},
	}
}

func (s *Session) close() {
	s.once.Do(func() {
		close(s.done)
		s.cancel()
		_ = s.conn.Close()
		s.a.remove(s)
		s.mu.Lock()
		for _, t := range s.terms {
			t.Detach(s)
		}
		for _, r := range s.runs {
			r.kill()
		}
		s.mu.Unlock()
	})
}

// send queues a frame; it returns false once the session is closed.
func (s *Session) send(f protocol.Frame) bool {
	b, err := f.Marshal()
	if err != nil {
		s.a.Log.Warn("marshal frame", "type", f.Name(), "err", err)
		return true
	}
	select {
	case s.out <- b:
		return true
	case <-s.done:
		return false
	}
}

func (s *Session) next() uint32 { return s.seq.Add(1) }

func (s *Session) reply(channel uint16, typ uint8, v any) {
	s.send(protocol.MustNew(channel, typ, s.next(), v))
}

func (s *Session) sendError(channel uint16, code, msg string, id uint32) {
	s.reply(channel, protocol.MsgError, protocol.Error{Code: code, Message: msg, ID: id})
}

func (s *Session) writer() {
	w := bufio.NewWriterSize(s.conn, 64<<10)
	for {
		select {
		case b := <-s.out:
			if err := protocol.WriteStream(w, b); err != nil {
				s.close()
				return
			}
			// Batch writes: only flush when the queue is drained.
			if len(s.out) == 0 {
				if err := w.Flush(); err != nil {
					s.close()
					return
				}
			}
		case <-s.done:
			return
		}
	}
}

func (s *Session) run() {
	defer s.close()
	r := bufio.NewReaderSize(s.conn, 64<<10)

	// The gateway must authenticate before anything else.
	_ = s.conn.SetReadDeadline(time.Now().Add(authTimeout))
	b, err := protocol.ReadStream(r)
	if err != nil {
		return
	}
	f, err := protocol.Unmarshal(b)
	if err != nil || f.Type != protocol.MsgAgentAuth {
		s.a.Log.Warn("agent connection without auth frame")
		return
	}
	var auth protocol.AgentAuth
	if err := f.Decode(&auth); err != nil || !s.a.checkToken(auth.Token) {
		s.a.Log.Warn("agent auth rejected")
		return
	}
	s.a.add(s)
	go s.writer()
	s.a.Log.Info("session attached", "session", auth.SessionID)

	for {
		_ = s.conn.SetReadDeadline(time.Now().Add(idleTimeout))
		b, err := protocol.ReadStream(r)
		if err != nil {
			if !errors.Is(err, io.EOF) && !errors.Is(err, net.ErrClosed) {
				s.a.Log.Info("session read ended", "err", err)
			}
			return
		}
		f, err := protocol.Unmarshal(b)
		if err != nil {
			s.sendError(protocol.ChannelControl, "bad_frame", err.Error(), 0)
			continue
		}
		s.dispatch(f)
	}
}

func (s *Session) dispatch(f protocol.Frame) {
	switch {
	case f.Channel == protocol.ChannelControl:
		s.handleControl(f)
	case f.Channel == protocol.ChannelFS:
		s.handleFS(f)
	case f.Type >= protocol.MsgTermOpen && f.Type <= protocol.MsgTermAck:
		s.handleTerm(f)
	case f.Type >= protocol.MsgRunStart && f.Type <= protocol.MsgRunPhase:
		s.handleRun(f)
	case f.Type == protocol.MsgLspStart || f.Type == protocol.MsgLspMsg:
		s.sendError(f.Channel, "not_implemented", "language servers arrive in v0.2", 0)
	default:
		s.sendError(f.Channel, "unknown_type", "unknown message "+f.Name(), 0)
	}
}

func (s *Session) handleControl(f protocol.Frame) {
	switch f.Type {
	case protocol.MsgHello:
		s.reply(protocol.ChannelControl, protocol.MsgWelcome, protocol.Welcome{
			Sandbox:       s.a.cfg.SandboxID,
			WorkspaceRoot: s.a.FS.Root,
			Limits:        runner.DefaultLimits,
			Protocol:      protocol.ProtocolVersion,
		})
		for _, p := range s.a.openPorts() {
			s.reply(protocol.ChannelControl, protocol.MsgPortOpened, protocol.Port{Port: p})
		}
	case protocol.MsgPing:
		s.reply(protocol.ChannelControl, protocol.MsgPong, nil)
	case protocol.MsgTermList:
		var req protocol.ControlRequest
		_ = f.Decode(&req)
		s.reply(protocol.ChannelControl, protocol.MsgControlResult, protocol.Result{ID: req.ID, OK: true, Data: s.a.Terms.List()})
	case protocol.MsgAgentAuth:
		// Only valid as the first frame; a browser can't inject one because
		// the gateway drops it.
		s.sendError(protocol.ChannelControl, "bad_request", "unexpected agent.auth", 0)
	default:
		s.sendError(protocol.ChannelControl, "unknown_type", "unexpected "+f.Name()+" on control channel", 0)
	}
}

// ---- terminals ----

func (s *Session) sink() term.Sink { return s.send }

func (s *Session) handleTerm(f protocol.Frame) {
	if f.Channel < protocol.ChannelFirstDynamic {
		s.sendError(f.Channel, "bad_channel", "terminals need a dynamic channel", 0)
		return
	}
	s.mu.Lock()
	t := s.terms[f.Channel]
	s.mu.Unlock()

	switch f.Type {
	case protocol.MsgTermOpen:
		var req protocol.TermOpen
		if err := f.Decode(&req); err != nil {
			s.sendError(f.Channel, "bad_request", err.Error(), 0)
			return
		}
		if t != nil {
			s.sendError(f.Channel, "channel_in_use", "channel already has a terminal", 0)
			return
		}
		nt, err := s.a.Terms.Open(req.Cols, req.Rows, req.Shell)
		if err != nil {
			s.sendError(f.Channel, "term_open_failed", err.Error(), 0)
			return
		}
		s.bindTerm(f.Channel, nt)
		s.reply(f.Channel, protocol.MsgTermOpened, protocol.TermOpened{TermID: nt.ID})
		nt.Attach(s, f.Channel, s.sink(), 0)
	case protocol.MsgTermAttach:
		var req protocol.TermAttach
		if err := f.Decode(&req); err != nil {
			s.sendError(f.Channel, "bad_request", err.Error(), 0)
			return
		}
		nt := s.a.Terms.Get(req.TermID)
		if nt == nil {
			s.sendError(f.Channel, "no_such_term", "terminal "+req.TermID+" no longer exists", 0)
			return
		}
		s.bindTerm(f.Channel, nt)
		if req.Cols > 0 && req.Rows > 0 {
			_ = nt.Resize(req.Cols, req.Rows)
		}
		s.reply(f.Channel, protocol.MsgTermOpened, protocol.TermOpened{TermID: nt.ID})
		nt.Attach(s, f.Channel, s.sink(), req.LastSeq)
	case protocol.MsgTermIn:
		if t == nil {
			return
		}
		b, err := f.Bytes()
		if err == nil && len(b) > 0 {
			_ = t.Write(b)
		}
	case protocol.MsgTermResize:
		var req protocol.TermResize
		if t != nil && f.Decode(&req) == nil && req.Cols > 0 && req.Rows > 0 {
			_ = t.Resize(req.Cols, req.Rows)
		}
	case protocol.MsgTermAck:
		var req protocol.TermAck
		if t != nil && f.Decode(&req) == nil {
			t.Ack(req.Seq)
		}
	case protocol.MsgTermClose:
		if t == nil {
			var req protocol.TermOpened // {term_id}
			if f.Decode(&req) == nil && req.TermID != "" {
				s.a.Terms.Close(req.TermID)
			}
			return
		}
		s.mu.Lock()
		delete(s.terms, f.Channel)
		s.mu.Unlock()
		s.a.Terms.Close(t.ID)
	default:
		s.sendError(f.Channel, "unknown_type", "unexpected "+f.Name(), 0)
	}
}

func (s *Session) bindTerm(ch uint16, t *term.Term) {
	s.mu.Lock()
	if old := s.terms[ch]; old != nil && old != t {
		old.Detach(s)
	}
	s.terms[ch] = t
	s.mu.Unlock()
}

// ---- runs ----

type chanOutput struct {
	s  *Session
	ch uint16
}

func (o chanOutput) Phase(p protocol.RunPhase) { o.s.reply(o.ch, protocol.MsgRunPhase, p) }
func (o chanOutput) Stdout(b []byte)           { o.s.reply(o.ch, protocol.MsgRunStdout, b) }
func (o chanOutput) Stderr(b []byte)           { o.s.reply(o.ch, protocol.MsgRunStderr, b) }

func (r *runState) kill() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.dead = true
	if r.proc != nil {
		r.proc.Kill()
	}
}

func (s *Session) handleRun(f protocol.Frame) {
	if f.Channel < protocol.ChannelFirstDynamic {
		s.sendError(f.Channel, "bad_channel", "runs need a dynamic channel", 0)
		return
	}
	s.mu.Lock()
	rs := s.runs[f.Channel]
	s.mu.Unlock()

	switch f.Type {
	case protocol.MsgRunStart, protocol.MsgRunBatch:
		if rs != nil {
			s.sendError(f.Channel, "channel_in_use", "a run is already active on this channel", 0)
			return
		}
		rs = &runState{}
		s.mu.Lock()
		s.runs[f.Channel] = rs
		s.mu.Unlock()
		if f.Type == protocol.MsgRunStart {
			var req protocol.RunStart
			if err := f.Decode(&req); err != nil {
				s.finishRun(f.Channel, protocol.RunExit{Verdict: protocol.VerdictRE, Code: -1}, err.Error())
				return
			}
			go s.doRun(f.Channel, rs, req)
		} else {
			var req protocol.RunBatch
			if err := f.Decode(&req); err != nil {
				s.finishBatch(f.Channel, protocol.RunVerdicts{Error: err.Error()})
				return
			}
			go s.doBatch(f.Channel, rs, req)
		}
	case protocol.MsgRunStdin:
		if rs == nil {
			return
		}
		b, _ := f.Bytes()
		rs.mu.Lock()
		p := rs.proc
		rs.mu.Unlock()
		if p != nil {
			_ = p.WriteStdin(b)
		}
	case protocol.MsgRunKill:
		if rs != nil {
			rs.kill()
		}
	default:
		s.sendError(f.Channel, "unknown_type", "unexpected "+f.Name(), 0)
	}
}

func (s *Session) finishRun(ch uint16, ex protocol.RunExit, stderr string) {
	if stderr != "" {
		s.reply(ch, protocol.MsgRunStderr, []byte(stderr+"\n"))
	}
	s.reply(ch, protocol.MsgRunExit, ex)
	s.mu.Lock()
	delete(s.runs, ch)
	s.mu.Unlock()
}

func (s *Session) finishBatch(ch uint16, v protocol.RunVerdicts) {
	s.reply(ch, protocol.MsgRunVerdicts, v)
	s.mu.Lock()
	delete(s.runs, ch)
	s.mu.Unlock()
}

func (s *Session) doRun(ch uint16, rs *runState, req protocol.RunStart) {
	out := chanOutput{s, ch}
	abs, err := s.a.FS.Resolve(req.File)
	if err != nil {
		s.finishRun(ch, protocol.RunExit{Verdict: protocol.VerdictRE, Code: -1}, err.Error())
		return
	}
	pl, err := s.a.Planner.Plan(abs, req.Lang, req.Profile)
	if err != nil {
		s.finishRun(ch, protocol.RunExit{Verdict: protocol.VerdictRE, Code: -1}, err.Error())
		return
	}
	compileMs, cached, err := runner.EnsureBuilt(s.ctx, pl, out)
	if err != nil {
		s.finishRun(ch, protocol.RunExit{Verdict: protocol.VerdictCE, Code: -1, CompileMs: compileMs}, "")
		return
	}
	rs.mu.Lock()
	if rs.dead {
		rs.mu.Unlock()
		s.finishRun(ch, protocol.RunExit{Verdict: protocol.VerdictKILLED, Code: -1, CompileMs: compileMs}, "")
		return
	}
	proc, err := runner.Start(pl, req.Limits, req.Args, req.Stdin, req.Interactive, out)
	if err != nil {
		rs.mu.Unlock()
		s.finishRun(ch, protocol.RunExit{Verdict: protocol.VerdictRE, Code: -1, CompileMs: compileMs}, err.Error())
		return
	}
	rs.proc = proc
	rs.mu.Unlock()
	ex := proc.Wait(req.Limits)
	ex.CompileMs, ex.Cached = compileMs, cached
	s.finishRun(ch, ex, "")
}

func (s *Session) doBatch(ch uint16, rs *runState, req protocol.RunBatch) {
	abs, err := s.a.FS.Resolve(req.File)
	if err != nil {
		s.finishBatch(ch, protocol.RunVerdicts{Error: err.Error()})
		return
	}
	pl, err := s.a.Planner.Plan(abs, req.Lang, req.Profile)
	if err != nil {
		s.finishBatch(ch, protocol.RunVerdicts{Error: err.Error()})
		return
	}
	compileMs, _, err := runner.EnsureBuilt(s.ctx, pl, chanOutput{s, ch})
	if err != nil {
		v := protocol.RunVerdicts{CompileMs: compileMs, Error: err.Error()}
		for range req.Cases {
			v.Results = append(v.Results, protocol.CaseResult{Verdict: protocol.VerdictCE})
		}
		s.finishBatch(ch, v)
		return
	}
	v := protocol.RunVerdicts{CompileMs: compileMs}
	for _, tc := range req.Cases {
		rs.mu.Lock()
		dead := rs.dead
		rs.mu.Unlock()
		if dead {
			v.Results = append(v.Results, protocol.CaseResult{Verdict: protocol.VerdictKILLED})
			continue
		}
		v.Results = append(v.Results, runner.RunCase(pl, req.Limits, tc))
	}
	s.finishBatch(ch, v)
}
