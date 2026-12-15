package engine

import (
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
)

// System is what setup needs to know about this machine to say which
// features can run on it.
type System struct {
	OS           string
	Arch         string
	GPUMB        int64  // memory of the largest NVIDIA card, 0 if none
	GPUName      string // that card's name
	AppleSilicon bool
	MemoryMB     int64 // installed RAM
	DiskFreeMB   int64 // free space where the engine keeps its files
	Docker       bool  // this user can run Docker
	DockerGPU    bool  // and Docker can give containers the NVIDIA card
	FFmpeg       bool  // ffmpeg is on the PATH (reading recordings)
}

// DetectSystem looks at this machine; anything it can't read stays zero.
func DetectSystem(home string) System {
	s := System{OS: runtime.GOOS, Arch: runtime.GOARCH}
	for _, g := range DetectHardware().GPUs {
		switch g.Vendor {
		case "nvidia":
			if g.MemoryMB > s.GPUMB {
				s.GPUMB, s.GPUName = g.MemoryMB, g.Model
			}
		case "apple":
			s.AppleSilicon = true
		}
	}
	s.MemoryMB = memoryMB()
	dir := home
	for dir != "" {
		if _, err := os.Stat(dir); err == nil {
			break
		}
		parent := dir[:max(0, strings.LastIndexAny(dir, `/\`))]
		if parent == dir {
			break
		}
		dir = parent
	}
	s.DiskFreeMB = diskFreeMB(dir)
	_, err := exec.LookPath("ffmpeg")
	s.FFmpeg = err == nil
	if out, err := exec.Command("docker", "info", "--format", "{{json .Runtimes}}").Output(); err == nil {
		s.Docker = true
		s.DockerGPU = strings.Contains(string(out), "nvidia")
	}
	return s
}

func memoryMB() int64 {
	switch runtime.GOOS {
	case "linux":
		raw, err := os.ReadFile("/proc/meminfo")
		if err != nil {
			return 0
		}
		for _, line := range strings.Split(string(raw), "\n") {
			if f := strings.Fields(line); len(f) >= 2 && f[0] == "MemTotal:" {
				kb, _ := strconv.ParseInt(f[1], 10, 64)
				return kb / 1024
			}
		}
	case "darwin":
		out, err := exec.Command("sysctl", "-n", "hw.memsize").Output()
		if err == nil {
			b, _ := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
			return b >> 20
		}
	case "windows":
		out, err := exec.Command("powershell", "-NoProfile", "-Command",
			"(Get-CimInstance Win32_ComputerSystem).TotalPhysicalMemory").Output()
		if err == nil {
			b, _ := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
			return b >> 20
		}
	}
	return 0
}
