// Package sandbox contains the isolation runtimes behind one interface
// (ARCHITECTURE.md §3.4, ADR-002) and the dialer the gateway uses to reach
// an agent.
package sandbox

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// Dial connects to an agent at addr:
//
//	docker-exec://<container>  stdio bridge via `docker exec -i` (dev; no ports, works with --network none)
//	unix:///path               agent socket (gVisor on Linux hosts)
//	tcp://host:port            node daemon / vsock proxy (Firecracker)
func Dial(ctx context.Context, addr string) (net.Conn, error) {
	switch {
	case strings.HasPrefix(addr, "docker-exec://"):
		return dialDockerExec(ctx, strings.TrimPrefix(addr, "docker-exec://"))
	case strings.HasPrefix(addr, "unix://"):
		var d net.Dialer
		return d.DialContext(ctx, "unix", strings.TrimPrefix(addr, "unix://"))
	case strings.HasPrefix(addr, "tcp://"):
		var d net.Dialer
		return d.DialContext(ctx, "tcp", strings.TrimPrefix(addr, "tcp://"))
	default:
		return nil, fmt.Errorf("sandbox: unsupported agent address %q", addr)
	}
}

// execConn adapts a `docker exec -i … bridge` process to net.Conn.
type execConn struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.ReadCloser
	once   sync.Once
}

func dialDockerExec(ctx context.Context, container string) (net.Conn, error) {
	if container == "" || strings.ContainsAny(container, " \t\n") {
		return nil, errors.New("sandbox: bad container name")
	}
	// Not CommandContext: the connection outlives the dial context.
	cmd := exec.Command(dockerBin(), "exec", "-i", container, "/usr/local/bin/unpilot-agent", "bridge")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	var stderr strings.Builder
	cmd.Stderr = &limitedWriter{w: &stderr, n: 4096}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("sandbox: docker exec: %w", err)
	}
	c := &execConn{cmd: cmd, stdin: stdin, stdout: stdout}
	// Fail fast if the bridge exits immediately (container gone, agent down).
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	select {
	case err := <-exited:
		return nil, fmt.Errorf("sandbox: bridge exited: %v %s", err, strings.TrimSpace(stderr.String()))
	case <-time.After(150 * time.Millisecond):
	case <-ctx.Done():
		c.Close()
		return nil, ctx.Err()
	}
	go func() { <-exited; c.Close() }()
	return c, nil
}

func (c *execConn) Read(p []byte) (int, error)  { return c.stdout.Read(p) }
func (c *execConn) Write(p []byte) (int, error) { return c.stdin.Write(p) }
func (c *execConn) Close() error {
	c.once.Do(func() {
		_ = c.stdin.Close()
		if c.cmd.Process != nil {
			_ = c.cmd.Process.Kill()
		}
	})
	return nil
}
func (c *execConn) LocalAddr() net.Addr              { return execAddr{} }
func (c *execConn) RemoteAddr() net.Addr             { return execAddr{} }
func (c *execConn) SetDeadline(time.Time) error      { return nil }
func (c *execConn) SetReadDeadline(time.Time) error  { return nil }
func (c *execConn) SetWriteDeadline(time.Time) error { return nil }

type execAddr struct{}

func (execAddr) Network() string { return "docker-exec" }
func (execAddr) String() string  { return "docker-exec" }

type limitedWriter struct {
	mu sync.Mutex
	w  io.Writer
	n  int
}

func (l *limitedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.n > 0 {
		k := min(len(p), l.n)
		_, _ = l.w.Write(p[:k])
		l.n -= k
	}
	return len(p), nil
}
