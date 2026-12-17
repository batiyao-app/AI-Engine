package engine

import (
	"log"
	"os"
	"os/exec"
	"strconv"
)

// keepAwake keeps the Mac from sleeping while it's plugged in and the
// engine is taking calls (standard §7): caffeinate -s holds a system-sleep
// assertion that applies on AC power only, and -w ends it with the engine.
// The display may still turn off. It returns the function that lets go.
func keepAwake() func() {
	cmd := exec.Command("/usr/bin/caffeinate", "-s", "-w", strconv.Itoa(os.Getpid()))
	if err := cmd.Start(); err != nil {
		log.Printf("can't keep this Mac awake while plugged in: %v", err)
		return func() {}
	}
	return func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}
}
