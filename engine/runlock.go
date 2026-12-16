package engine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// One engine per identity: `run` holds an OS lock on <home>/run.lock while
// it runs. The OS lets go of it when the process ends, even after a crash,
// so a lock left behind never blocks a restart.

// ErrRunning says another `run` already serves this engine's home.
type ErrRunning struct{ PID int }

func (e *ErrRunning) Error() string {
	who := "another process"
	if e.PID > 0 {
		who = "pid " + strconv.Itoa(e.PID)
	}
	return fmt.Sprintf("this machine's engine is already running (%s). Only one may run: a second copy would knock the first offline. To apply changes, restart that one, for example `systemctl --user restart batiyao-engine`, or stop %s first", who, who)
}

// lockRun takes the run lock, or says who holds it.
func (e *Engine) lockRun() (release func(), err error) {
	p := filepath.Join(e.home, "run.lock")
	f, err := os.OpenFile(p, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := lockFile(f); err != nil {
		b, _ := os.ReadFile(p)
		f.Close()
		if !errors.Is(err, errLocked) {
			return nil, fmt.Errorf("locking %s: %w", p, err)
		}
		pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
		return nil, &ErrRunning{PID: pid}
	}
	_ = f.Truncate(0)
	_, _ = f.WriteAt([]byte(strconv.Itoa(os.Getpid())+"\n"), 0)
	return func() { _ = unlockFile(f); f.Close() }, nil
}

var errLocked = errors.New("locked")
