package engine

import "golang.org/x/sys/unix"

// MachineMemory is the machine's total memory in bytes, or 0 if unknown.
func MachineMemory() int64 {
	n, err := unix.SysctlUint64("hw.memsize")
	if err != nil {
		return 0
	}
	return int64(n)
}
