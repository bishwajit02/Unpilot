// Package egress is the sandbox egress proxy (ARCHITECTURE.md §6.2,
// layer 2). Sandboxes sit on an internal Docker network with no route out;
// this proxy is the only exit. It is deny-by-default: a host must match
// allowlist.txt, and the AI blocklist is checked again on top so a mistaken
// allowlist entry can never open an AI endpoint. Every dial is also checked
// against private, loopback and metadata address ranges.
package egress

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Rules holds host patterns: "example.com" matches exactly; "*.example.com"
// matches example.com and every subdomain.
type Rules struct {
	exact  map[string]bool
	suffix []string // ".example.com"
}

func ParseRules(r io.Reader) (*Rules, error) {
	rs := &Rules{exact: map[string]bool{}}
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		line := sc.Text()
		if i := strings.IndexByte(line, '#'); i >= 0 {
			line = line[:i]
		}
		line = strings.ToLower(strings.TrimSpace(line))
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "*.") {
			rs.exact[line[2:]] = true
			rs.suffix = append(rs.suffix, line[1:])
		} else {
			rs.exact[line] = true
		}
	}
	return rs, sc.Err()
}

func LoadRules(path string) (*Rules, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return ParseRules(f)
}

func (rs *Rules) Match(host string) bool {
	if rs == nil {
		return false
	}
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if rs.exact[host] {
		return true
	}
	for _, s := range rs.suffix {
		if strings.HasSuffix(host, s) {
			return true
		}
	}
	return false
}

// Proxy is an HTTP forward proxy: CONNECT for HTTPS (port 443 only) and
// absolute-URI requests for plain HTTP (port 80 only, for apt).
type Proxy struct {
	Allow, Block *Rules
	Log          *slog.Logger
	// AllowPrivate permits dialing private/loopback addresses (tests only).
	AllowPrivate bool
	// MaxConnsPerClient caps concurrent tunnels per sandbox IP; 0 = 64.
	MaxConnsPerClient int

	once      sync.Once
	transport *http.Transport
	dialer    *net.Dialer

	mu    sync.Mutex
	conns map[string]int
}

// Decide returns "" if host:port may be reached, or the reason it may not.
func (p *Proxy) Decide(host string, port int) string {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	switch {
	case p.Block.Match(host):
		return "blocked: AI endpoints are unreachable from Unpilot sandboxes"
	case !p.Allow.Match(host):
		return "not on the egress allowlist (package registries and git hosts only)"
	case port != 443 && port != 80:
		return "only ports 80 and 443 are allowed"
	}
	return ""
}

func (p *Proxy) init() {
	p.once.Do(func() {
		p.conns = map[string]int{}
		p.dialer = &net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second, Control: p.checkAddr}
		p.transport = &http.Transport{
			Proxy:                 nil,
			DialContext:           p.dialer.DialContext,
			ForceAttemptHTTP2:     false,
			MaxIdleConns:          64,
			IdleConnTimeout:       60 * time.Second,
			ResponseHeaderTimeout: 60 * time.Second,
		}
	})
}

var blockedPrefixes = func() []netip.Prefix {
	var out []netip.Prefix
	for _, s := range []string{
		"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16",
		"172.16.0.0/12", "192.0.0.0/24", "192.168.0.0/16", "198.18.0.0/15", "224.0.0.0/4", "240.0.0.0/4",
		"::/128", "::1/128", "fc00::/7", "fe80::/10", "ff00::/8", "64:ff9b::/96",
	} {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}()

// checkAddr runs on the resolved address right before connect, so DNS
// rebinding to an internal address is refused too.
func (p *Proxy) checkAddr(_, address string, _ syscall.RawConn) error {
	if p.AllowPrivate {
		return nil
	}
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return err
	}
	ip := ap.Addr().Unmap()
	for _, pre := range blockedPrefixes {
		if pre.Contains(ip) {
			return fmt.Errorf("egress: refusing to connect to non-public address %s", ip)
		}
	}
	return nil
}

func clientIP(r *http.Request) string {
	h, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return h
}

func (p *Proxy) acquire(client string) bool {
	max := p.MaxConnsPerClient
	if max <= 0 {
		max = 64
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.conns[client] >= max {
		return false
	}
	p.conns[client]++
	return true
}

func (p *Proxy) release(client string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.conns[client]--; p.conns[client] <= 0 {
		delete(p.conns, client)
	}
}

func (p *Proxy) deny(w http.ResponseWriter, r *http.Request, host, why string) {
	p.Log.Info("egress denied", "client", clientIP(r), "host", host, "reason", why)
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusForbidden)
	_, _ = fmt.Fprintf(w, "unpilot egress: %s is %s\n", host, why)
}

func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.init()
	if r.Method == http.MethodConnect {
		p.connect(w, r)
		return
	}
	if r.URL.Host == "" { // a direct request to the proxy itself
		if r.URL.Path == "/healthz" {
			_, _ = w.Write([]byte("ok"))
			return
		}
		http.Error(w, "this is the Unpilot egress proxy", http.StatusBadRequest)
		return
	}
	p.forward(w, r)
}

func splitHostPort(hostport string, def int) (string, int, error) {
	host, ps, err := net.SplitHostPort(hostport)
	if err != nil {
		var ae *net.AddrError
		if errors.As(err, &ae) && strings.Contains(ae.Err, "missing port") {
			return hostport, def, nil
		}
		return "", 0, err
	}
	port, err := strconv.Atoi(ps)
	return host, port, err
}

func (p *Proxy) connect(w http.ResponseWriter, r *http.Request) {
	host, port, err := splitHostPort(r.Host, 443)
	if err != nil {
		http.Error(w, "bad CONNECT target", http.StatusBadRequest)
		return
	}
	if port != 443 {
		p.deny(w, r, r.Host, "not reachable: CONNECT is limited to port 443")
		return
	}
	if why := p.Decide(host, port); why != "" {
		p.deny(w, r, host, why)
		return
	}
	client := clientIP(r)
	if !p.acquire(client) {
		http.Error(w, "too many connections", http.StatusTooManyRequests)
		return
	}
	defer p.release(client)

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	up, err := p.dialer.DialContext(ctx, "tcp", net.JoinHostPort(host, "443"))
	cancel()
	if err != nil {
		p.Log.Info("egress dial failed", "client", client, "host", host, "err", err)
		http.Error(w, "unpilot egress: could not reach "+host, http.StatusBadGateway)
		return
	}
	defer up.Close()

	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "hijack unsupported", http.StatusInternalServerError)
		return
	}
	down, buf, err := hj.Hijack()
	if err != nil {
		return
	}
	defer down.Close()
	if _, err := down.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n")); err != nil {
		return
	}
	p.Log.Debug("egress tunnel", "client", client, "host", host)

	done := make(chan struct{}, 2)
	go func() {
		// Bytes the client sent after the CONNECT header, if any.
		if n := buf.Reader.Buffered(); n > 0 {
			b, _ := buf.Reader.Peek(n)
			_, _ = up.Write(b)
		}
		_, _ = io.Copy(up, down)
		if c, ok := up.(*net.TCPConn); ok {
			_ = c.CloseWrite()
		}
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(down, up)
		if c, ok := down.(*net.TCPConn); ok {
			_ = c.CloseWrite()
		}
		done <- struct{}{}
	}()
	<-done
	<-done
}

var hopHeaders = []string{
	"Connection", "Proxy-Connection", "Keep-Alive", "Proxy-Authenticate",
	"Proxy-Authorization", "Te", "Trailer", "Transfer-Encoding", "Upgrade",
}

func (p *Proxy) forward(w http.ResponseWriter, r *http.Request) {
	if r.URL.Scheme != "http" {
		http.Error(w, "only http:// URLs may be forwarded; use CONNECT for https", http.StatusBadRequest)
		return
	}
	host, port, err := splitHostPort(r.URL.Host, 80)
	if err != nil {
		http.Error(w, "bad request target", http.StatusBadRequest)
		return
	}
	if port != 80 {
		p.deny(w, r, r.URL.Host, "not reachable: plain HTTP is limited to port 80")
		return
	}
	if why := p.Decide(host, port); why != "" {
		p.deny(w, r, host, why)
		return
	}
	client := clientIP(r)
	if !p.acquire(client) {
		http.Error(w, "too many connections", http.StatusTooManyRequests)
		return
	}
	defer p.release(client)

	out := r.Clone(r.Context())
	out.RequestURI = ""
	for _, h := range hopHeaders {
		out.Header.Del(h)
	}
	resp, err := p.transport.RoundTrip(out)
	if err != nil {
		p.Log.Info("egress forward failed", "client", client, "host", host, "err", err)
		http.Error(w, "unpilot egress: could not reach "+host, http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	for _, h := range hopHeaders {
		resp.Header.Del(h)
	}
	for k, vs := range resp.Header {
		for _, v := range vs {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}
