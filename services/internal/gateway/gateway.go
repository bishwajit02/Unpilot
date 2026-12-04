// Package gateway terminates the browser's session WebSocket and relays
// frames to the sandbox agent (ARCHITECTURE.md §3.3). It is a byte relay:
// it reads only frame headers, never terminal payloads.
package gateway

import (
	"bufio"
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/unpilot/unpilot/packages/protocol/go"
	"github.com/unpilot/unpilot/services/internal/router"
	"github.com/unpilot/unpilot/services/internal/token"
)

type Dialer func(ctx context.Context, addr string) (net.Conn, error)

type Gateway struct {
	Signer         *token.Signer
	Routes         router.Router
	Dial           Dialer
	AllowedOrigins []string // exact origins, e.g. http://localhost:5173
	Log            *slog.Logger
}

const (
	touchEvery   = 30 * time.Second
	dialTimeout  = 10 * time.Second
	maxWSMessage = protocol.MaxFrameSize
)

func (g *Gateway) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /session", g.serveSession)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("ok")) })
	return mux
}

func (g *Gateway) originAllowed(origin string) bool {
	if origin == "" {
		return false
	}
	for _, o := range g.AllowedOrigins {
		if strings.EqualFold(o, origin) {
			return true
		}
	}
	return false
}

func (g *Gateway) serveSession(w http.ResponseWriter, r *http.Request) {
	if !g.originAllowed(r.Header.Get("Origin")) {
		http.Error(w, "origin not allowed", http.StatusForbidden)
		return
	}
	claims, err := g.Signer.VerifyGateway(r.URL.Query().Get("token"))
	if err != nil {
		http.Error(w, "invalid session token", http.StatusUnauthorized)
		return
	}
	// Single use: a leaked URL can't be replayed (§12).
	if ok, err := g.Routes.UseOnce(r.Context(), "jti:"+claims.ID, token.GatewayTTL+time.Minute); err != nil || !ok {
		http.Error(w, "session token already used", http.StatusUnauthorized)
		return
	}
	route, err := g.Routes.Get(r.Context(), claims.SandboxID)
	if err != nil || route.WorkspaceID != claims.WorkspaceID {
		http.Error(w, "sandbox not available", http.StatusServiceUnavailable)
		return
	}

	dctx, cancel := context.WithTimeout(r.Context(), dialTimeout)
	agentConn, err := g.Dial(dctx, route.Addr)
	cancel()
	if err != nil {
		g.Log.Warn("dial agent", "sandbox", route.SandboxID, "err", err)
		http.Error(w, "sandbox unreachable", http.StatusBadGateway)
		return
	}
	defer agentConn.Close()

	auth, _ := protocol.MustNew(protocol.ChannelControl, protocol.MsgAgentAuth, 0, protocol.AgentAuth{
		Token: route.AgentToken, SessionID: claims.SessionID, UserID: claims.Subject,
	}).Marshal()
	if err := protocol.WriteStream(agentConn, auth); err != nil {
		http.Error(w, "sandbox unreachable", http.StatusBadGateway)
		return
	}

	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		OriginPatterns:  originHosts(g.AllowedOrigins),
		CompressionMode: websocket.CompressionDisabled, // latency over bandwidth; payloads are small
	})
	if err != nil {
		return
	}
	ws.SetReadLimit(maxWSMessage + 64)
	defer ws.CloseNow()

	ctx, stop := context.WithCancel(r.Context())
	defer stop()
	_ = g.Routes.SessionDelta(ctx, route.SandboxID, +1)
	defer func() { _ = g.Routes.SessionDelta(context.Background(), route.SandboxID, -1) }()
	go func() {
		t := time.NewTicker(touchEvery)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				_ = g.Routes.Touch(ctx, route.SandboxID)
			}
		}
	}()

	log := g.Log.With("session", claims.SessionID, "sandbox", route.SandboxID)
	log.Info("session open")
	errc := make(chan error, 2)
	go func() { errc <- browserToAgent(ctx, ws, agentConn) }()
	go func() { errc <- agentToBrowser(ctx, agentConn, ws) }()
	err = <-errc
	stop()
	status := websocket.CloseStatus(err)
	if status == -1 && err != nil && !errors.Is(err, context.Canceled) {
		log.Info("session closed", "err", err)
		ws.Close(websocket.StatusGoingAway, "sandbox connection lost")
		return
	}
	log.Info("session closed")
	ws.Close(websocket.StatusNormalClosure, "")
}

func originHosts(origins []string) []string {
	var out []string
	for _, o := range origins {
		if u, err := url.Parse(o); err == nil && u.Host != "" {
			out = append(out, u.Host)
		}
	}
	return out
}

func browserToAgent(ctx context.Context, ws *websocket.Conn, agent net.Conn) error {
	w := bufio.NewWriterSize(agent, 64<<10)
	for {
		typ, msg, err := ws.Read(ctx)
		if err != nil {
			return err
		}
		if typ != websocket.MessageBinary {
			continue
		}
		_, mtype, _, err := protocol.PeekHeader(msg)
		if err != nil {
			continue // drop malformed frames; the agent would reject them anyway
		}
		if mtype == protocol.MsgAgentAuth {
			continue // only the gateway may authenticate to the agent
		}
		if err := protocol.WriteStream(w, msg); err != nil {
			return err
		}
		if err := w.Flush(); err != nil {
			return err
		}
	}
}

func agentToBrowser(ctx context.Context, agent net.Conn, ws *websocket.Conn) error {
	r := bufio.NewReaderSize(agent, 64<<10)
	for {
		msg, err := protocol.ReadStream(r)
		if err != nil {
			return err
		}
		if err := ws.Write(ctx, websocket.MessageBinary, msg); err != nil {
			return err
		}
	}
}
