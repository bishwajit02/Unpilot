package gateway

import (
	"bufio"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/unpilot/unpilot/packages/protocol/go"
	"github.com/unpilot/unpilot/services/internal/router"
	"github.com/unpilot/unpilot/services/internal/token"
)

const secret = "0123456789abcdef0123456789abcdef"

// fakeAgent records frames and echoes term.in back as term.out.
func fakeAgent(t *testing.T) (net.Conn, chan protocol.Frame) {
	a, b := net.Pipe()
	got := make(chan protocol.Frame, 16)
	go func() {
		r := bufio.NewReader(b)
		for {
			msg, err := protocol.ReadStream(r)
			if err != nil {
				return
			}
			f, _ := protocol.Unmarshal(msg)
			got <- f
			if f.Type == protocol.MsgTermIn {
				p, _ := f.Bytes()
				out, _ := protocol.MustNew(f.Channel, protocol.MsgTermOut, 1, p).Marshal()
				_ = protocol.WriteStream(b, out)
			}
		}
	}()
	t.Cleanup(func() { a.Close(); b.Close() })
	return a, got
}

func setup(t *testing.T) (*httptest.Server, *token.Signer, chan protocol.Frame) {
	signer, _ := token.NewSigner(secret)
	routes := router.NewMemory()
	_ = routes.Put(context.Background(), router.Route{SandboxID: "sb1", WorkspaceID: "w1", Addr: "fake://", AgentToken: "agent-secret"})
	conn, got := fakeAgent(t)
	g := &Gateway{
		Signer: signer, Routes: routes,
		Dial: func(context.Context, string) (net.Conn, error) { return conn, nil },
		Log:  slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	srv := httptest.NewServer(g.Handler())
	g.AllowedOrigins = []string{srv.URL}
	t.Cleanup(srv.Close)
	return srv, signer, got
}

func wsURL(srv *httptest.Server, tok string) string {
	return "ws" + strings.TrimPrefix(srv.URL, "http") + "/session?token=" + tok
}

func TestRelayAndAuthInjection(t *testing.T) {
	srv, signer, got := setup(t)
	tok, _, _ := signer.IssueGateway("u1", "w1", "sb1", "s1")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, wsURL(srv, tok), &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {srv.URL}}})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()

	first := <-got
	var auth protocol.AgentAuth
	_ = first.Decode(&auth)
	if first.Type != protocol.MsgAgentAuth || auth.Token != "agent-secret" || auth.UserID != "u1" {
		t.Fatalf("first frame to agent: %+v %+v", first, auth)
	}

	// A browser-sent agent.auth must be dropped; term.in must pass.
	forged, _ := protocol.MustNew(0, protocol.MsgAgentAuth, 1, protocol.AgentAuth{Token: "x"}).Marshal()
	_ = ws.Write(ctx, websocket.MessageBinary, forged)
	in, _ := protocol.MustNew(16, protocol.MsgTermIn, 2, []byte("ls\r")).Marshal()
	_ = ws.Write(ctx, websocket.MessageBinary, in)

	f := <-got
	if f.Type != protocol.MsgTermIn {
		t.Fatalf("expected term.in to reach the agent next, got %s", f.Name())
	}
	_, msg, err := ws.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	out, _ := protocol.Unmarshal(msg)
	if b, _ := out.Bytes(); out.Type != protocol.MsgTermOut || string(b) != "ls\r" {
		t.Fatalf("echo: %s %q", out.Name(), b)
	}
}

func TestRejectsReplayAndBadOrigin(t *testing.T) {
	srv, signer, _ := setup(t)
	tok, _, _ := signer.IssueGateway("u1", "w1", "sb1", "s1")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if _, _, err := websocket.Dial(ctx, wsURL(srv, tok), &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {"https://evil.example"}}}); err == nil {
		t.Fatal("foreign origin must be rejected")
	}
	ws, _, err := websocket.Dial(ctx, wsURL(srv, tok), &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {srv.URL}}})
	if err != nil {
		t.Fatal(err)
	}
	ws.CloseNow()
	if _, _, err := websocket.Dial(ctx, wsURL(srv, tok), &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {srv.URL}}}); err == nil {
		t.Fatal("token reuse must be rejected")
	}
}

func TestRejectsTokenForOtherWorkspace(t *testing.T) {
	srv, signer, _ := setup(t)
	tok, _, _ := signer.IssueGateway("u1", "w-other", "sb1", "s1")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, _, err := websocket.Dial(ctx, wsURL(srv, tok), &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {srv.URL}}}); err == nil {
		t.Fatal("token bound to another workspace must be rejected")
	}
}
