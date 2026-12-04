// Command egress is the sandbox egress proxy (ARCHITECTURE.md §6.2). It
// listens on the internal sandbox network and forwards only to allowlisted
// package registries and git hosts; AI endpoints are always refused.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/unpilot/unpilot/services/internal/config"
	"github.com/unpilot/unpilot/services/internal/egress"
	"github.com/unpilot/unpilot/services/internal/wire"
)

func main() {
	log := config.Logger("egress")
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	allow, err := egress.LoadRules(config.Str("EGRESS_ALLOWLIST", "infra/egress/allowlist.txt"))
	if err != nil {
		log.Error("allowlist", "err", err)
		os.Exit(2)
	}
	block, err := egress.LoadRules(config.Str("EGRESS_AI_BLOCKLIST", "infra/egress/ai-blocklist.txt"))
	if err != nil {
		log.Error("ai blocklist", "err", err)
		os.Exit(2)
	}
	p := &egress.Proxy{
		Allow: allow, Block: block, Log: log,
		MaxConnsPerClient: config.Int("EGRESS_MAX_CONNS_PER_SANDBOX", 64),
	}
	if err := wire.Serve(ctx, log, config.Str("EGRESS_ADDR", ":3128"), p); err != nil {
		log.Error("serve", "err", err)
		os.Exit(1)
	}
}
