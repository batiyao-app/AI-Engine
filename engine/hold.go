package engine

import (
	"context"
	"errors"
	"log"
	"sync"
	"time"
)

// A self-test holds the machine (engine 0.21.0): on consumer hardware the
// engine takes one request at a time, and a supplier's test run beside a
// live request would double the load on one GPU. While a hold lasts the
// running engine tells Batiyao it is draining, finishes what it is running,
// and stays away; Batiyao sends its requests to other machines. When the
// last hold ends it reconnects at once.

// StatePaused: a self-test is using this machine.
const StatePaused State = "paused"

// errPaused ends a connection for a hold.
var errPaused = errors.New("paused while a self-test uses this machine")

// machineHolds are the self-tests holding this machine. They belong to the
// process, not to one Engine: the engine reopens when its tools change
// (since 0.24.0 at every start and quit of an app that holds its own
// server open), and a hold must outlast that.
var machineHolds struct {
	sync.Mutex
	n      int
	unheld chan struct{}
}

// Hold pauses Batiyao's requests to this engine until release is called,
// after the requests it is running finish (up to DrainFor, or until ctx
// ends). say tells the person what is happening. The hold outlasts the
// engine reopening: the next one waits for it too.
func (e *Engine) Hold(ctx context.Context, say func(string)) (release func()) {
	machineHolds.Lock()
	machineHolds.n++
	first := machineHolds.n == 1
	if first {
		machineHolds.unheld = make(chan struct{})
	}
	machineHolds.Unlock()
	e.holdMu.Lock()
	drain := e.drainConn
	e.holdMu.Unlock()
	if first {
		if e.inFlight() > 0 {
			say("Pausing Batiyao's requests to this machine; finishing what it is running first...")
		} else {
			say("Pausing Batiyao's requests to this machine while the self-test runs.")
		}
		if drain != nil {
			drain(ctx)
		}
		// A connection being made as the hold began drains by itself;
		// either way nothing of Batiyao's is running when Hold returns.
		e.drainWait(ctx)
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			machineHolds.Lock()
			defer machineHolds.Unlock()
			machineHolds.n--
			if machineHolds.n == 0 {
				close(machineHolds.unheld)
			}
		})
	}
}

// held is closed when no hold is left; nil when there is none.
func held() <-chan struct{} {
	machineHolds.Lock()
	defer machineHolds.Unlock()
	if machineHolds.n == 0 {
		return nil
	}
	return machineHolds.unheld
}

// waitUnheld waits for the last hold to end, as StatePaused.
func (e *Engine) waitUnheld(ctx context.Context) {
	ch := held()
	if ch == nil {
		return
	}
	e.state.Store(StatePaused)
	log.Printf("paused: a self-test is using this machine; Batiyao sends its requests elsewhere")
	select {
	case <-ctx.Done():
	case <-ch:
		log.Printf("the self-test ended; reconnecting")
	}
}

// drainFor finishes the running requests, up to DrainFor or ctx.
func (e *Engine) drainWait(ctx context.Context) {
	deadline := time.Now().Add(DrainFor)
	for e.inFlight() > 0 && time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}
