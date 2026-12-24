package spec

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The cases in v1/samples/notes are the listing notes each machine must
// get (PLATFORM_REQUIREMENTS §161.3 A), in order. "…" in about stands for
// any words (the checker's own, or Batiyao's version).
func TestListingNoteSamples(t *testing.T) {
	s, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	paths, _ := filepath.Glob("v1/samples/notes/*.json")
	if len(paths) < 7 {
		t.Fatalf("%d note samples", len(paths))
	}
	for _, p := range paths {
		t.Run(filepath.Base(p), func(t *testing.T) {
			raw, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			var c struct {
				EngineSpec string        `json:"engine_spec"`
				Tools      []ListedTool  `json:"tools"`
				Notes      []ListingNote `json:"notes"`
			}
			if err := json.Unmarshal(raw, &c); err != nil {
				t.Fatal(err)
			}
			got := s.ListingNotes(c.EngineSpec, c.Tools)
			if len(got) != len(c.Notes) {
				t.Fatalf("%d notes, want %d: %+v", len(got), len(c.Notes), got)
			}
			for i, w := range c.Notes {
				g := got[i]
				if g.Code != w.Code || g.Level != w.Level || g.Kind != w.Kind || g.Model != w.Model || g.Tool != w.Tool || len(g.About) != len(w.About) {
					t.Errorf("note %d: %+v, want %+v", i+1, g, w)
					continue
				}
				for k, v := range w.About {
					if gv := g.About[k]; gv == "" || (v != "…" && gv != v) {
						t.Errorf("note %d: about.%s %q, want %q", i+1, k, gv, v)
					}
				}
				if g.Text == "" {
					t.Errorf("note %d has no text", i+1)
				}
			}
		})
	}
}

func TestOtherNamesOnlyOnOptionalInputs(t *testing.T) {
	s, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if got := s.OtherNamesOf("video.animate", "end_image"); len(got) == 0 || got[0] != "last_image" {
		t.Errorf("end_image's other names: %v", got)
	}
	if got := s.OtherNamesOf("video.generate", "reference_images"); len(got) == 0 {
		t.Errorf("reference_images has no other names")
	}
	if got := s.OtherNamesOf("video.animate", "image"); len(got) != 0 {
		t.Errorf("image has other names: %v", got)
	}
	if !olderSpec("1.9", "1.15") || olderSpec("1.15", "1.15") || olderSpec("2.0", "1.15") || olderSpec("x", "1.15") {
		t.Error("olderSpec")
	}
}

// A supplier's look (a template tool whose card has a sentence) isn't
// offered until §162.13, and its note says so.
func TestSupplierLookIsNotListedYet(t *testing.T) {
	s, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := files.ReadFile("v1/samples/templates/valid/good-morning-top.card.json")
	if err != nil {
		t.Fatal(err)
	}
	tool := func(card []byte) ListedTool {
		var id struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(card, &id)
		sch, err := s.TemplateInputSchema(card)
		if err != nil {
			t.Fatal(err)
		}
		return ListedTool{Name: "mine/good_morning", Kind: TemplateKind, Model: id.ID, InputSchema: sch, Template: card}
	}
	if notes := s.ListingNotes(Version, []ListedTool{tool(raw)}); len(notes) != 0 {
		t.Fatalf("the template itself: %+v", notes)
	}
	var c map[string]any
	_ = json.Unmarshal(raw, &c)
	c["sentence"] = map[string]string{"en": "Good morning from {name}, with {photo}", "hi": "{name} की ओर से सुप्रभात, {photo} के साथ"}
	look, _ := json.Marshal(c)
	if err := s.CheckTemplate(look); err != nil {
		t.Fatalf("the look's card: %v", err)
	}
	notes := s.ListingNotes(Version, []ListedTool{tool(look)})
	if len(notes) != 1 || notes[0].Code != NoteToolNotListed || !strings.Contains(notes[0].About["problem"], "doesn't offer looks from suppliers yet") {
		t.Errorf("%+v", notes)
	}
}
