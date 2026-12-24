//go:build !linux && !windows

package main

// liveChildren: only Linux lists a process's children cheaply; elsewhere a
// child that outlives an update is left to the service manager.
func liveChildren() []int { return nil }
