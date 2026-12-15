package engine

import (
	"strings"
	"testing"
)

var gpuBox = System{OS: "linux", Arch: "amd64", GPUMB: 24 << 10, GPUName: "RTX 4090", MemoryMB: 64 << 10, DiskFreeMB: 500 << 10, Docker: true, DockerGPU: true, FFmpeg: true}

func byID(av []Availability) map[string]Availability {
	m := map[string]Availability{}
	for _, a := range av {
		m[a.Feature.ID] = a
	}
	return m
}

func TestAssess(t *testing.T) {
	ollama := []Found{{Kind: "ollama", URL: "http://127.0.0.1:11434", Models: []string{"qwen2.5:1.5b"}}}

	// The limited machine: text from Ollama, speech and transcription on the
	// CPU, nothing that needs a card.
	small := System{OS: "linux", Arch: "amd64", MemoryMB: 8 << 10, DiskFreeMB: 26 << 10, FFmpeg: true}
	m := byID(Assess(small, ollama))
	if m["text"].Ready == "" {
		t.Errorf("text not ready: %+v", m["text"])
	}
	for _, id := range []string{"speech", "transcription"} {
		if m[id].Lite == "" || !m[id].Usable() {
			t.Errorf("%s not offered on the CPU: %+v", id, m[id])
		}
	}
	for _, id := range []string{"pictures", "songs", "video"} {
		if m[id].Usable() || !strings.Contains(m[id].Why, "NVIDIA") {
			t.Errorf("%s on a small machine: %+v", id, m[id])
		}
	}

	// Without ffmpeg, transcription says how to get it.
	noFF := small
	noFF.FFmpeg = false
	if a := byID(Assess(noFF, ollama))["transcription"]; a.Usable() || !strings.Contains(a.Why, "ffmpeg") {
		t.Errorf("transcription without ffmpeg: %+v", a)
	}
	// Too little memory for Whisper.
	tiny := small
	tiny.MemoryMB = 2 << 10
	if a := byID(Assess(tiny, ollama))["transcription"]; a.Usable() {
		t.Errorf("transcription with 2 GB: %+v", a)
	}

	// The GPU box can run every Studio feature; without Ollama, text says why.
	m = byID(Assess(gpuBox, nil))
	if m["text"].Ready != "" || m["text"].Lite == "" {
		t.Errorf("text without a server should be the built-in CPU model: %+v", m["text"])
	}
	for _, id := range []string{"pictures", "speech", "songs", "video"} {
		if !m[id].Studio {
			t.Errorf("%s on the GPU box: %s", id, m[id].Why)
		}
	}

	// A 12 GB card: speech fits, pictures, songs and video don't.
	mid := gpuBox
	mid.GPUMB = 12 << 10
	m = byID(Assess(mid, nil))
	if !m["speech"].Studio || m["pictures"].Studio || m["songs"].Studio || m["video"].Studio {
		t.Errorf("12 GB card: %+v", m)
	}

	// An RTX 4090 reports 24564 MiB; that is a 24 GB card.
	rtx := gpuBox
	rtx.GPUMB = 24564
	if a := byID(Assess(rtx, nil))["video"]; !a.Studio {
		t.Errorf("4090 refused video: %s", a.Why)
	}

	noToolkit := gpuBox
	noToolkit.DockerGPU = false
	if a := byID(Assess(noToolkit, nil))["video"]; a.Studio || !strings.Contains(a.Why, "container toolkit") {
		t.Errorf("no toolkit: %+v", a)
	}
	lowRAM := gpuBox
	lowRAM.MemoryMB = 32 << 10
	if a := byID(Assess(lowRAM, nil))["songs"]; a.Studio || !strings.Contains(a.Why, "48 GB of memory") {
		t.Errorf("songs with 32 GB: %+v", a)
	}
}

func TestChoose(t *testing.T) {
	small := System{OS: "linux", Arch: "amd64", MemoryMB: 8 << 10}
	av := Assess(small, []Found{{Kind: "ollama", URL: "u", Models: []string{"m"}}})
	if c, err := Choose(av, ""); err != nil || strings.Join(c, ",") != "text,speech" {
		t.Fatalf("default = %v, %v", c, err)
	}
	if _, err := Choose(av, "text,songs"); err == nil || !strings.Contains(err.Error(), "can't run here") {
		t.Fatalf("songs on a small machine accepted: %v", err)
	}
	if _, err := Choose(av, "9"); err == nil {
		t.Fatal("unknown feature accepted")
	}
	av = Assess(gpuBox, []Found{{Kind: "ollama", URL: "u", Models: []string{"m"}}})
	if c, err := Choose(av, "songs, 1 text"); err != nil || strings.Join(c, ",") != "songs,text" {
		t.Fatalf("names and numbers = %v, %v", c, err)
	}
}

func TestWISAdapters(t *testing.T) {
	w := Found{Kind: "wis", URL: "http://127.0.0.1:8090", WIS: []WISModel{
		{ID: "flux-2-dev", Capabilities: []string{"text_to_image", "image_to_image"}},
		{ID: "minimax-h3-image", Capabilities: []string{"text_to_image", "image_to_image", "multi_reference"}},
		{ID: "nemotron-image", Capabilities: []string{"text_to_image"}},
		{ID: "minimax-h3-ref2v", Capabilities: []string{"reference_to_video", "text_to_video"}},
		{ID: "minimax-h3-i2v", Capabilities: []string{"image_to_video", "text_to_video"}},
		{ID: "wan2.2-s2v", Capabilities: []string{"speech_to_video", "image_to_video"}},
	}}
	w.WIS = append(w.WIS, WISModel{ID: "viggle-remake-swap", Capabilities: []string{"video_to_video", "multi_reference"}})
	pics := wisAdapters(w, "pictures")
	if len(pics) != 2 || pics[0].Model != "minimax-h3-image" || strings.Join(pics[0].Kinds, ",") != "image.generate,image.edit" ||
		pics[1].Model != "nemotron-image" || strings.Join(pics[1].Kinds, ",") != "image.generate" {
		t.Fatalf("pictures (flux-2-dev skipped, no video model editing pictures): %+v", pics)
	}
	if ids := WISModelsFor(&w, "image.edit"); strings.Join(ids, ",") != "minimax-h3-image" {
		t.Fatalf("image.edit: %v", ids)
	}
	vids := wisAdapters(w, "video")
	if len(vids) != 3 || vids[0].Model != "minimax-h3-i2v" || strings.Join(vids[0].Kinds, ",") != "video.generate,video.animate" ||
		strings.Join(vids[1].Kinds, ",") != "video.generate" || vids[2].Model != "wan2.2-s2v" || strings.Join(vids[2].Kinds, ",") != "video.speak" {
		t.Fatalf("video: %+v", vids)
	}
	if a := byID(Assess(gpuBox, []Found{w}))["pictures"]; !strings.HasPrefix(a.Ready, "WIS: ") {
		t.Fatalf("pictures not ready from WIS: %+v", a)
	}
	if a := byID(Assess(gpuBox, []Found{{Kind: "wis", URL: "u"}}))["pictures"]; a.Hint == "" {
		t.Fatal("no hint about the WIS key")
	}
}
