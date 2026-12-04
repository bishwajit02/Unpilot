//go:build windows

package runner

import (
	"os"
	"os/exec"
)

// Windows stubs so the module builds on dev machines; the agent runs on Linux.

func setProcGroup(*exec.Cmd) {}

func killProcGroup(pid int) {
	if p, err := os.FindProcess(pid); err == nil {
		_ = p.Kill()
	}
}

func usage(*os.ProcessState) (int64, int64) { return 0, 0 }

func signalName(*os.ProcessState) string { return "" }
