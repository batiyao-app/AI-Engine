//go:build windows

package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

const takeOver = "BATIYAO_ENGINE_TAKEOVER"

var errHandedOver = errors.New("handed over to the new program")

// startPath is this program's path as it started: an update moves the
// running file aside (to .old) and puts the new one here.
var startPath = func() string {
	exe, _ := os.Executable()
	if p, err := filepath.EvalSymlinks(exe); err == nil {
		exe = p
	}
	return exe
}()

// restartProgram: Windows can't swap a running program, so it starts the
// new one, which waits for this one's run lock and takes over within a few
// seconds of this one ending (run returns on errHandedOver).
func restartProgram() error {
	cmd := exec.Command(startPath, os.Args[1:]...)
	cmd.Env = append(os.Environ(), takeOver+"=1")
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	const createNewProcessGroup, createNoWindow = 0x00000200, 0x08000000
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNewProcessGroup | createNoWindow}
	if err := cmd.Start(); err != nil {
		return err
	}
	return errHandedOver
}

// reapInherited: Windows starts a new process to update, so nothing is
// inherited.
func reapInherited() int { return 0 }
