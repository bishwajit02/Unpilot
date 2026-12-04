// Command api serves the REST API (ARCHITECTURE.md §3.2).
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/unpilot/unpilot/services/internal/api"
	"github.com/unpilot/unpilot/services/internal/config"
	"github.com/unpilot/unpilot/services/internal/orchestrator"
	"github.com/unpilot/unpilot/services/internal/token"
	"github.com/unpilot/unpilot/services/internal/wire"
)

func main() {
	log := config.Logger("api")
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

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
	orch := orchestrator.NewClient(
		config.Str("ORCHESTRATOR_URL", "http://localhost:8082"),
		config.Str("UNPILOT_INTERNAL_SECRET", config.Secret(log)),
	)
	cfg, err := wire.APIConfig(log, false)
	if err != nil {
		log.Error("config", "err", err)
		os.Exit(2)
	}
	a := api.New(cfg, st, orch, signer, log)
	if err := wire.Serve(ctx, log, config.Str("API_ADDR", ":8080"), a.Handler()); err != nil {
		log.Error("serve", "err", err)
		os.Exit(1)
	}
}
