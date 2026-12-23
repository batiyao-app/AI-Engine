package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"
)

// One engine per identity, and every call goes through it: the running
// engine watches its config (add, remove), its certificate (enrol) and its
// own program file (update). On a change it finishes what it is running and
// Run returns a *Reload, so the caller restarts it. A second `run` changes
// nothing (standard §7, engine 0.17.0).

// Reload says why Run stopped: the caller reopens the engine, or, when
// Program is set, starts the new program in its place.
type Reload struct {
	Program bool
	// Offers: an app opened or closed the tools it holds (engine 0.24.0).
	Offers bool
}

func (r *Reload) Error() string {
	if r.Program {
		return "the engine program was updated"
	}
	if r.Offers {
		return "the tools an app offers on this machine changed"
	}
	return "the engine's identity or tools changed"
}

// WatchEvery is how often the running engine looks for changes.
var WatchEvery = 3 * time.Second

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
// held is offerChange() as Run started, so no change before the watch
// begins is missed.
func (e *Engine) watch(ctx context.Context, stop context.CancelFunc, why chan<- *Reload, held <-chan struct{}) {
	exe, _ := os.Executable()
	if p, err := filepath.EvalSymlinks(exe); err == nil {
		exe = p
	}
	cfg, cert := filepath.Join(e.home, "config.json"), filepath.Join(e.home, "certificate.json")
	c0, n0, x0 := stampOf(cfg), stampOf(cert), stampOf(exe)
	t := time.NewTicker(WatchEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-held:
			held, _ = offerChange()
			if e.holdsOffers() {
				// Finish what is running, then say hello again with the
				// tools as they are now.
				why <- &Reload{Offers: true}
				stop()
				return
			}
			continue
		case <-t.C:
		}
		var r *Reload
		switch {
		case exe != "" && stampOf(exe) != x0 && stampOf(exe).ok:
			r = &Reload{Program: true}
		case stampOf(cfg) != c0, stampOf(cert) != n0:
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
