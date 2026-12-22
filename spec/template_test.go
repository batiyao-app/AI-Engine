package spec

import (
	"encoding/json"
	"io/fs"
	"strconv"
	"strings"
	"testing"
)

// Owner, 2026-12-22 (§151.31): one template format for templates Batiyao
// hosts and AI Engine suppliers' template tools, with the app's additions
// (H): slots that allow less, when_missing, still_at_ms, ai_label_box,
// shared fonts, clean-plate covers and PreviewOverlay.

func templateSample(t *testing.T, base string) (card, layout []byte) {
	t.Helper()
	card, err := files.ReadFile("v1/samples/templates/valid/" + base + ".card.json")
	if err != nil {
		t.Fatal(err)
	}
	layout, _ = files.ReadFile("v1/samples/templates/valid/" + base + ".layout.json")
	return card, layout
}

func TestTemplateSamples(t *testing.T) {
	s, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	audience := map[string]string{"diwali-lamps": "all", "diwali-lamps-ai": "adults", "birthday-balloons": "all", "kite-festival": "adults", "rangoli-face-low": "adults", "good-morning-top": "adults", "rangoli-layout": "adults"}
	for base, want := range audience {
		card, layout := templateSample(t, base)
		if err := s.CheckTemplate(card); err != nil {
			t.Errorf("%s: card refused: %v", base, err)
		}
		if layout != nil {
			if err := s.CheckLayout(layout, card); err != nil {
				t.Errorf("%s: layout refused: %v", base, err)
			}
			if strings.Contains(string(card), `"package"`) {
				if err := s.CheckTemplatePackage(card, layout); err != nil {
					t.Errorf("%s: package refused: %v", base, err)
				}
			}
		}
		if got, _ := s.TemplateAudience(card); got != want {
			t.Errorf("%s: audience %s, want %s", base, got, want)
		}
		raw, _ := files.ReadFile("v1/samples/templates/valid/" + base + ".inputs.json")
		var makes map[string]json.RawMessage
		_ = json.Unmarshal(raw, &makes)
		for name, in := range makes {
			if err := s.CheckTemplateInputs(card, in); err != nil {
				t.Errorf("%s, %s: %v", base, name, err)
			}
		}
	}

	card, layout := templateSample(t, "diwali-lamps")
	// The name alone, or nothing: the photo and the name are never required here.
	if err := s.CheckTemplateInputs(card, []byte(`{"photo": {"url": "https://api.batiyao.com/x", "mime_type": "image/gif"}}`)); err == nil {
		t.Error("a GIF photo accepted")
	}
	if err := s.CheckTemplateInputs(card, []byte(`{"name": "`+strings.Repeat("a", 41)+`"}`)); err == nil {
		t.Error("a name over the card's maxLength accepted")
	}
	if err := s.CheckTemplateInputs(card, []byte(`{"age": 7}`)); err == nil {
		t.Error("an input that isn't a slot accepted")
	}
	// The picture version: a video template's still frame, and the cover's.
	over, err := s.PreviewOverlay(card, layout)
	if err != nil {
		t.Fatal(err)
	}
	var o struct {
		At     int `json:"at_ms"`
		Layers []struct {
			Type        string            `json:"type"`
			Text        string            `json:"text"`
			WhenMissing string            `json:"when_missing"`
			Source      map[string]string `json:"source"`
		} `json:"layers"`
	}
	_ = json.Unmarshal(over, &o)
	got := []string{strconv.Itoa(o.At)}
	for _, l := range o.Layers {
		got = append(got, l.Type+":"+l.Source["slot"]+l.Text+":"+l.WhenMissing)
	}
	if strings.Join(got, " | ") != "5000 | photo:photo:hide | text:{greeting}:replace | text:{name}:hide" {
		t.Errorf("overlay: %s", strings.Join(got, " | "))
	}
	if strings.Contains(string(over), "start_ms") || strings.Contains(string(over), "sparkles") {
		t.Errorf("overlay keeps timing or a layer that draws no slot: %s", over)
	}
	pkg, fonts, _ := s.LayoutFiles(layout)
	if strings.Join(pkg, ",") != "diya-dhun.m4a,lamps.mp4,sparkles.png" || strings.Join(fonts, ",") != "noto-sans-devanagari-bold,noto-sans-devanagari-regular" {
		t.Errorf("layout files %v, fonts %v", pkg, fonts)
	}

	// A supplier's template tool: its inputSchema is the card's slots.
	kite, _ := templateSample(t, "kite-festival")
	schema, err := s.TemplateInputSchema(kite)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CheckTemplateTool(kite, "tpl_kite_festival", schema); err != nil {
		t.Errorf("its own inputSchema refused: %v", err)
	}
	if err := s.CheckTemplateTool(kite, "kite-v2", schema); err == nil {
		t.Error("a model other than the card's id accepted")
	}
	if err := s.CheckTemplateTool(kite, "tpl_kite_festival", []byte(`{"type":"object","properties":{"name":{"type":"string"}},"required":["name"]}`)); err == nil {
		t.Error("an inputSchema without the card's photo accepted")
	}
	if err := s.CheckTemplateTool(card, "tpl_diwali_lamps_01", schema); err == nil || !strings.Contains(err.Error(), `this one says "batiyao"`) {
		t.Errorf("a Batiyao card for a tool: %v", err)
	}
	// The constraints are the card's: a longer name isn't the same tool.
	looser := strings.Replace(string(schema), `"maxLength":40`, `"maxLength":80`, 1)
	if looser == string(schema) {
		t.Fatal("the sample's name has no maxLength 40")
	}
	if err := s.CheckTemplateTool(kite, "tpl_kite_festival", json.RawMessage(looser)); err == nil || !strings.Contains(err.Error(), "maxLength 80; the card's slot has 40") {
		t.Errorf("a tool with a longer name: %v", err)
	}
	described := strings.Replace(string(schema), `"What the person asked for, in their own words."`, `"Your name, as it should appear."`, 1)
	if err := s.CheckTemplateTool(kite, "tpl_kite_festival", json.RawMessage(described)); err != nil {
		t.Errorf("another description refused: %v", err)
	}
	if err := s.CheckToolSchema(TemplateKind, schema); err == nil {
		t.Error("a template tool checked without its card")
	}
	cases, err := s.TemplateCases(kite)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, c := range cases {
		names = append(names, c.Name)
		if !strings.Contains(string(c.Arguments), `"name":"Asha"`) || strings.Contains(string(c.Arguments), "api.batiyao.com") {
			t.Errorf("%s: arguments aren't inline with the sample name", c.Name)
		}
	}
	if strings.Join(names, " | ") != "no optional slots | with friends, 1 friends | with friends, 2 friends | with photo | with friends, photo, 1 friends | with friends, photo, 2 friends" {
		t.Errorf("cases: %s", strings.Join(names, " | "))
	}
	// A picture of the wrong size isn't the card's output.
	png, _ := files.ReadFile("v1/samples/media/picture.png")
	birthday, _ := templateSample(t, "birthday-balloons")
	result := json.RawMessage(`{"kind":"template","spec":"1.7","model":{"name":"x","version":"1","hash":"sha256:` + strings.Repeat("0", 64) + `"}}`)
	if err := s.CheckTemplateOutput(birthday, result, []ResultFile{{Name: "a.png", MimeType: "image/png", Data: png}}); err == nil || !strings.Contains(err.Error(), "1080 by 1350") {
		t.Errorf("a 512 by 512 picture: %v", err)
	}
	// One file and no text.
	withText := json.RawMessage(strings.Replace(string(result), `"spec":"1.7"`, `"spec":"1.7","text":"Here is your card!"`, 1))
	if err := s.CheckTemplateOutput(birthday, withText, []ResultFile{{Name: "a.png", MimeType: "image/png", Data: png}}); err == nil || !strings.Contains(err.Error(), "no text") {
		t.Errorf("a result with text: %v", err)
	}
	if got := s.TemplateMusic(kite); got != "author_owned" {
		t.Errorf("music %q", got)
	}
}

// Each invalid sample is a valid one with some values set (null removes
// one), and is refused with the reason it gives.
func TestTemplateInvalidSamples(t *testing.T) {
	s, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	entries, _ := fs.ReadDir(files, "v1/samples/templates/invalid")
	if len(entries) < 30 {
		t.Fatalf("%d invalid template samples", len(entries))
	}
	for _, e := range entries {
		raw, _ := files.ReadFile("v1/samples/templates/invalid/" + e.Name())
		var bad struct {
			Base  string                     `json:"base"`
			Set   map[string]json.RawMessage `json:"set"`
			Error string                     `json:"error"`
		}
		if err := json.Unmarshal(raw, &bad); err != nil {
			t.Fatalf("%s: %v", e.Name(), err)
		}
		card, layout := templateSample(t, bad.Base)
		doc := map[string]any{}
		var c, l any
		_ = json.Unmarshal(card, &c)
		if layout != nil {
			_ = json.Unmarshal(layout, &l)
		}
		doc["card"], doc["layout"] = c, l
		for path, v := range bad.Set {
			setPointer(t, doc, path, v)
		}
		card, _ = json.Marshal(doc["card"])
		err := s.CheckTemplate(card)
		if err == nil && layout != nil {
			// A supplier's layout is checked with its package (1.12).
			layout, _ = json.Marshal(doc["layout"])
			if strings.Contains(string(card), `"package"`) {
				err = s.CheckTemplatePackage(card, layout)
			} else if strings.HasPrefix(strings.Join(keys(bad.Set), ""), "/layout") {
				err = s.CheckLayout(layout, card)
			}
		}
		if err == nil {
			t.Errorf("%s: accepted", e.Name())
		} else if !strings.Contains(err.Error(), bad.Error) {
			t.Errorf("%s: refused for %q, want %q", e.Name(), err, bad.Error)
		}
	}
}

func keys(m map[string]json.RawMessage) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

// setPointer sets a JSON pointer's value; null removes it.
func setPointer(t *testing.T, doc map[string]any, path string, v json.RawMessage) {
	t.Helper()
	parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
	var cur any = doc
	for i, p := range parts {
		last := i == len(parts)-1
		var val any
		_ = json.Unmarshal(v, &val)
		switch c := cur.(type) {
		case map[string]any:
			if !last {
				cur = c[p]
			} else if val == nil {
				delete(c, p)
			} else {
				c[p] = val
			}
		case []any:
			n, err := strconv.Atoi(p)
			if err != nil || n >= len(c) {
				t.Fatalf("%s: no %s", path, p)
			}
			if !last {
				cur = c[n]
			} else {
				c[n] = val
			}
		default:
			t.Fatalf("%s: can't set %s", path, p)
		}
	}
}
