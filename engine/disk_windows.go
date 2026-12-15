//go:build windows

package engine

import (
	"syscall"
	"unsafe"
)

func diskFreeMB(dir string) int64 {
	p, err := syscall.UTF16PtrFromString(dir)
	if err != nil || dir == "" {
		return 0
	}
	var free uint64
	proc := syscall.NewLazyDLL("kernel32.dll").NewProc("GetDiskFreeSpaceExW")
	if r, _, _ := proc.Call(uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&free)), 0, 0); r == 0 {
		return 0
	}
	return int64(free >> 20)
}
