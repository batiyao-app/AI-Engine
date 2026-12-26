package main

import (
	"bufio"
	"os"

	"golang.org/x/sys/windows"
)

// readHidden reads a line from the console without showing it.
func readHidden(in *bufio.Reader) (string, error) {
	h := windows.Handle(os.Stdin.Fd())
	var was uint32
	if err := windows.GetConsoleMode(h, &was); err != nil {
		return "", err
	}
	quiet := was&^windows.ENABLE_ECHO_INPUT | windows.ENABLE_LINE_INPUT | windows.ENABLE_PROCESSED_INPUT
	if err := windows.SetConsoleMode(h, quiet); err != nil {
		return "", err
	}
	defer func() { _ = windows.SetConsoleMode(h, was) }()
	return in.ReadString('\n')
}
