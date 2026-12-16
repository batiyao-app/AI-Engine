package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"
)

// One engine per identity, and every call goes through it: the running
// engine watches its config (add, remove), a nudge file (a second `run`)
// and its own program file (update). On a change it finishes what it is
// running and Run returns a *Reload, so the caller restarts it.

// Reload says why Run stopped: the caller reopens the engine, or, when
// Program is set, starts the new program in its place.
type Reload struct{ Program bool }

func (r *Reload) Error() string {
	if r.Program {
		return "the engine program was updated"
	}
	return "the engine's tools changed"
}

// WatchEvery is how often the running engine looks for changes.
var WatchEvery = 3 * time.Second

const nudgeFile = "update.nudge"

// Nudge asks the engine running on this home to update now.
func Nudge(home string) error {
	return os.WriteFile(filepath.Join(home, nudgeFile), []byte(time.Now().UTC().Format(time.RFC3339Nano)+"\n"), 0o600)
}

type stamp struct {
	mod  time.Time
	size int64
	ok   bool
}

func stampOf(p string) stamp {
	fi, err := os.Stat(p)
	if err != nil {
		return stamp{}
	}
	return stamp{fi.ModTime(), fi.Size(), true}
}

// watch cancels stop and reports the reason when something changes.
func (e *Engine) watch(ctx context.Context, stop context.CancelFunc, why chan<- *Reload) {
	exe, _ := os.Executable()
	if p, err := filepath.EvalSymlinks(exe); err == nil {
		exe = p
	}
	cfg, nudge := filepath.Join(e.home, "config.json"), filepath.Join(e.home, nudgeFile)
	c0, n0, x0 := stampOf(cfg), stampOf(nudge), stampOf(exe)
	t := time.NewTicker(WatchEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		var r *Reload
		switch {
		case exe != "" && stampOf(exe) != x0 && stampOf(exe).ok:
			r = &Reload{Program: true}
		case stampOf(cfg) != c0, stampOf(nudge) != n0:
			r = &Reload{}
		}
		if r != nil {
			why <- r
			stop()
			return
		}
	}
}

// IsReload reports whether err asks for the engine to be restarted.
func IsReload(err error) (*Reload, bool) {
	var r *Reload
	return r, errors.As(err, &r)
}
