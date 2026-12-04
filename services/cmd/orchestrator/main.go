// Command orchestrator manages sandbox lifecycle (ARCHITECTURE.md §3.4).
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/unpilot/unpilot/services/internal/config"
	"github.com/unpilot/unpilot/services/internal/orchestrator"
	"github.com/unpilot/unpilot/services/internal/wire"
)

func main() {
	log := config.Logger("orchestrator")
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	secret := config.Str("UNPILOT_INTERNAL_SECRET", config.Secret(log))
	if len(secret) < 32 {
		log.Error("UNPILOT_INTERNAL_SECRET (or UNPILOT_SECRET) must be at least 32 bytes")
		os.Exit(2)
	}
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
	o := wire.Orchestrator(rt, routes, log)
	go o.Run(ctx)
	if err := wire.Serve(ctx, log, config.Str("ORCHESTRATOR_ADDR", "127.0.0.1:8082"), orchestrator.Handler(o, secret)); err != nil {
		log.Error("serve", "err", err)
		os.Exit(1)
	}
}
