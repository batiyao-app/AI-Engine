//go:build windows

package main

import "errors"

func restartProgram() error { return errors.New("Windows can't swap a running program") }
