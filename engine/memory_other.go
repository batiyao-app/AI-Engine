//go:build !linux && !darwin && !windows

package engine

// MachineMemory is unknown here, so the default is the smallest.
func MachineMemory() int64 { return 0 }
