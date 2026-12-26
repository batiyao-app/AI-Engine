//go:build !windows

package main

import (
	"bufio"
	"os"
	"os/signal"

	"golang.org/x/sys/unix"
)

// readHidden reads a line from the terminal without showing it.
func readHidden(in *bufio.Reader) (string, error) {
	fd := int(os.Stdin.Fd())
	was, err := unix.IoctlGetTermios(fd, getTermios)
	if err != nil {
		return "", err
	}
	quiet := *was
	quiet.Lflag &^= unix.ECHO
	quiet.Lflag |= unix.ICANON | unix.ISIG
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, unix.SIGTERM)
	defer signal.Stop(stop)
	if err := unix.IoctlSetTermios(fd, setTermios, &quiet); err != nil {
		return "", err
	}
	back := func() { _ = unix.IoctlSetTermios(fd, setTermios, was) }
	defer back()
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-stop: // the terminal shows what is typed again
			back()
			os.Exit(130)
		case <-done:
		}
	}()
	return in.ReadString('\n')
}
