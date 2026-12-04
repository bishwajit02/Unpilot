//go:build windows

package term

import (
	"errors"
	"os"
	"os/exec"
)

// The agent only runs inside Linux sandboxes; these stubs let the module
// compile (and its pure-Go tests run) on Windows dev machines.

var errUnsupported = errors.New("term: PTYs are only supported on Linux")

func startPTY(*exec.Cmd, uint16, uint16) (*os.File, error) { return nil, errUnsupported }
func resizePTY(*os.File, uint16, uint16) error              { return errUnsupported }
func killGroup(int)                                         {}
