// Command unpilot-smoke drives a running Unpilot stack end to end through
// the public API and gateway, like a browser would: dev login → workspace →
// session → WebSocket → fs, runs (Python/JS/C++), terminal, and an egress
// check that AI endpoints are unreachable from the sandbox.
//
//	go run ./cmd/unpilot-smoke -api http://127.0.0.1:8080 -gw ws://127.0.0.1:8081/session
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"os"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/unpilot/unpilot/packages/protocol/go"
)

var (
	apiURL = flag.String("api", "http://127.0.0.1:8080", "API base URL")
	gwURL  = flag.String("gw", "ws://127.0.0.1:8081/session", "gateway session URL")
	origin = flag.String("origin", "http://localhost:5173", "Origin header (must be allowed by the gateway)")
)

type client struct {
	http *http.Client
}

func (c *client) call(method, path string, body any, out any) error {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, *apiURL+path, rd)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Origin", *origin)
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return fmt.Errorf("%s %s: %s %s", method, path, resp.Status, raw)
	}
	if out != nil {
		return json.Unmarshal(raw, out)
	}
	return nil
}

type sess struct {
	ws  *websocket.Conn
	ctx context.Context
	seq uint32
}

func (s *sess) send(ch uint16, typ uint8, v any) {
	s.seq++
	b, _ := protocol.MustNew(ch, typ, s.seq, v).Marshal()
	if err := s.ws.Write(s.ctx, websocket.MessageBinary, b); err != nil {
		fail("ws write: %v", err)
	}
}

func (s *sess) until(timeout time.Duration, pred func(protocol.Frame) bool) protocol.Frame {
	ctx, cancel := context.WithTimeout(s.ctx, timeout)
	defer cancel()
	for {
		_, b, err := s.ws.Read(ctx)
		if err != nil {
			fail("ws read: %v", err)
		}
		f, err := protocol.Unmarshal(b)
		if err != nil {
			fail("bad frame: %v", err)
		}
		if f.Type == protocol.MsgError {
			var e protocol.Error
			_ = f.Decode(&e)
			fail("agent error on channel %d: %s: %s", f.Channel, e.Code, e.Message)
		}
		if pred(f) {
			return f
		}
	}
}

var nextCh uint16 = 100

func (s *sess) run(file, stdin string) (protocol.RunExit, string, string, time.Duration) {
	nextCh++
	ch := nextCh
	start := time.Now()
	s.send(ch, protocol.MsgRunStart, protocol.RunStart{File: file, Stdin: []byte(stdin)})
	var out, errb strings.Builder
	f := s.until(60*time.Second, func(f protocol.Frame) bool {
		if f.Channel != ch {
			return false
		}
		switch f.Type {
		case protocol.MsgRunStdout:
			b, _ := f.Bytes()
			out.Write(b)
		case protocol.MsgRunStderr:
			b, _ := f.Bytes()
			errb.Write(b)
		}
		return f.Type == protocol.MsgRunExit
	})
	var ex protocol.RunExit
	_ = f.Decode(&ex)
	return ex, out.String(), errb.String(), time.Since(start)
}

func (s *sess) write(path, content string) {
	s.seq++
	id := s.seq
	s.send(protocol.ChannelFS, protocol.MsgFsWrite, protocol.FSRequest{ID: id, Path: path, Content: []byte(content)})
	s.until(5*time.Second, func(f protocol.Frame) bool {
		if f.Type != protocol.MsgFsResult {
			return false
		}
		var r protocol.Result
		_ = f.Decode(&r)
		if r.ID == id && !r.OK {
			fail("fs.write %s: %s", path, r.Error)
		}
		return r.ID == id
	})
}

func fail(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "FAIL: "+format+"\n", args...)
	os.Exit(1)
}

func ok(format string, args ...any) { fmt.Printf("  ok  "+format+"\n", args...) }

func main() {
	flag.Parse()
	jar, _ := cookiejar.New(nil)
	c := &client{http: &http.Client{Jar: jar, Timeout: 90 * time.Second}}

	fmt.Println("== API")
	if err := c.call("POST", "/auth/dev", map[string]string{"name": "smoke"}, nil); err != nil {
		fail("%v", err)
	}
	var ws struct{ ID string }
	if err := c.call("POST", "/workspaces", map[string]string{"name": "smoke-" + time.Now().Format("150405"), "template": "cpp"}, &ws); err != nil {
		fail("%v", err)
	}
	ok("workspace %s", ws.ID)
	t0 := time.Now()
	var ticket struct {
		Token     string `json:"token"`
		SandboxID string `json:"sandbox_id"`
		Runtime   string `json:"runtime"`
	}
	if err := c.call("POST", "/workspaces/"+ws.ID+"/sessions", nil, &ticket); err != nil {
		fail("%v", err)
	}
	ok("sandbox %s (%s) ready in %s", ticket.SandboxID, ticket.Runtime, time.Since(t0).Round(time.Millisecond))

	fmt.Println("== Gateway")
	ctx := context.Background()
	conn, _, err := websocket.Dial(ctx, *gwURL+"?token="+ticket.Token, &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {*origin}}})
	if err != nil {
		fail("ws dial: %v", err)
	}
	conn.SetReadLimit(protocol.MaxFrameSize)
	defer conn.CloseNow()
	s := &sess{ws: conn, ctx: ctx}
	s.send(protocol.ChannelControl, protocol.MsgHello, protocol.Hello{Client: "smoke", Protocol: protocol.ProtocolVersion})
	s.until(5*time.Second, func(f protocol.Frame) bool { return f.Type == protocol.MsgWelcome })
	ok("welcome")

	s.send(protocol.ChannelFS, protocol.MsgFsList, protocol.FSRequest{ID: 9000, Recursive: true})
	f := s.until(5*time.Second, func(f protocol.Frame) bool { return f.Type == protocol.MsgFsResult })
	var list struct {
		Data []protocol.FSEntry `msgpack:"data"`
	}
	_ = f.Decode(&list)
	var names []string
	for _, e := range list.Data {
		names = append(names, e.Path)
	}
	if !strings.Contains(strings.Join(names, ","), "main.cpp") {
		fail("template not seeded: %v", names)
	}
	ok("template seeded: %s", strings.Join(names, ", "))

	fmt.Println("== Runs (client-observed latency)")
	ex, out, stderr, d := s.run("main.cpp", "3\n1 2 3\n")
	if ex.Verdict != "OK" || strings.TrimSpace(out) != "6" {
		fail("c++ run: %+v %q %q", ex, out, stderr)
	}
	ok("C++ compile+run   %6s  (compile %dms, run wall %dms)", d.Round(time.Millisecond), ex.CompileMs, ex.WallMs)
	ex, _, _, d = s.run("main.cpp", "1\n41\n")
	if !ex.Cached {
		fail("second C++ run was not served from the binary cache")
	}
	ok("C++ cached re-run %6s  (cached=%v)", d.Round(time.Millisecond), ex.Cached)

	s.write("hello.py", "print('hello from python')\n")
	ex, out, stderr, d = s.run("hello.py", "")
	if ex.Verdict != "OK" || !strings.Contains(out, "hello from python") {
		fail("python: %+v %q %q", ex, out, stderr)
	}
	ok("Python hello      %6s", d.Round(time.Millisecond))

	s.write("hello.js", "console.log('hello from node')\n")
	ex, out, stderr, d = s.run("hello.js", "")
	if ex.Verdict != "OK" || !strings.Contains(out, "hello from node") {
		fail("node: %+v %q %q", ex, out, stderr)
	}
	ok("Node hello        %6s", d.Round(time.Millisecond))

	fmt.Println("== Terminal")
	s.send(16, protocol.MsgTermOpen, protocol.TermOpen{Cols: 100, Rows: 30})
	s.until(5*time.Second, func(f protocol.Frame) bool { return f.Type == protocol.MsgTermOpened })
	start := time.Now()
	s.send(16, protocol.MsgTermIn, []byte("echo smoke-$((40+2))\r"))
	var term strings.Builder
	s.until(5*time.Second, func(f protocol.Frame) bool {
		if f.Type == protocol.MsgTermOut {
			b, _ := f.Bytes()
			term.Write(b)
		}
		return strings.Contains(term.String(), "smoke-42")
	})
	ok("bash PTY echo round trip %s", time.Since(start).Round(time.Millisecond))

	fmt.Println("== Egress (AI endpoints must be unreachable)")
	s.write("egress.sh", `for h in api.openai.com api.anthropic.com generativelanguage.googleapis.com pypi.org; do
  if curl -sS -o /dev/null --max-time 4 "https://$h" 2>/dev/null; then echo "REACHABLE $h"; else echo "blocked $h"; fi
done
`)
	_, out, _, _ = s.run("egress.sh", "")
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if strings.HasPrefix(line, "REACHABLE api.") || strings.HasPrefix(line, "REACHABLE generativelanguage") {
			fail("AI endpoint reachable from sandbox: %s", line)
		}
		ok("%s", line)
	}

	fmt.Println("PASS")
	if os.Getenv("SMOKE_KEEP") == "" {
		_ = c.call("DELETE", "/workspaces/"+ws.ID, nil, nil)
	}
}
