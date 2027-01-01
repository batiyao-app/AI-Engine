package engine

import (
	"context"
	"errors"
	"log"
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
	offers, told := false, false
	for {
		select {
		case <-ctx.Done():
			return
		case <-held:
			held, _ = offerChange()
			offers = offers || e.holdsOffers()
		case <-t.C:
		}
		x := stampOf(exe)
		program := exe != "" && x != x0 && x.ok
		changed := stampOf(cfg) != c0 || stampOf(cert) != n0
		r, later := reloadNow(program, changed, offers, e.keeping())
		if later && !told {
			told = true
			log.Printf("the engine or its tools changed: it starts again once the connection is back and what it keeps has gone out")
		}
		if r != nil {
			why <- r // finish what is running, then say hello again
			stop()
			return
		}
	}
}

// reloadNow says what to restart for, if anything, and whether something
// waits. keeping: the connection is broken and what was being made is kept
// for its return; a restart would throw it away. So a new program, or what an
// app opened or closed, waits for that (BreakWait at most), and only what the
// person changed themself, or an enrolment, counts at once.
func reloadNow(program, changed, offers, keeping bool) (r *Reload, later bool) {
	switch {
	case program && (changed || !keeping):
		return &Reload{Program: true}, false
	case changed:
		return &Reload{}, false
	case offers && !keeping:
		return &Reload{Offers: true}, false
	}
	return nil, program || offers
}

// keeping says whether tasks are kept from a connection that broke.
func (e *Engine) keeping() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.breakEnds != nil && len(e.inflight) > 0
}

// IsReload reports whether err asks for the engine to be restarted.
func IsReload(err error) (*Reload, bool) {
	var r *Reload
	return r, errors.As(err, &r)
}
