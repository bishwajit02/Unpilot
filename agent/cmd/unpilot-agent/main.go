// Command unpilot-agent runs inside every sandbox. It is the only process
// the gateway talks to: PTYs, files, runs and (later) LSP bridging.
package main

import (
	"context"
	"flag"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/unpilot/unpilot/agent/internal/fsvc"
	"github.com/unpilot/unpilot/agent/internal/ports"
	"github.com/unpilot/unpilot/agent/internal/runner"
	"github.com/unpilot/unpilot/agent/internal/session"
	"github.com/unpilot/unpilot/agent/internal/term"
)

var version = "dev"

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

const defaultListen = "unix:///run/unpilot/agent.sock"

func main() {
	if isBridge(os.Args) {
		os.Exit(runBridge(env("UNPILOT_AGENT_LISTEN", defaultListen)))
	}
	listen := flag.String("listen", env("UNPILOT_AGENT_LISTEN", defaultListen), "unix:///path or tcp://host:port")
	root := flag.String("workspace", env("UNPILOT_WORKSPACE", "/workspace"), "workspace root")
	cache := flag.String("cache", env("UNPILOT_CACHE_DIR", "/var/cache/unpilot"), "build cache dir")
	flag.Parse()

	log := slog.New(slog.NewJSONHandler(os.Stderr, nil)).With("svc", "agent")
	token := os.Getenv("UNPILOT_AGENT_TOKEN")
	if token == "" {
		log.Error("UNPILOT_AGENT_TOKEN is required")
		os.Exit(2)
	}
	// Don't leak the token to user processes (terminals and runs inherit env).
	_ = os.Unsetenv("UNPILOT_AGENT_TOKEN")

	fs, err := fsvc.New(*root)
	if err != nil {
		log.Error("workspace", "err", err)
		os.Exit(1)
	}
	if tpl := os.Getenv("UNPILOT_TEMPLATE"); tpl != "" {
		seeded, err := fs.Seed(env("UNPILOT_TEMPLATES_DIR", "/usr/share/unpilot/templates"), tpl)
		if err != nil {
			log.Warn("seed workspace", "template", tpl, "err", err)
		} else if seeded {
			log.Info("seeded workspace", "template", tpl)
		}
	}
	if err := os.MkdirAll(filepath.Join(*cache, "bin"), 0o755); err != nil {
		log.Warn("cache dir", "err", err)
	}
	terms := term.NewManager(term.Options{Dir: fs.Root})
	planner := runner.NewPlanner(fs.Root, *cache)
	agent := session.NewAgent(session.Config{
		SandboxID: env("UNPILOT_SANDBOX_ID", "local"),
		Token:     token,
		Version:   version,
	}, fs, terms, planner, log)

	w, err := fs.Watch(agent.FSChanged)
	if err != nil {
		log.Warn("fs watch unavailable", "err", err)
	} else {
		defer w.Close()
	}

	network, addr, ownPort := parseListen(*listen)
	if network == "unix" {
		_ = os.Remove(addr)
		_ = os.MkdirAll(filepath.Dir(addr), 0o755)
	}
	l, err := net.Listen(network, addr)
	if err != nil {
		log.Error("listen", "addr", *listen, "err", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	ignore := map[int]bool{}
	if ownPort > 0 {
		ignore[ownPort] = true
	}
	go ports.Watch(ctx, time.Second, ignore, agent.PortsChanged)

	log.Info("agent listening", "addr", *listen, "workspace", fs.Root, "version", version)
	go func() {
		<-ctx.Done()
		_ = l.Close()
	}()
	_ = agent.Serve(l)
	terms.CloseAll()
	log.Info("agent stopped")
}

func parseListen(s string) (network, addr string, port int) {
	switch {
	case strings.HasPrefix(s, "unix://"):
		return "unix", strings.TrimPrefix(s, "unix://"), 0
	case strings.HasPrefix(s, "tcp://"):
		addr = strings.TrimPrefix(s, "tcp://")
	default:
		addr = s
	}
	if _, p, err := net.SplitHostPort(addr); err == nil {
		port, _ = strconv.Atoi(p)
	}
	return "tcp", addr, port
}
