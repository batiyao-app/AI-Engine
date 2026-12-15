//go:build !linux

package adapters

import "os/exec"

// endWithEngine: elsewhere the service manager ends the engine's process
// group, which takes the child with it.
func endWithEngine(cmd *exec.Cmd) {}
