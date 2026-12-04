//go:build linux

package session

import (
	"bufio"
	"io"
	"log/slog"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/unpilot/unpilot/agent/internal/fsvc"
	"github.com/unpilot/unpilot/agent/internal/runner"
	"github.com/unpilot/unpilot/agent/internal/term"
	"github.com/unpilot/unpilot/packages/protocol/go"
)

type client struct {
	t    *testing.T
	conn net.Conn
	r    *bufio.Reader
	seq  uint32
}

func startAgent(t *testing.T) (addr string, a *Agent) {
	t.Helper()
	root := t.TempDir()
	fs, err := fsvc.New(filepath.Join(root, "ws"))
	if err != nil {
		t.Fatal(err)
	}
	terms := term.NewManager(term.Options{Shell: "/bin/bash", Args: []string{"--norc", "--noprofile"}, Dir: fs.Root, Env: []string{"PS1=$ "}})
	t.Cleanup(terms.CloseAll)
	a = NewAgent(Config{SandboxID: "sb-test", Token: "secret"}, fs, terms, runner.NewPlanner(fs.Root, filepath.Join(root, "cache")), slog.New(slog.NewTextHandler(io.Discard, nil)))
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go a.Serve(l)
	return l.Addr().String(), a
}

func dial(t *testing.T, addr, token string) *client {
	t.Helper()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	cl := &client{t: t, conn: c, r: bufio.NewReader(c)}
	cl.send(protocol.ChannelControl, protocol.MsgAgentAuth, protocol.AgentAuth{Token: token, SessionID: "s1"})
	return cl
}

func (c *client) send(ch uint16, typ uint8, v any) {
	c.t.Helper()
	c.seq++
	b, err := protocol.MustNew(ch, typ, c.seq, v).Marshal()
	if err != nil {
		c.t.Fatal(err)
	}
	if err := protocol.WriteStream(c.conn, b); err != nil {
		c.t.Fatal(err)
	}
}

func (c *client) recv(timeout time.Duration) (protocol.Frame, error) {
	_ = c.conn.SetReadDeadline(time.Now().Add(timeout))
	b, err := protocol.ReadStream(c.r)
	if err != nil {
		return protocol.Frame{}, err
	}
	return protocol.Unmarshal(b)
}

// until reads frames until pred matches, failing after timeout.
func (c *client) until(timeout time.Duration, pred func(protocol.Frame) bool) protocol.Frame {
	c.t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		f, err := c.recv(time.Until(deadline))
		if err != nil {
			c.t.Fatalf("recv: %v", err)
		}
		if pred(f) {
			return f
		}
	}
	c.t.Fatal("timeout waiting for frame")
	return protocol.Frame{}
}

func TestRejectsBadToken(t *testing.T) {
	addr, _ := startAgent(t)
	c := dial(t, addr, "wrong")
	c.send(protocol.ChannelControl, protocol.MsgHello, protocol.Hello{Client: "test"})
	if _, err := c.recv(2 * time.Second); err == nil {
		t.Fatal("expected connection to be closed")
	}
}

func TestHelloAndFS(t *testing.T) {
	addr, _ := startAgent(t)
	c := dial(t, addr, "secret")
	c.send(protocol.ChannelControl, protocol.MsgHello, protocol.Hello{Client: "test", Protocol: 1})
	f := c.until(2*time.Second, func(f protocol.Frame) bool { return f.Type == protocol.MsgWelcome })
	var w protocol.Welcome
	_ = f.Decode(&w)
	if w.Sandbox != "sb-test" {
		t.Fatalf("welcome: %+v", w)
	}

	c.send(protocol.ChannelFS, protocol.MsgFsWrite, protocol.FSRequest{ID: 1, Path: "hello.sh", Content: []byte("echo hi from run\n")})
	c.send(protocol.ChannelFS, protocol.MsgFsRead, protocol.FSRequest{ID: 2, Path: "hello.sh"})
	f = c.until(2*time.Second, func(f protocol.Frame) bool {
		if f.Type != protocol.MsgFsResult {
			return false
		}
		var r struct {
			ID uint32 `msgpack:"id"`
		}
		_ = f.Decode(&r)
		return r.ID == 2
	})
	var r struct {
		OK   bool   `msgpack:"ok"`
		Data []byte `msgpack:"data"`
	}
	_ = f.Decode(&r)
	if !r.OK || string(r.Data) != "echo hi from run\n" {
		t.Fatalf("read back: %+v", r)
	}

	// Run it on a dynamic channel.
	c.send(20, protocol.MsgRunStart, protocol.RunStart{File: "hello.sh"})
	var stdout strings.Builder
	f = c.until(5*time.Second, func(f protocol.Frame) bool {
		if f.Channel == 20 && f.Type == protocol.MsgRunStdout {
			b, _ := f.Bytes()
			stdout.Write(b)
		}
		return f.Channel == 20 && f.Type == protocol.MsgRunExit
	})
	var ex protocol.RunExit
	_ = f.Decode(&ex)
	if ex.Verdict != protocol.VerdictOK || stdout.String() != "hi from run\n" {
		t.Fatalf("run: %+v stdout=%q", ex, stdout.String())
	}
}

func TestTerminalEchoAndResume(t *testing.T) {
	addr, _ := startAgent(t)
	c := dial(t, addr, "secret")
	c.send(16, protocol.MsgTermOpen, protocol.TermOpen{Cols: 80, Rows: 24})
	f := c.until(3*time.Second, func(f protocol.Frame) bool { return f.Type == protocol.MsgTermOpened })
	var opened protocol.TermOpened
	_ = f.Decode(&opened)

	c.send(16, protocol.MsgTermIn, []byte("echo $((6*7))\r"))
	var out strings.Builder
	var lastSeq uint32
	c.until(3*time.Second, func(f protocol.Frame) bool {
		if f.Type == protocol.MsgTermOut {
			b, _ := f.Bytes()
			out.Write(b)
			lastSeq = f.Seq
		}
		return strings.Contains(out.String(), "42")
	})

	// Disconnect, produce output while detached, reconnect and resume.
	c.conn.Close()
	time.Sleep(100 * time.Millisecond)
	c2 := dial(t, addr, "secret")
	c2.send(17, protocol.MsgTermAttach, protocol.TermAttach{TermID: opened.TermID, LastSeq: lastSeq})
	c2.send(17, protocol.MsgTermIn, []byte("echo resumed-$((1+1))\r"))
	var out2 strings.Builder
	c2.until(3*time.Second, func(f protocol.Frame) bool {
		if f.Type == protocol.MsgTermOut && f.Channel == 17 {
			b, _ := f.Bytes()
			out2.Write(b)
		}
		return strings.Contains(out2.String(), "resumed-2")
	})
	if strings.Contains(out2.String(), "42\r\n") {
		t.Fatal("resume replayed output the client already had")
	}
}
