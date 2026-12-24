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

// reapInherited clears what an earlier program in this same process left
// behind. After an update the process becomes the new program (the same pid,
// above), and servers the old one started but never waited for stay as
// zombies, which the new program doesn't know about: 25 of them on one
// Linux engine after updates from 0.23 (2026-12-24). Called at the start of
// run, before this program starts anything of its own, so it waits for no
// child of its own. Children still running are waited for when they end
// (Linux; elsewhere they are left to the service manager). Returns how many
// had already ended.
func reapInherited() int {
	n := 0
	for {
		var ws syscall.WaitStatus
		pid, err := syscall.Wait4(-1, &ws, syscall.WNOHANG, nil)
		if pid <= 0 || err != nil {
			break
		}
		n++
	}
	for _, pid := range liveChildren() {
		go func(pid int) {
			var ws syscall.WaitStatus
			_, _ = syscall.Wait4(pid, &ws, 0, nil)
		}(pid)
	}
	return n
}
