//go:build !windows

package main

import (
	"os"
	"path/filepath"
	"syscall"
)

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
