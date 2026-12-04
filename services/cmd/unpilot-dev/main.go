// Command unpilot-dev runs api, gateway and orchestrator in one process for
// local development. It defaults to in-memory store and router, so the only
// dependency is Docker. Set DATABASE_URL / REDIS_URL to use the real
// backends (same code paths as the standalone binaries).
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/unpilot/unpilot/services/internal/api"
	"github.com/unpilot/unpilot/services/internal/config"
	"github.com/unpilot/unpilot/services/internal/gateway"
	"github.com/unpilot/unpilot/services/internal/sandbox"
	"github.com/unpilot/unpilot/services/internal/token"
	"github.com/unpilot/unpilot/services/internal/wire"
)

func main() {
	log := config.Logger("unpilot-dev")
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if os.Getenv("UNPILOT_DEV_LOGIN") == "" {
		_ = os.Setenv("UNPILOT_DEV_LOGIN", "true")
	}
	signer, err := token.NewSigner(config.Secret(log))
	if err != nil {
		log.Error("secret", "err", err)
		os.Exit(2)
	}
	st, err := wire.Store(ctx, log)
	if err != nil {
		log.Error("store", "err", err)
		os.Exit(1)
	}
	defer st.Close()
	routes, err := wire.Router(ctx, log)
	if err != nil {
		log.Error("router", "err", err)
		os.Exit(1)
	}
	rt, err := wire.Runtime(log)
	if err != nil {
		log.Error("runtime", "err", err)
		os.Exit(2)
	}
	orch := wire.Orchestrator(rt, routes, log)
	go orch.Run(ctx)

	cfg, err := wire.APIConfig(log, true)
	if err != nil {
		log.Error("config", "err", err)
		os.Exit(2)
	}
	publicURL := cfg.PublicURL
	a := api.New(cfg, st, orch, signer, log.With("svc", "api"))
	g := &gateway.Gateway{
		Signer: signer, Routes: routes, Dial: sandbox.Dial,
		AllowedOrigins: config.List("UNPILOT_ALLOWED_ORIGINS", []string{publicURL}),
		Log:            log.With("svc", "gateway"),
	}

	errc := make(chan error, 2)
	go func() {
		errc <- wire.Serve(ctx, log.With("svc", "api"), config.Str("API_ADDR", "127.0.0.1:8080"), a.Handler())
	}()
	go func() {
		errc <- wire.Serve(ctx, log.With("svc", "gateway"), config.Str("GATEWAY_ADDR", "127.0.0.1:8081"), g.Handler())
	}()
	if err := <-errc; err != nil {
		log.Error("serve", "err", err)
		os.Exit(1)
	}
}
