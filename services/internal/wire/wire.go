// Package wire builds services from environment configuration so the
// standalone binaries and the all-in-one dev binary share one code path.
package wire

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/unpilot/unpilot/services/internal/api"
	"github.com/unpilot/unpilot/services/internal/config"
	"github.com/unpilot/unpilot/services/internal/orchestrator"
	"github.com/unpilot/unpilot/services/internal/router"
	"github.com/unpilot/unpilot/services/internal/sandbox"
	"github.com/unpilot/unpilot/services/internal/store"
	"github.com/unpilot/unpilot/services/internal/token"
)

func Router(ctx context.Context, log *slog.Logger) (router.Router, error) {
	url := config.Str("REDIS_URL", "")
	if url == "" || url == "memory" {
		log.Info("router: in-memory (single process only)")
		return router.NewMemory(), nil
	}
	r, err := router.NewRedis(url)
	if err != nil {
		return nil, err
	}
	if err := r.Ping(ctx); err != nil {
		return nil, fmt.Errorf("redis %s: %w", url, err)
	}
	return r, nil
}

func Store(ctx context.Context, log *slog.Logger) (store.Store, error) {
	dsn := config.Str("DATABASE_URL", "")
	if dsn == "" || dsn == "memory" {
		log.Warn("store: in-memory — users and workspaces are lost on restart")
		return store.NewMemory(token.RandomID), nil
	}
	return store.NewPostgres(ctx, dsn, token.RandomID)
}

func Runtime(log *slog.Logger) (sandbox.Runtime, error) {
	switch rt := config.Str("SANDBOX_RUNTIME", "gvisor"); rt {
	case "gvisor":
		return &sandbox.Docker{OCIRuntime: "runsc", Node: config.Str("UNPILOT_NODE_ID", "local")}, nil
	case "docker":
		log.Warn("SANDBOX_RUNTIME=docker: plain runc containers are NOT a safe boundary for untrusted code; use gvisor outside local development")
		return &sandbox.Docker{Node: config.Str("UNPILOT_NODE_ID", "local")}, nil
	case "firecracker":
		return nil, fmt.Errorf("firecracker runtime arrives in phase 8")
	default:
		return nil, fmt.Errorf("unknown SANDBOX_RUNTIME %q", rt)
	}
}

func Orchestrator(rt sandbox.Runtime, routes router.Router, log *slog.Logger) *orchestrator.Orchestrator {
	network := config.Str("SANDBOX_NETWORK", "none")
	proxy := config.Str("SANDBOX_PROXY_URL", "")
	if network != "none" && proxy == "" {
		log.Warn("SANDBOX_NETWORK is set but SANDBOX_PROXY_URL is empty: sandboxes get whatever egress that Docker network allows. Use the internal unpilot-egress network with the egress proxy (infra/compose/prod.yml)", "network", network)
	}
	return orchestrator.New(orchestrator.Config{
		Node:        config.Str("UNPILOT_NODE_ID", "local"),
		Image:       config.Str("SANDBOX_IMAGE", "unpilot/sandbox:dev"),
		CPUs:        config.Float("SANDBOX_CPU", 2),
		MemMB:       config.Int("SANDBOX_MEM_MB", 2048),
		PIDs:        config.Int("SANDBOX_PIDS", 512),
		DiskGB:      config.Int("SANDBOX_DISK_GB", 10),
		IdleTimeout: config.Duration("SANDBOX_IDLE_TIMEOUT", 20*time.Minute),
		Network:     network,
		ProxyURL:    proxy,

		MaxSandboxes:        config.Int("MAX_SANDBOXES", 0),
		MaxSandboxesPerUser: config.Int("MAX_SANDBOXES_PER_USER", 1),
	}, rt, routes, log)
}

// APIConfig reads the api service's configuration. It refuses dev login on
// a public URL unless UNPILOT_DEV_LOGIN_UNSAFE=true: dev login lets anyone
// sign in as anyone.
func APIConfig(log *slog.Logger, devDefault bool) (api.Config, error) {
	cfg := api.Config{
		PublicURL:          strings.TrimRight(config.Str("UNPILOT_PUBLIC_URL", "http://localhost:5173"), "/"),
		GatewayURL:         config.Str("UNPILOT_GATEWAY_URL", "/gw/session"),
		DevLogin:           config.Bool("UNPILOT_DEV_LOGIN", devDefault),
		PastePolicyDefault: config.Str("PASTE_POLICY", "log"),
		OAuth: map[string]api.OAuthProvider{
			"github": {ClientID: config.Str("GITHUB_CLIENT_ID", ""), ClientSecret: config.Str("GITHUB_CLIENT_SECRET", "")},
			"google": {ClientID: config.Str("GOOGLE_CLIENT_ID", ""), ClientSecret: config.Str("GOOGLE_CLIENT_SECRET", "")},
		},
		AllowedUsers:         config.List("UNPILOT_ALLOWED_USERS", nil),
		MaxWorkspacesPerUser: config.Int("MAX_WORKSPACES_PER_USER", 10),
		SessionsPerHour:      config.Int("SESSIONS_PER_HOUR", 60),
	}
	if cfg.DevLogin && !isLocal(cfg.PublicURL) {
		if !config.Bool("UNPILOT_DEV_LOGIN_UNSAFE", false) {
			return cfg, fmt.Errorf("UNPILOT_DEV_LOGIN=true on public URL %s lets anyone sign in as anyone; set it to false and configure GITHUB_CLIENT_ID/GOOGLE_CLIENT_ID (or UNPILOT_DEV_LOGIN_UNSAFE=true if the site is behind another access gate)", cfg.PublicURL)
		}
		log.Warn("dev login is enabled on a public URL (UNPILOT_DEV_LOGIN_UNSAFE=true)")
	}
	n := 0
	for name, p := range cfg.OAuth {
		if p.ClientID != "" && p.ClientSecret != "" {
			n++
			log.Info("sign-in provider enabled", "provider", name, "callback", cfg.PublicURL+"/api/auth/"+name+"/callback")
		}
	}
	if n == 0 && !cfg.DevLogin {
		log.Warn("no sign-in method configured: set GITHUB_CLIENT_ID/GITHUB_CLIENT_SECRET or GOOGLE_CLIENT_ID/GOOGLE_CLIENT_SECRET")
	}
	if n > 0 && len(cfg.AllowedUsers) == 0 {
		log.Warn("UNPILOT_ALLOWED_USERS is empty: anyone with a GitHub/Google account can sign in and start sandboxes")
	}
	return cfg, nil
}

func isLocal(public string) bool {
	u, err := url.Parse(public)
	if err != nil {
		return false
	}
	h := u.Hostname()
	return h == "localhost" || h == "127.0.0.1" || h == "::1" || strings.HasSuffix(h, ".localhost")
}

// Serve runs an HTTP server until ctx is done.
func Serve(ctx context.Context, log *slog.Logger, addr string, h http.Handler) error {
	srv := &http.Server{Addr: addr, Handler: h, ReadHeaderTimeout: 10 * time.Second}
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	log.Info("listening", "addr", addr)
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return srv.Shutdown(sctx)
	}
}
