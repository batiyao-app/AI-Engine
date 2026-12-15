//go:build linux

package adapters

import (
	"os/exec"
	"syscall"
)

// endWithEngine makes the child end when the engine does.
func endWithEngine(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM}
}
