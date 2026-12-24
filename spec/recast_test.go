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
