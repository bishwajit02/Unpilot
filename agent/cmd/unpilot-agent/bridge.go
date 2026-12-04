package main

import (
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
)

// runBridge relays stdin/stdout to the agent socket. The gateway reaches a
// Docker sandbox with `docker exec -i <ctr> unpilot-agent bridge`, so the
// sandbox needs no published ports and can run with --network none, while
// PTYs stay owned by the long-lived agent process.
func runBridge(listen string) int {
	network, addr, _ := parseListen(listen)
	conn, err := net.Dial(network, addr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "bridge: %v\n", err)
		return 1
	}
	defer conn.Close()
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(os.Stdout, conn)
		_ = os.Stdout.Close()
	}()
	_, _ = io.Copy(conn, os.Stdin)
	// stdin closed (gateway hung up): half-close so the agent sees EOF.
	if uc, ok := conn.(interface{ CloseWrite() error }); ok {
		_ = uc.CloseWrite()
	}
	wg.Wait()
	return 0
}

func isBridge(args []string) bool {
	return len(args) > 1 && strings.TrimSpace(args[1]) == "bridge"
}
