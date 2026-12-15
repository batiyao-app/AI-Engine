package engine

import (
	"strings"
	"testing"
)

var gpuBox = System{OS: "linux", Arch: "amd64", GPUMB: 24 << 10, GPUName: "RTX 4090", MemoryMB: 64 << 10, DiskFreeMB: 500 << 10, Docker: true, DockerGPU: true}

func TestAssess(t *testing.T) {
	ollama := []Found{{Kind: "ollama", URL: "http://127.0.0.1:11434", Models: []string{"qwen2.5:1.5b"}}}

	// A small machine with Ollama: text only, and each Studio feature says why not.
	small := System{OS: "linux", Arch: "amd64", MemoryMB: 8 << 10, DiskFreeMB: 20 << 10}
	av := Assess(small, ollama)
	if av[0].Ready == "" || !av[0].Usable() {
		t.Fatalf("text not ready: %+v", av[0])
	}
	for _, a := range av[1:] {
		if a.Usable() || !strings.Contains(a.Why, "NVIDIA") {
			t.Errorf("%s on a small machine: %+v", a.Feature.ID, a)
		}
	}

	// The GPU box can run every Studio feature; without Ollama, text says why.
	av = Assess(gpuBox, nil)
	if av[0].Usable() || av[0].Why == "" {
		t.Errorf("text without a server: %+v", av[0])
	}
	for _, a := range av[1:] {
		if !a.Studio {
			t.Errorf("%s on the GPU box: %s", a.Feature.ID, a.Why)
		}
	}

	// A 12 GB card: speech fits, pictures, songs and video don't.
	mid := gpuBox
	mid.GPUMB = 12 << 10
	got := map[string]bool{}
	for _, a := range Assess(mid, nil) {
		got[a.Feature.ID] = a.Studio
	}
	if !got["speech"] || got["pictures"] || got["songs"] || got["video"] {
		t.Errorf("12 GB card: %v", got)
	}

	// Docker that can't reach the card is said plainly.
	noToolkit := gpuBox
	noToolkit.DockerGPU = false
	if a := Assess(noToolkit, nil)[4]; a.Studio || !strings.Contains(a.Why, "container toolkit") {
		t.Errorf("no toolkit: %+v", a)
	}
	// So is too little memory.
	lowRAM := gpuBox
	lowRAM.MemoryMB = 32 << 10
	if a := Assess(lowRAM, nil)[3]; a.Studio || !strings.Contains(a.Why, "48 GB of memory") {
		t.Errorf("songs with 32 GB: %+v", a)
	}
}

func TestChoose(t *testing.T) {
	small := System{OS: "linux", Arch: "amd64"}
	av := Assess(small, []Found{{Kind: "ollama", URL: "u", Models: []string{"m"}}})
	if c, err := Choose(av, ""); err != nil || strings.Join(c, ",") != "text" {
		t.Fatalf("default = %v, %v", c, err)
	}
	if _, err := Choose(av, "1,4"); err == nil || !strings.Contains(err.Error(), "can't run here") {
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
