package engine

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/batiyao-app/AI-Engine/protocol"
)

// The largest call an engine takes (standard §7, engine 0.16.0): by default
// an eighth of the machine's memory, at least 256 MB and at most 1.2 GB; the
// owner may set 64 MB to 1.2 GB with run --max-call. Sizes are in bytes as
// sent (files in base64). 1 MB is 1<<20 bytes and 1 GB is 1000 MB, so 1.2 GB
// is protocol.MaxTask exactly.
const (
	MB             = 1 << 20
	GB             = 1000 * MB
	MinMaxCall     = 64 * MB
	DefaultMinCall = 256 * MB
)

// MaxCall is the largest call this engine takes, and whether its owner set it.
func (e *Engine) MaxCall() (int64, bool) {
	if e.cfg.MaxCallBytes > 0 {
		return e.cfg.MaxCallBytes, true
	}
	return DefaultMaxCall(MachineMemory()), false
}

// DefaultMaxCall is an eighth of memory, within 256 MB and 1.2 GB.
func DefaultMaxCall(memory int64) int64 {
	n := memory / 8
	if n < DefaultMinCall {
		n = DefaultMinCall
	}
	if n > protocol.MaxTask {
		n = protocol.MaxTask
	}
	return n
}

// SetMaxCall keeps the owner's limit in config.json; the running engine
// picks it up like any other change there.
func (e *Engine) SetMaxCall(n int64) error {
	if n < MinMaxCall || n > protocol.MaxTask {
		return fmt.Errorf("--max-call must be between %s and %s", Size(MinMaxCall), Size(protocol.MaxTask))
	}
	return e.change(func(c *Config) error { c.MaxCallBytes = n; return nil })
}

// ResetMaxCall goes back to the default (an eighth of memory).
func (e *Engine) ResetMaxCall() error {
	return e.change(func(c *Config) error { c.MaxCallBytes = 0; return nil })
}

// ParseSize reads "300MB", "1.2GB", "300M" or a number of bytes.
func ParseSize(s string) (int64, error) {
	t := strings.ToUpper(strings.TrimSpace(s))
	unit := int64(1)
	for _, u := range []struct {
		suffix string
		n      int64
	}{{"GB", GB}, {"G", GB}, {"MB", MB}, {"M", MB}, {"B", 1}} {
		if strings.HasSuffix(t, u.suffix) {
			t, unit = strings.TrimSpace(strings.TrimSuffix(t, u.suffix)), u.n
			break
		}
	}
	f, err := strconv.ParseFloat(t, 64)
	if err != nil || f <= 0 {
		return 0, fmt.Errorf("not a size: %q (for example 300MB or 1GB)", s)
	}
	return int64(f*float64(unit) + 0.5), nil
}

// Size shows a byte count the way --max-call takes it.
func Size(n int64) string {
	if n >= GB && n%(100*MB) == 0 {
		return strconv.FormatFloat(float64(n)/GB, 'f', -1, 64) + " GB"
	}
	return strconv.FormatFloat(float64(n)/MB, 'f', 0, 64) + " MB"
}
