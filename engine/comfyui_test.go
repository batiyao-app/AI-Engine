package engine

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/batiyao-app/AI-Engine/adapters/comfyui"
	"github.com/batiyao-app/AI-Engine/internal/comfyfake"
)

func wanMapping(f *comfyfake.Fake) *comfyui.Mapping {
	return &comfyui.Mapping{
		Name: "comfyui", URL: f.URL, Dir: f.Dir, Kind: "video.animate", Model: "wan2.2-flf2v-a14b",
		Workflow: json.RawMessage(comfyfake.WanWorkflow),
		Bind: []comfyui.Bind{{Node: "3", Input: "text", From: "prompt"}, {Node: "6", Input: "seed", From: "seed"},
			{Node: "5", Input: "length", From: "frames"}, {Node: "5", Input: "width", From: "width"}, {Node: "5", Input: "height", From: "height"},
			{Node: "1", Input: "image", From: "first_image"}, {Node: "2", Input: "image", From: "last_image"}},
		Unlink: []comfyui.Unlink{{Node: "5", Input: "end_image", Unless: "last_image"}, {Node: "5", Input: "start_image", Unless: "first_image"}},
		Output: "9", Frames: map[string]int{"5": 81}, LongSide: 832, Takes: []string{"end_image"},
	}
}

// Adding a workflow runs it once for real, checked as Batiyao checks
// results; the tool is the real model, local, and only what was ticked.
// One that fails its try isn't enrolled, and a mapping it would have
// replaced comes back.
func TestAddComfyUI(t *testing.T) {
	f := comfyfake.New(t)
	home := t.TempDir()
	e, err := Open(home)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	reports, err := e.AddComfyUI(ctx, wanMapping(f), true, func(string) {})
	if err != nil || len(reports) != 1 || reports[0].Problem != "" {
		t.Fatalf("add: %v %+v", err, reports)
	}
	cfg := e.Config()
	if len(cfg.Tools) != 1 || cfg.Tools[0].Kind != "video.animate" || cfg.Tools[0].Model != "wan2.2-flf2v-a14b" || cfg.Tools[0].Host != "" {
		t.Fatalf("tools %+v", cfg.Tools)
	}
	if len(f.Prompts()) != 1 || len(f.Leftovers()) != 0 {
		t.Errorf("try: %d runs, left %v", len(f.Prompts()), f.Leftovers())
	}
	fi, err := os.Stat(filepath.Join(home, "comfyui", "comfyui.json"))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("mapping: %v %v", fi, err)
	}

	// The same workflow made to give 2.5 s for 5: its try fails, the old
	// mapping stays.
	bad := wanMapping(f)
	bad.Frames = map[string]int{"5": 40}
	reports, err = e.AddComfyUI(ctx, bad, true, func(string) {})
	if err != nil || len(reports) != 1 || !strings.Contains(reports[0].Problem, "change the frames for 5") {
		t.Errorf("bad add: %v %+v", err, reports)
	}
	if m, _ := e.ComfyUIMapping("comfyui"); m == nil || m.Frames["5"] != 81 {
		t.Errorf("the working mapping wasn't kept: %+v", m)
	}

	// Another machine's ComfyUI is refused before anything is saved.
	other := wanMapping(f)
	other.Name, other.URL = "comfyui-gpu", "http://10.0.0.5:8188"
	if _, err := e.AddComfyUI(ctx, other, false, func(string) {}); err == nil || !strings.Contains(err.Error(), "this machine") {
		t.Errorf("another machine: %v", err)
	}

	if err := e.RemoveComfyUI("comfyui"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, "comfyui", "comfyui.json")); !os.IsNotExist(err) || len(e.Config().Tools) != 0 {
		t.Errorf("after remove: %v, tools %+v", err, e.Config().Tools)
	}
}
