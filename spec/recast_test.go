package spec

import (
	"encoding/json"
	"strings"
	"testing"
)

// Tool Spec 1.17 (owner, 2026-12-24: "Replace a person in the video from
// person in the image"): video.recast, with who optional for tools.
func TestRecast(t *testing.T) {
	s, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	k, err := s.MCPKind("video.recast")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(k.OptionalInputs, ",") != "who" {
		t.Errorf("optional inputs: %v", k.OptionalInputs)
	}

	// A tool without who is listed; Batiyao sends it no request naming one.
	var schema map[string]any
	_ = json.Unmarshal(k.InputSchema, &schema)
	delete(schema["properties"].(map[string]any), "who")
	without, _ := json.Marshal(schema)
	if err := s.CheckToolSchema("video.recast", without); err != nil {
		t.Fatalf("a tool without who refused: %v", err)
	}
	if err := s.CheckToolSchema("video.recast", k.InputSchema); err != nil {
		t.Fatalf("the published schema refused: %v", err)
	}
	in := func(extra string) json.RawMessage {
		return json.RawMessage(`{"image": {"data": "AA==", "mime_type": "image/png"}, "video": {"data": "AA==", "mime_type": "video/mp4"}, "prompt": "me instead of him"` + extra + `}`)
	}
	if err := s.Fits("video.recast", without, in(`, "who": "the man on the left"`)); err == nil || !strings.Contains(err.Error(), "who") {
		t.Errorf("who sent to a tool without it: %v", err)
	}
	if err := s.Fits("video.recast", without, in(``)); err != nil {
		t.Errorf("a request without who: %v", err)
	}
	if err := s.Fits("video.recast", k.InputSchema, in(`, "who": "the man on the left"`)); err != nil {
		t.Errorf("who to a tool that lists it: %v", err)
	}

	// Its test calls send the invented sample person, not the test pattern.
	cases, err := s.Cases("video.recast", "en", k.InputSchema)
	if err != nil {
		t.Fatal(err)
	}
	var first map[string]struct {
		Name     string `json:"name"`
		MimeType string `json:"mime_type"`
	}
	_ = json.Unmarshal(cases[0].Arguments, &first)
	if first["image"].Name != "person-market.jpg" || first["image"].MimeType != "image/jpeg" || first["video"].Name != "walk.mp4" {
		t.Errorf("sample files: %+v", first)
	}

	// selftest tries it with who and without.
	for _, c := range []struct {
		tool json.RawMessage
		want []string
	}{{k.InputSchema, []string{"no optional inputs", "with who"}}, {without, []string{"no optional inputs"}}} {
		cases, err := s.Cases("video.recast", "en", c.tool)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, x := range cases {
			names = append(names, x.Name)
		}
		if strings.Join(names, "|") != strings.Join(c.want, "|") {
			t.Errorf("cases %v, want %v", names, c.want)
		}
	}
}

// A sample's file that names one of the sample media gets that file (the
// recast sample's person); any other name gets a file of its type.
func TestOwnSampleFile(t *testing.T) {
	in := map[string]any{
		"image": map[string]any{"url": "https://api.batiyao.com/x", "mime_type": "image/png", "name": "picture2.png"},
		"video": map[string]any{"url": "https://api.batiyao.com/y", "mime_type": "video/mp4", "name": "wedding.mp4"},
		"wrong": map[string]any{"url": "https://api.batiyao.com/z", "mime_type": "video/mp4", "name": "picture.png"},
	}
	raw, err := inlineArgs(in, "")
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]struct {
		Name     string `json:"name"`
		MimeType string `json:"mime_type"`
	}
	_ = json.Unmarshal(raw, &got)
	if got["image"].Name != "picture2.png" || got["video"].Name != "clip.mp4" || got["wrong"].Name != "clip.mp4" {
		t.Errorf("files: %+v", got)
	}
}
