package engine

import (
	"testing"

	"github.com/batiyao-app/AI-Engine/protocol"
)

func TestMaxCall(t *testing.T) {
	for _, c := range []struct {
		memory, want int64
	}{
		{0, 256 * MB},                // unknown: the smallest default
		{1 << 30, 256 * MB},          // 1 GiB / 8 is below the floor
		{8 << 30, 1 << 30},           // 8 GiB: an eighth
		{64 << 30, protocol.MaxTask}, // capped at 1.2 GB
	} {
		if got := DefaultMaxCall(c.memory); got != c.want {
			t.Errorf("DefaultMaxCall(%d) = %d, want %d", c.memory, got, c.want)
		}
	}
	for in, want := range map[string]int64{"300MB": 300 * MB, "300m": 300 * MB, "1.2GB": protocol.MaxTask, "1GB": 1000 * MB, "67108864": 64 * MB, " 512 MB ": 512 * MB} {
		if got, err := ParseSize(in); err != nil || got != want {
			t.Errorf("ParseSize(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "big", "-5MB", "0"} {
		if _, err := ParseSize(bad); err == nil {
			t.Errorf("ParseSize(%q) accepted", bad)
		}
	}
	if Size(protocol.MaxTask) != "1.2 GB" || Size(300*MB) != "300 MB" || Size(1<<30) != "1024 MB" {
		t.Errorf("Size: %q %q", Size(protocol.MaxTask), Size(300*MB))
	}
	if MachineMemory() <= 0 {
		t.Error("this machine's memory is unknown")
	}

	e := &Engine{home: t.TempDir()}
	if n, set := e.MaxCall(); set || n != DefaultMaxCall(MachineMemory()) {
		t.Errorf("default MaxCall = %d, %v", n, set)
	}
	for _, bad := range []int64{MinMaxCall - 1, protocol.MaxTask + 1} {
		if e.SetMaxCall(bad) == nil {
			t.Errorf("SetMaxCall(%d) accepted", bad)
		}
	}
	if err := e.SetMaxCall(300 * MB); err != nil {
		t.Fatal(err)
	}
	if n, set := e.MaxCall(); !set || n != 300*MB {
		t.Errorf("MaxCall after set = %d, %v", n, set)
	}
}
