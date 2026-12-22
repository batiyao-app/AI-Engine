//go:build !windows

package main

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

// takeOver, set for a program started to replace this one, makes it wait
// for the run lock even in a Terminal (Windows only needs it).
const takeOver = "BATIYAO_ENGINE_TAKEOVER"

// errHandedOver: a new program was started and takes over when this one
// ends (Windows; on Unix the same process becomes the new program).
var errHandedOver = errors.New("handed over to the new program")

// restartProgram replaces this process with the updated program: the same
// pid, so a service manager sees no restart.
func restartProgram() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if p, err := filepath.EvalSymlinks(exe); err == nil {
		exe = p
	}
	return syscall.Exec(exe, os.Args, os.Environ())
}
