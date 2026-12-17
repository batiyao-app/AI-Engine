//go:build !darwin

package engine

// keepAwake does nothing off a Mac: the machine's own power settings apply.
func keepAwake() func() { return func() {} }
