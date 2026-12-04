package egress

import (
	"bufio"
	"context"
	"crypto/tls"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
)

func rules(t *testing.T, s string) *Rules {
	t.Helper()
	r, err := ParseRules(strings.NewReader(s))
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestRepoListsBlockAIAndAllowRegistries(t *testing.T) {
	allow, err := LoadRules("../../../infra/egress/allowlist.txt")
	if err != nil {
		t.Fatal(err)
	}
	block, err := LoadRules("../../../infra/egress/ai-blocklist.txt")
	if err != nil {
		t.Fatal(err)
	}
	p := &Proxy{Allow: allow, Block: block}
	for _, h := range []string{"pypi.org", "files.pythonhosted.org", "registry.npmjs.org", "github.com", "deb.debian.org"} {
		if why := p.Decide(h, 443); why != "" {
			t.Errorf("%s should be allowed: %s", h, why)
		}
	}
	for _, h := range []string{
		"api.openai.com", "openai.com", "api.anthropic.com", "claude.ai", "generativelanguage.googleapis.com",
		"api.githubcopilot.com", "huggingface.co", "api.github.com", "example.com", "169.254.169.254",
	} {
		if why := p.Decide(h, 443); why == "" {
			t.Errorf("%s must be refused", h)
		}
	}
}

func TestBlocklistWinsOverAllowlist(t *testing.T) {
	p := &Proxy{Allow: rules(t, "*.example.com\n"), Block: rules(t, "ai.example.com # model API\n")}
	if p.Decide("pkg.example.com", 443) != "" || p.Decide("example.com", 443) != "" {
		t.Fatal("wildcard should cover apex and subdomains")
	}
	if p.Decide("AI.Example.com.", 443) == "" {
		t.Fatal("blocklist must win, case- and trailing-dot-insensitive")
	}
	if p.Decide("pkg.example.com", 22) == "" {
		t.Fatal("only 80/443")
	}
	if p.Decide("notexample.com", 443) == "" {
		t.Fatal("suffix match must respect the dot")
	}
}

func proxyClient(t *testing.T, p *Proxy) *http.Client {
	srv := httptest.NewServer(p)
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	return &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(u)}}
}

func TestForwardHTTPAllowedAndDenied(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Proxy-Connection") != "" {
			t.Error("hop-by-hop header forwarded")
		}
		_, _ = w.Write([]byte("pkg " + r.URL.Path))
	}))
	defer up.Close()
	p := &Proxy{Allow: rules(t, "deb.debian.org"), Block: rules(t, ""), Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	p.init()
	// Route the allowed host's port 80 to the local upstream.
	p.transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, up.Listener.Addr().String())
	}
	c := proxyClient(t, p)
	resp, err := c.Get("http://deb.debian.org/debian/dists/trixie/Release")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || string(body) != "pkg /debian/dists/trixie/Release" {
		t.Fatalf("allowed: %d %q", resp.StatusCode, body)
	}
	for _, target := range []string{"http://example.com/", "http://deb.debian.org:8080/"} {
		resp, err := c.Get(target)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("%s: status %d, want 403", target, resp.StatusCode)
		}
	}
}

func TestConnectDeniedHost(t *testing.T) {
	p := &Proxy{Allow: rules(t, "pypi.org\n"), Block: rules(t, "*.openai.com\n"), Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	c := proxyClient(t, p)
	for _, target := range []string{"https://api.openai.com/v1/models", "https://example.com/"} {
		_, err := c.Get(target)
		if err == nil || !strings.Contains(err.Error(), "Forbidden") {
			t.Errorf("%s: want proxy 403, got %v", target, err)
		}
	}
}

func TestConnectRefusesPrivateAddress(t *testing.T) {
	// "localhost" is allowlisted but resolves to loopback: the dial check
	// must refuse it (DNS rebinding / metadata protection).
	p := &Proxy{Allow: rules(t, "localhost\n"), Block: rules(t, ""), Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	srv := httptest.NewServer(p)
	defer srv.Close()
	conn, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_, _ = conn.Write([]byte("CONNECT localhost:443 HTTP/1.1\r\nHost: localhost:443\r\n\r\n"))
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("status %d, want 502", resp.StatusCode)
	}
}

func TestConnectTunnelsAllowedHost(t *testing.T) {
	if os.Getenv("UNPILOT_EGRESS_NET_TEST") == "" {
		t.Skip("set UNPILOT_EGRESS_NET_TEST=1 to tunnel to pypi.org over the internet")
	}
	p := &Proxy{Allow: rules(t, "pypi.org\n"), Block: rules(t, ""), Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	c := proxyClient(t, p)
	c.Transport.(*http.Transport).TLSClientConfig = &tls.Config{}
	resp, err := c.Get("https://pypi.org/simple/pip/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("status %d", resp.StatusCode)
	}
}
