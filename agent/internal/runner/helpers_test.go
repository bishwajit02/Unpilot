package runner

import "github.com/unpilot/unpilot/packages/protocol/go"

func exitOf(code int, sig string) protocol.RunExit {
	return protocol.RunExit{Code: code, Signal: sig}
}
