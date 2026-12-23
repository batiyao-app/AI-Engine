package spec

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"strings"
	"testing"
)

// A stand-in font: right first bytes, no glyphs. RenderCases only carries it.
var fakeFont = FontFile{Data: append([]byte{0, 1, 0, 0}, make([]byte, 60)...), MimeType: "font/ttf"}

func TestRenderCases(t *testing.T) {
	s, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	ids, err := s.RenderFonts()
	if err != nil || len(ids) == 0 {
		t.Fatalf("RenderFonts: %v %v", ids, err)
	}
	fonts := map[string]FontFile{}
	for _, id := range ids {
		fonts[id] = fakeFont
	}
	cases, err := s.RenderCases(fonts)
	if err != nil {
		t.Fatal(err)
	}
	// diwali-lamps's greeting has recolor (1.14): Batiyao leaves it out
	// before a renderer draws, and so do the samples.
	for _, c := range cases {
		if strings.Contains(string(c.Arguments), `"recolor"`) {
			t.Errorf("%s: a render sample carries recolor", c.Name)
		}
	}
	card, layout := templateSample(t, "diwali-lamps")
	if !strings.Contains(string(layout), `"recolor": true`) {
		t.Fatal("diwali-lamps's layout has no recolor")
	}
	if over, err := s.PreviewOverlay(card, layout); err != nil || strings.Contains(string(over), "recolor") {
		t.Errorf("overlay %s, %v: recolor is the layout's, not the overlay's", over, err)
	}
	d, err := s.MCPKind(RenderKind)
	if err != nil {
		t.Fatal(err)
	}
	var schema map[string]any
	_ = json.Unmarshal(d.InputSchema, &schema)
	sch, err := compileWithCommon(schema)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, c := range cases {
		names = append(names, c.Name)
		inst, _ := jsonUnmarshalAny(c.Arguments)
		if err := sch.Validate(inst); err != nil {
			t.Errorf("%s: the arguments don't fit the inputSchema: %v", c.Name, err)
		}
		var in struct {
			Layout json.RawMessage `json:"layout"`
			Files  map[string]any  `json:"files"`
			Fonts  map[string]any  `json:"fonts"`
			Slots  map[string]any  `json:"slots"`
			Steps  map[string]any  `json:"steps"`
		}
		_ = json.Unmarshal(c.Arguments, &in)
		files, fontIDs, err := s.LayoutFiles(in.Layout)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range files {
			if in.Files[f] == nil {
				t.Errorf("%s: no file %s", c.Name, f)
			}
		}
		for _, f := range fontIDs {
			if in.Fonts[f] == nil {
				t.Errorf("%s: no font %s", c.Name, f)
			}
		}
		if strings.HasPrefix(c.Name, "diwali-lamps-ai,") && in.Steps["move"] == nil {
			t.Errorf("%s: no result for the step move", c.Name)
		}
	}
	got := strings.Join(names, " | ")
	for _, want := range []string{"birthday-balloons, picture", "birthday-balloons, picture, no slots", "diwali-lamps, video", "diwali-lamps, picture", "diwali-lamps-ai, video", "rangoli-layout, video"} {
		if !strings.Contains(" | "+got+" | ", " | "+want+" | ") {
			t.Errorf("no case %q in %s", want, got)
		}
	}
	if strings.Contains(got, "birthday-balloons, video") {
		t.Errorf("a picture canvas has no video: %s", got)
	}
	delete(fonts, ids[0])
	if _, err := s.RenderCases(fonts); err == nil || !strings.Contains(err.Error(), "no font "+ids[0]) {
		t.Errorf("a missing font: %v", err)
	}
	if _, err := s.Cases(RenderKind, "", nil); err == nil {
		t.Error("Cases gave calls for template.render")
	}
}

func jsonUnmarshalAny(b []byte) (any, error) {
	var v any
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	return v, d.Decode(&v)
}

func TestCheckRenderOutput(t *testing.T) {
	s, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	pic := func(w, h int) []byte {
		var b bytes.Buffer
		_ = png.Encode(&b, image.NewRGBA(image.Rect(0, 0, w, h)))
		return b.Bytes()
	}
	args := func(output string) json.RawMessage {
		return json.RawMessage(`{"output":"` + output + `","layout":{"canvas":{"width":720,"height":1280,"fps":30,"duration_ms":5000,"still_at_ms":2500}}}`)
	}
	res := json.RawMessage(`{"kind":"template.render","spec":"1.13","model":{"name":"x","version":"1","hash":"sha256:` + strings.Repeat("0", 64) + `"}}`)
	clip, _ := files.ReadFile("v1/samples/media/clip.mp4")
	for _, c := range []struct {
		name, output string
		f            ResultFile
		want         string
	}{
		{"picture", "picture", ResultFile{MimeType: "image/png", Data: pic(720, 1280)}, ""},
		{"wrong size", "picture", ResultFile{MimeType: "image/png", Data: pic(512, 512)}, "the picture is 512 by 512; the canvas is 720 by 1280"},
		{"video for picture", "picture", ResultFile{MimeType: "video/mp4", Data: clip}, "the picture version was asked for"},
		{"picture for video", "video", ResultFile{MimeType: "image/png", Data: pic(720, 1280)}, "a video was asked for"},
		{"video", "video", ResultFile{MimeType: "video/mp4", Data: clip}, ""},
	} {
		err := s.CheckRenderOutput(args(c.output), res, []ResultFile{c.f})
		if (c.want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
	if FontType(fakeFont.Data) != "font/ttf" || FontType([]byte("OTTO....")) != "font/otf" || FontType([]byte("<html>")) != "" {
		t.Error("FontType")
	}
	_ = base64.StdEncoding
}
