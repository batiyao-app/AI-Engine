//go:build !windows

package main

import (
	"syscall"
	"testing"
	"time"
)

// A child an earlier program in this process started and never waited for
// (a zombie once it ends) is cleared at the start of run.
func TestReapInherited(t *testing.T) {
	pid, err := syscall.ForkExec("/bin/sh", []string{"sh", "-c", "exit 0"}, &syscall.ProcAttr{})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond) // it ends, unwaited
	if err := syscall.Kill(pid, 0); err != nil {
		t.Fatalf("the ended child should still be there until reaped: %v", err)
	}
	if n := reapInherited(); n < 1 {
		t.Fatalf("reapInherited cleared %d, want at least 1", n)
	}
	if err := syscall.Kill(pid, 0); err != syscall.ESRCH {
		t.Fatalf("pid %d is still there after reaping (%v)", pid, err)
	}
}
