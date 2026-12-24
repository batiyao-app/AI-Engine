package spec

import (
	"encoding/json"
	"strings"
	"testing"
)

// animateTool is the published video.animate inputSchema, with frame
// narrowed to frames when any are given.
func animateTool(t *testing.T, s *Spec, frames ...any) json.RawMessage {
	t.Helper()
	d, err := s.MCPKind("video.animate")
	if err != nil {
		t.Fatal(err)
	}
	var schema map[string]any
	if err := json.Unmarshal(d.InputSchema, &schema); err != nil {
		t.Fatal(err)
	}
	if frames != nil {
		schema["properties"].(map[string]any)["frame"].(map[string]any)["enum"] = frames
	}
	raw, _ := json.Marshal(schema)
	return raw
}

// Tool Spec 1.16: a video.animate tool that can't close a video on the
// picture narrows frame to ["first"], and a narrowed frame keeps first.
func TestFrameNarrowed(t *testing.T) {
	s, err := Load()
	if err != nil {
		t.Fatal(err)
	}

	// Left out, frame means first, not "unknown"; duration_s has no default.
	if d, ok := s.Default("video.animate", "frame"); !ok || d != "first" {
		t.Errorf("frame's default: %v %v, want first", d, ok)
	}
	if d, ok := s.Default("video.animate", "duration_s"); ok {
		t.Errorf("duration_s has a default: %v", d)
	}

	first := animateTool(t, s, "first")
	if err := s.CheckToolSchema("video.animate", first); err != nil {
		t.Fatalf("frame [first] refused: %v", err)
	}
	if got := s.Choices("video.animate", first)["frame"]; len(got) != 1 || got[0] != "first" {
		t.Errorf("choices: %v", got)
	}

	// ["last"] alone is refused, in a plain sentence that says what to list.
	err = s.CheckToolSchema("video.animate", animateTool(t, s, "last"))
	if err == nil {
		t.Fatal("frame [last] accepted")
	}
	for _, w := range []string{"leaves frame out means first", "must keep first", `{"enum":["first","last"]}`} {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("%q lacks %q", err, w)
		}
	}
	if err := s.CheckToolSchema("video.animate", animateTool(t, s)); err != nil {
		t.Fatalf("the published schema refused: %v", err)
	}

	// Only the enum narrows: default may stay as published or go, never change.
	withFrame := func(f map[string]any) json.RawMessage {
		var schema map[string]any
		_ = json.Unmarshal(animateTool(t, s), &schema)
		schema["properties"].(map[string]any)["frame"] = f
		raw, _ := json.Marshal(schema)
		return raw
	}
	if err := s.CheckToolSchema("video.animate", withFrame(map[string]any{"type": "string", "enum": []any{"first"}})); err != nil {
		t.Errorf("frame [first] without its default refused: %v", err)
	}
	err = s.CheckToolSchema("video.animate", withFrame(map[string]any{"type": "string", "enum": []any{"first", "last"}, "default": "last"}))
	if err == nil || !strings.Contains(err.Error(), `keep "default": "first" or leave it out`) {
		t.Errorf("a default of last: %v", err)
	}

	in := func(extra string) json.RawMessage {
		return json.RawMessage(`{"image": {"data": "AA==", "mime_type": "image/png"}, "prompt": "wave", "duration_s": 5` + extra + `}`)
	}
	for _, c := range []struct {
		tool    json.RawMessage
		inputs  json.RawMessage
		fits    bool
		because string
	}{
		{first, in(``), true, "left out means first"},
		{first, in(`, "frame": "first"`), true, ""},
		{first, in(`, "frame": "last"`), false, "frame first only"},
		{animateTool(t, s), in(`, "frame": "last"`), true, ""},
		{animateTool(t, s), in(``), true, ""},
	} {
		err := s.Fits("video.animate", c.tool, c.inputs)
		if (err == nil) != c.fits || (err != nil && !strings.Contains(err.Error(), c.because)) {
			t.Errorf("%s: %v, want fits %v (%s)", c.inputs, err, c.fits, c.because)
		}
	}

	// selftest and check try a narrowed tool only with its frames.
	for _, c := range []struct {
		tool json.RawMessage
		last bool
	}{{first, false}, {animateTool(t, s), true}} {
		cases, err := s.Cases("video.animate", "en", c.tool)
		if err != nil {
			t.Fatal(err)
		}
		last := false
		for _, k := range cases {
			var a map[string]any
			_ = json.Unmarshal(k.Arguments, &a)
			if a["frame"] == "last" {
				last = true
			}
		}
		if last != c.last {
			t.Errorf("a case with frame last: %v, want %v (%d cases)", last, c.last, len(cases))
		}
	}
}
