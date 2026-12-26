//go:build !windows

package plugin

import "syscall"

func reserve(n int) []byte {
	b, err := syscall.Mmap(-1, 0, n, syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_ANON|syscall.MAP_PRIVATE|syscall.MAP_NORESERVE)
	if err != nil {
		return nil
	}
	return b
}

// grow is nothing here: a page comes when it is first touched.
func grow([]byte, int, int) bool { return true }
