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
	FFmpegPath   string
	// Studio is the Story Studio model containers running here, when
	// Docker can be used; their speech needs WIS (for the GPU lease) too.
	Studio StudioContainers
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
	if p, err := exec.LookPath("ffmpeg"); err == nil {
		s.FFmpeg, s.FFmpegPath = true, p
	}
	if out, err := exec.Command("docker", "info", "--format", "{{json .Runtimes}}").Output(); err == nil {
		s.Docker = true
		s.DockerGPU = strings.Contains(string(out), "nvidia")
		running := func(name string) string {
			out, err := exec.Command("docker", "inspect", "-f", "{{.State.Running}}", name).Output()
			if err == nil && strings.TrimSpace(string(out)) == "true" {
				return name
			}
			return ""
		}
		s.Studio = StudioContainers{TTS: running("story-studio-tts"), TTSMy: running("story-studio-tts-my"),
			Higgs: running("story-studio-tts-higgs"), Vagdhenu: running("vagdhenu-tts"),
			Music: running("story-studio-music"), Flash: running("story-studio-music-flash")}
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
