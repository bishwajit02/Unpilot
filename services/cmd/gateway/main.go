// Command gateway terminates session WebSockets (ARCHITECTURE.md §3.3).
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/unpilot/unpilot/services/internal/config"
	"github.com/unpilot/unpilot/services/internal/gateway"
	"github.com/unpilot/unpilot/services/internal/sandbox"
	"github.com/unpilot/unpilot/services/internal/token"
	"github.com/unpilot/unpilot/services/internal/wire"
)

func main() {
	log := config.Logger("gateway")
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	signer, err := token.NewSigner(config.Secret(log))
	if err != nil {
		log.Error("secret", "err", err)
		os.Exit(2)
	}
	routes, err := wire.Router(ctx, log)
	if err != nil {
		log.Error("router", "err", err)
		os.Exit(1)
	}
	g := &gateway.Gateway{
		Signer:         signer,
		Routes:         routes,
		Dial:           sandbox.Dial,
		AllowedOrigins: config.List("UNPILOT_ALLOWED_ORIGINS", []string{config.Str("UNPILOT_PUBLIC_URL", "http://localhost:5173")}),
		Log:            log,
	}
	if err := wire.Serve(ctx, log, config.Str("GATEWAY_ADDR", ":8081"), g.Handler()); err != nil {
		log.Error("serve", "err", err)
		os.Exit(1)
	}
}
