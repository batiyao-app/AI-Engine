package engine

import (
	"fmt"
	"strings"
)

// A Feature is a group of tool kinds a host chooses to offer as one.
type Feature struct {
	ID    string
	Name  string
	Kinds []string
	// Studio is what the Batiyao Studio bundle needs to run this feature on
	// this machine; nil when only a server already running here can serve it.
	Studio *Needs
}

// Needs is what a machine must have for the Studio bundle to run a feature.
// The figures were measured on the Studio server (one 24 GB card) and are
// a floor, not a promise.
type Needs struct {
	GPUMB, MemoryMB, DiskMB int64
}

// Features is every feature, in the order setup lists them.
var Features = []Feature{
	{ID: "text", Name: "Text (write, rewrite)", Kinds: []string{"text.generate", "text.transform"}},
	{ID: "pictures", Name: "Pictures (make, edit)", Kinds: []string{"image.generate", "image.edit"},
		Studio: &Needs{GPUMB: 16 << 10, MemoryMB: 32 << 10, DiskMB: 40 << 10}},
	{ID: "speech", Name: "Speech (read aloud, a person's own voice)", Kinds: []string{"audio.speech", "audio.voice"},
		Studio: &Needs{GPUMB: 8 << 10, MemoryMB: 16 << 10, DiskMB: 30 << 10}},
	{ID: "transcription", Name: "Transcription (speech to text)", Kinds: []string{"audio.transcribe"}},
	{ID: "songs", Name: "Songs (make, extend, restyle, layer, separate)", Kinds: []string{"music.generate", "music.extend", "music.restyle", "music.repaint", "music.layer", "music.accompany", "audio.separate"},
		Studio: &Needs{GPUMB: 16 << 10, MemoryMB: 48 << 10, DiskMB: 60 << 10}},
	{ID: "video", Name: "Video (make, animate, speak, copy a move)", Kinds: []string{"video.generate", "video.animate", "video.speak", "video.motion"},
		Studio: &Needs{GPUMB: 24 << 10, MemoryMB: 32 << 10, DiskMB: 80 << 10}},
}

// Availability says whether a feature can run here, and how.
type Availability struct {
	Feature Feature
	Ready   string // a server already running here serves it ("Ollama, qwen2.5")
	Lite    string // the engine can run it on this CPU itself, after this download
	Studio  bool   // the Studio bundle can run it on this machine
	Why     string // why it can't, when neither
	Hint    string // what would make more of it ready
}

// wisSkip are WIS models the engine never offers: FLUX.2 dev is
// permanently CPU-offloaded and slow (the Studio dropped FLUX.2), the
// klein comfy build duplicates the diffusers one, and WIS itself says
// ideogram-4 and flux-1-dev are not for this use.
var wisSkip = map[string]bool{"flux-2-dev": true, "flux-2-klein-9b-comfy": true, "ideogram-4": true, "flux-1-dev": true}

// WISModelsFor is the WIS models that can run a kind, in WIS's order.
func WISModelsFor(w *Found, kind string) []string {
	if w == nil {
		return nil
	}
	var ids []string
	for _, m := range preferredWIS(w.WIS) {
		if wisSkip[m.ID] {
			continue
		}
		ok := false
		switch kind {
		case "image.generate":
			ok = m.can("text_to_image")
		case "image.edit":
			// A picture model that takes pictures; video models take
			// references too and must not edit pictures.
			ok = m.can("text_to_image") && (m.can("image_to_image") || m.can("multi_reference"))
		case "video.generate":
			ok = m.can("text_to_video")
		case "video.animate":
			ok = m.can("text_to_video") && m.can("image_to_video")
		case "video.speak":
			ok = m.can("speech_to_video")
		case "video.motion":
			ok = m.can("motion_transfer")
		}
		if ok {
			ids = append(ids, m.ID)
		}
	}
	return ids
}

// Usable is whether the host may choose this feature.
func (a Availability) Usable() bool { return a.Ready != "" || a.Lite != "" || a.Studio }

// liteNeeds is what the engine's own CPU speech and transcription need.
func liteRefusal(s System, memMB, diskMB int64) string {
	if _, ok := SherpaRuntime(); !ok {
		return "no CPU build for " + s.OS + "/" + s.Arch
	}
	if s.MemoryMB > 0 && s.MemoryMB < memMB {
		return fmt.Sprintf("needs %d GB of memory", memMB>>10)
	}
	if s.DiskFreeMB > 0 && s.DiskFreeMB < diskMB {
		return fmt.Sprintf("needs %.1f GB of free disk", float64(diskMB)/1024)
	}
	return ""
}

// Assess says, for each feature, whether it can run on this machine.
func Assess(s System, found []Found) []Availability {
	var text, comfy, wis *Found
	for i := range found {
		switch {
		case found[i].Kind == "comfyui" && comfy == nil:
			comfy = &found[i]
		case found[i].Kind == "wis" && wis == nil:
			wis = &found[i]
		case found[i].Kind != "comfyui" && found[i].Kind != "wis" && text == nil:
			text = &found[i]
		}
	}
	out := make([]Availability, 0, len(Features))
	for _, f := range Features {
		a := Availability{Feature: f}
		switch f.ID {
		case "text":
			if text != nil {
				name := "an OpenAI-compatible server"
				if text.Kind == "ollama" {
					name = "Ollama"
				}
				a.Ready = fmt.Sprintf("%s, %s", name, text.Models[0])
			}
		case "pictures":
			if ids := WISModelsFor(wis, "image.generate"); len(ids) > 0 {
				a.Ready = "WIS: " + strings.Join(ids, ", ")
			} else if comfy != nil {
				a.Ready = "ComfyUI at " + comfy.URL
			}
		case "video":
			if ids := wisVideoModels(wis); len(ids) > 0 {
				a.Ready = "WIS: " + strings.Join(ids, ", ")
			}
		}
		if a.Ready == "" && wis != nil && len(wis.WIS) == 0 && (f.ID == "pictures" || f.ID == "video") {
			a.Hint = "WIS is running here; put a WIS key in the env file as WIS_KEY and run setup --force to use it"
		}
		if f.Studio != nil {
			a.Why = studioRefusal(s, *f.Studio)
			a.Studio = a.Why == ""
		}
		if f.ID == "songs" && s.Studio.Music != "" {
			a.Ready = "Story Studio music: ACE-Step 1.5 XL"
			if s.Studio.Flash != "" {
				a.Ready += ", ACE Music Flash"
			}
		}
		if f.ID == "speech" && s.Studio.speechReady() {
			a.Ready = "Story Studio voices: " + strings.Join(s.Studio.voiceNames(), ", ")
		}
		var liteWhy string
		switch f.ID {
		case "text":
			if a.Ready == "" {
				if _, ok := LlamaRuntime(); !ok {
					liteWhy = "no CPU build for " + s.OS + "/" + s.Arch
				} else if liteWhy = liteRefusal(s, 4<<10, 2200); liteWhy == "" {
					a.Lite = "on this computer's processor: Qwen3 1.7B (downloads about 1.8 GB)"
				}
			}
		case "speech":
			if liteWhy = liteRefusal(s, 2<<10, 600); liteWhy == "" {
				a.Lite = "on this computer's processor, read aloud only (downloads about 170 MB)"
			}
		case "transcription":
			liteWhy = liteRefusal(s, 3<<10, 1200)
			if liteWhy == "" && !s.FFmpeg {
				liteWhy = "needs ffmpeg (on Ubuntu: sudo apt install ffmpeg)"
			}
			if liteWhy == "" {
				a.Lite = "on this computer's processor (downloads about 660 MB)"
			}
		}
		switch {
		case a.Ready != "" || a.Lite != "":
			a.Why = ""
		case f.ID == "text":
			a.Why = liteWhy
		case f.Studio == nil:
			a.Why = liteWhy
		case liteWhy != "" && a.Why != "":
			a.Why = liteWhy + "; the Studio bundle " + strings.TrimPrefix(a.Why, "the Studio bundle ")
		}
		out = append(out, a)
	}
	return out
}

// studioRefusal is why the Studio bundle can't run with these needs here,
// or "" when it can.
func studioRefusal(s System, n Needs) string {
	gb := func(mb int64) string { return fmt.Sprintf("%d GB", (mb+512)>>10) }
	switch {
	case s.OS != "linux":
		return "the Studio bundle runs on Linux with an NVIDIA card"
	case s.GPUMB == 0:
		return "needs an NVIDIA card (none found)"
	case s.GPUMB < n.GPUMB*97/100: // a "24 GB" card reports 24564 MiB, not 24576
		return fmt.Sprintf("needs an NVIDIA card with %s (this one has %s)", gb(n.GPUMB), gb(s.GPUMB))
	case s.MemoryMB > 0 && s.MemoryMB < n.MemoryMB:
		return fmt.Sprintf("needs %s of memory (this machine has %s)", gb(n.MemoryMB), gb(s.MemoryMB))
	case s.DiskFreeMB > 0 && s.DiskFreeMB < n.DiskMB:
		return fmt.Sprintf("needs %s of free disk (%s free)", gb(n.DiskMB), gb(s.DiskFreeMB))
	case !s.Docker:
		return "needs Docker, usable by this user"
	case !s.DockerGPU:
		return "needs the NVIDIA container toolkit, so Docker can use the card"
	}
	return ""
}

// Describe is one line about this machine.
func (s System) Describe() string {
	parts := []string{s.OS + " " + s.Arch}
	switch {
	case s.GPUMB > 0:
		parts = append(parts, fmt.Sprintf("%s %d GB", s.GPUName, (s.GPUMB+512)>>10))
	case s.AppleSilicon:
		parts = append(parts, "Apple silicon")
	default:
		parts = append(parts, "no NVIDIA card")
	}
	if s.MemoryMB > 0 {
		parts = append(parts, fmt.Sprintf("%d GB memory", (s.MemoryMB+512)>>10))
	}
	if s.DiskFreeMB > 0 {
		parts = append(parts, fmt.Sprintf("%d GB free", s.DiskFreeMB>>10))
	}
	switch {
	case s.DockerGPU:
		parts = append(parts, "Docker with the card")
	case s.Docker:
		parts = append(parts, "Docker")
	}
	return strings.Join(parts, " · ")
}

// Choose reads the host's choice ("1,3", "text,songs", or empty for every
// usable feature) and refuses one that can't run here.
func Choose(av []Availability, answer string) ([]string, error) {
	answer = strings.TrimSpace(answer)
	var chosen []string
	if answer == "" || strings.EqualFold(answer, "all") {
		for _, a := range av {
			if a.Usable() {
				chosen = append(chosen, a.Feature.ID)
			}
		}
		return chosen, nil
	}
	seen := map[string]bool{}
	for _, w := range strings.FieldsFunc(answer, func(r rune) bool { return r == ',' || r == ' ' }) {
		var a *Availability
		for i := range av {
			if w == fmt.Sprint(i+1) || strings.EqualFold(w, av[i].Feature.ID) {
				a = &av[i]
			}
		}
		if a == nil {
			return nil, fmt.Errorf("%q is not one of the features", w)
		}
		if !a.Usable() {
			return nil, fmt.Errorf("%s can't run here: %s", a.Feature.Name, a.Why)
		}
		if !seen[a.Feature.ID] {
			seen[a.Feature.ID] = true
			chosen = append(chosen, a.Feature.ID)
		}
	}
	return chosen, nil
}

// wisVideoModels is every WIS model serving any video kind.
func wisVideoModels(w *Found) []string {
	seen := map[string]bool{}
	var ids []string
	for _, k := range []string{"video.generate", "video.animate", "video.speak", "video.motion"} {
		for _, id := range WISModelsFor(w, k) {
			if !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
	}
	return ids
}

// StudioContainers are the Story Studio model containers running here, by
// name ("" when not running).
type StudioContainers struct {
	TTS, TTSMy, Higgs, Vagdhenu, Music, Flash string
}

func (c StudioContainers) speechReady() bool { return c.TTS != "" || c.TTSMy != "" }

func (c StudioContainers) voiceNames() []string {
	var n []string
	for _, x := range []struct{ name, label string }{{c.TTS, "Qwen3-TTS"}, {c.TTSMy, "VoxCPM2"}, {c.Higgs, "Higgs"}, {c.Vagdhenu, "Vagdhenu chant"}} {
		if x.name != "" {
			n = append(n, x.label)
		}
	}
	return n
}
