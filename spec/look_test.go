package spec

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// Looks (§162, Tool Spec 1.15): one function turns a look and the
// person's filled-in slots into its step's request, for make, ready and
// Batiyao's test runs alike.
func TestLookRequest(t *testing.T) {
	s, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	const link = `{"url": "https://api.batiyao.com/api/v1/engine/uploads/00000000-0000-4000-8000-000000000002?exp=1&sig=x", "mime_type": "image/jpeg"}`
	type req struct {
		Kind   string         `json:"kind"`
		Spec   string         `json:"spec"`
		Inputs map[string]any `json:"inputs"`
	}
	make := func(base, slots, words string) (req, error) {
		t.Helper()
		card, _ := templateSample(t, base)
		raw, err := s.LookRequest(card, json.RawMessage(slots), words)
		var r req
		if err == nil {
			_ = json.Unmarshal(raw, &r)
		}
		return r, err
	}
	meAs := func(slots, words string) req {
		t.Helper()
		r, err := make("look-me-as", slots, words)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	r := meAs(`{"photo": `+link+`, "style": "clay"}`, "")
	if r.Kind != "image.edit" || r.Spec != Version || r.Inputs["operation"] != "restyle" ||
		r.Inputs["prompt"] != "Turn this photo into a small clay figure, soft light. Keep the same face, hair and smile. Plain background, no lettering." {
		t.Errorf("clay: %+v", r)
	}
	if imgs, _ := r.Inputs["images"].([]any); len(imgs) != 1 {
		t.Errorf("images: %v", r.Inputs["images"])
	}
	// The choice left out is the default.
	if r := meAs(`{"photo": `+link+`}`, ""); !strings.Contains(r.Inputs["prompt"].(string), "hand-drawn cartoon") {
		t.Errorf("default choice: %v", r.Inputs["prompt"])
	}
	// Changed words replace the prompt as the person wrote them, braces and all.
	if r := meAs(`{"photo": `+link+`, "style": "clay"}`, "Me as a {style} astronaut"); r.Inputs["prompt"] != "Me as a {style} astronaut" {
		t.Errorf("changed words: %v", r.Inputs["prompt"])
	}

	// Words in a blank are filled in one pass; choices give exact values.
	sc, err := make("look-short-scene", `{"words": "my {shape} dog"}`, "")
	if err != nil {
		t.Fatal(err)
	}
	if sc.Inputs["prompt"] != "my {shape} dog. Cinematic, gentle camera movement, natural light." || sc.Inputs["duration_s"] != 5.0 || sc.Inputs["aspect_ratio"] != "9:16" {
		t.Errorf("short scene: %+v", sc.Inputs)
	}
	if sc, _ := make("look-short-scene", `{"words": "fog", "length": "10s", "shape": "wide"}`, ""); sc.Inputs["duration_s"] != 10.0 || sc.Inputs["aspect_ratio"] != "16:9" {
		t.Errorf("wide and long: %+v", sc.Inputs)
	}
	// Words drawn only on the layout stay out of the request.
	fg, err := make("look-festival-greeting", `{"greeting": "Happy Diwali, Asha"}`, "")
	if err != nil {
		t.Fatal(err)
	}
	if fg.Inputs["prompt"] != "paper lanterns rising slowly into a deep blue night sky, calm and warm, no people, no lettering" || strings.Contains(mustJSON(fg), "Asha") {
		t.Errorf("festival greeting: %+v", fg.Inputs)
	}

	// Slots that don't fit name the slot.
	for slots, slot := range map[string]string{
		`{}`:                                "photo",
		`{"photo": ` + link + `, "age": 7}`: "age",
		`{"photo": ` + link + `, "style": "anime"}`:                                 "style",
		`{"photo": {"url": "https://api.batiyao.com/x", "mime_type": "image/gif"}}`: "photo",
	} {
		_, err := make("look-me-as", slots, "")
		var se *SlotError
		if !errors.As(err, &se) || se.Slot != slot {
			t.Errorf("%s: %v, want a SlotError for %s", slots, err, slot)
		}
	}
	if _, err := make("look-short-scene", `{"words": "fog"}`, strings.Repeat("a", 2001)); err == nil {
		t.Error("changed words over the prompt's limit made a request")
	}
	if _, err := make("diwali-lamps-ai", `{}`, ""); err == nil || !strings.Contains(err.Error(), "isn't a look") {
		t.Errorf("a template that isn't a look: %v", err)
	}

	card, _ := templateSample(t, "look-me-as")
	if p, err := s.LookPrompt(card); err != nil || !strings.HasPrefix(p, "Turn this photo into {style}.") {
		t.Errorf("prompt %q, %v", p, err)
	}
	schema, err := s.TemplateInputSchema(card)
	if err != nil || !strings.Contains(string(schema), `"enum":["cartoon","clay","sticker"]`) {
		t.Errorf("a Choice in an inputSchema: %s, %v", schema, err)
	}
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// A required Prompt slot with words of its own for a default may be left
// out: the look uses those words (§162.2, and so its made_from may leave it
// out too).
func TestLookRequiredSlotWithItsOwnWords(t *testing.T) {
	s, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := files.ReadFile("v1/samples/templates/valid/look-short-scene.card.json")
	if err != nil {
		t.Fatal(err)
	}
	var c map[string]any
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	words := c["slots"].(map[string]any)["properties"].(map[string]any)["words"].(map[string]any)
	words["x-batiyao-slot"].(map[string]any)["default"] = map[string]string{"en": "a quiet harbour at dawn"}
	delete(c, "made_from")
	card, _ := json.Marshal(c)
	if err := s.CheckTemplate(card); err != nil {
		t.Fatalf("a required slot with its own words needn't be in made_from: %v", err)
	}
	req, err := s.LookRequest(card, json.RawMessage(`{}`), "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(req), `"prompt":"a quiet harbour at dawn.`) {
		t.Errorf("the default words weren't used: %s", req)
	}
	// Without words of its own, it is still required.
	if _, err := s.LookRequest(raw, json.RawMessage(`{}`), ""); err == nil || !strings.Contains(err.Error(), "slot words: is required") {
		t.Errorf("a required slot without a default: %v", err)
	}
}
