package engine

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

var globalMemoryStatusEx = windows.NewLazySystemDLL("kernel32.dll").NewProc("GlobalMemoryStatusEx")

// MachineMemory is the machine's total memory in bytes, or 0 if unknown.
func MachineMemory() int64 {
	var m struct {
		Length, MemoryLoad                     uint32
		TotalPhys, AvailPhys                   uint64
		TotalPageFile, AvailPageFile           uint64
		TotalVirtual, AvailVirtual, AvailExtra uint64
	}
	m.Length = uint32(unsafe.Sizeof(m))
	if r, _, _ := globalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&m))); r == 0 {
		return 0
	}
	return int64(m.TotalPhys)
}
