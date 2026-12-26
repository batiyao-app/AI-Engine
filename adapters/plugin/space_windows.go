package plugin

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

func reserve(n int) []byte {
	at, err := windows.VirtualAlloc(0, uintptr(n), windows.MEM_RESERVE, windows.PAGE_READWRITE)
	if err != nil {
		return nil
	}
	return unsafe.Slice((*byte)(*(*unsafe.Pointer)(unsafe.Pointer(&at))), n)
}

// grow asks Windows for the part from was to size: it counts what a program
// may use, not only what it does.
func grow(all []byte, was, size int) bool {
	if size <= was {
		return true
	}
	_, err := windows.VirtualAlloc(uintptr(unsafe.Pointer(&all[was])), uintptr(size-was), windows.MEM_COMMIT, windows.PAGE_READWRITE)
	return err == nil
}
