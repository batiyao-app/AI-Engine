package engine

import (
	"testing"

	"github.com/batiyao-app/AI-Engine/spec"
)

// add and selftest print Batiyao's listing notes for the whole machine; a
// server tried before it is added stands in for its old tools, after the
// others, as it would be once added.
func TestListingNotesForTheMachine(t *testing.T) {
	e, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	d, err := e.spec.MCPKind("image.generate")
	if err != nil {
		t.Fatal(err)
	}
	draw := func(server, name, model string) EnrolledTool {
		return EnrolledTool{Server: server, Name: name, Kind: "image.generate", Model: model, InputSchema: d.InputSchema}
	}
	e.cfg.Tools = []EnrolledTool{draw("comfy", "draw", "flux-dev"), draw("other", "draw", "sdxl")}
	if n := e.ListingNotes(nil); len(n) != 0 {
		t.Fatalf("notes for two models: %+v", n)
	}
	// Trying a server with a second flux-dev: it comes after comfy's.
	n := e.ListingNotes([]EnrolledTool{draw("new", "draw", "flux-dev")})
	if len(n) != 1 || n[0].Code != spec.NoteSameModelTwice || n[0].Tool != "new/draw" || n[0].About["listed"] != "comfy/draw" {
		t.Fatalf("notes: %+v", n)
	}
	// Trying "other" again with flux-dev replaces its sdxl tool.
	n = e.ListingNotes([]EnrolledTool{draw("other", "draw2", "flux-dev")})
	if len(n) != 1 || n[0].Tool != "other/draw2" {
		t.Fatalf("notes after replacing other's tools: %+v", n)
	}
}
