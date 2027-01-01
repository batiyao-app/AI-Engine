package spec

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

// Tool Spec 1.18 (owner, 2026-12-27: "make sure that the spec allows
// partner to tell how much text can be supported"): a tool states how many
// characters it takes. For every kind that takes the person's words (owner,
// the same day: "This limit should be across all AI tools not just for
// songs").
func TestTextLimits(t *testing.T) {
	s, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	// Which inputs, and their usual lengths.
	for _, k := range s.Kinds() {
		want := map[string]int{}
		switch {
		case k.Kind == "audio.speech" || k.Kind == "audio.voice":
			want["text"] = 1200
		case k.Kind == "text.generate":
			want["prompt"] = 20000
		case k.Kind == "text.transform":
			want["instruction"], want["text"] = 4000, 100000
		case k.Family == "image" || k.Family == "video":
			want["prompt"] = 2000
		case k.Family == "music":
			want["prompt"], want["lyrics"] = 2000, 3000
		}
		if strings.HasPrefix(k.Kind, "template") || k.Kind == "audio.separate" {
			want = map[string]int{}
		}
		if got := s.UsualTexts(k.Kind); fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%s: %v, want %v", k.Kind, got, want)
		}
		if len(want) == 0 {
			continue
		}
		// The published schema copied as it is takes the usual lengths.
		d, _ := s.MCPKind(k.Kind)
		if got := s.TextLimits(k.Kind, d.InputSchema); fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%s as published: %v, want %v", k.Kind, got, want)
		}
		for name, x := range s.texts[k.Kind] {
			most := 5000
			if k.Family == "text" && name != "instruction" {
				most = 100000
			}
			if k.Kind == "text.generate" { // since 1.23
				most = 400000
			}
			if x.longest != most {
				t.Errorf("%s %s: at most %d, want %d", k.Kind, name, x.longest, most)
			}
		}
		if n := utf8.RuneCountInString(fmt.Sprint(mustSample(t, k.Kind)["prompt"])); n > LeastText {
			t.Errorf("%s: the sample's prompt has %d characters, over the least a tool may state", k.Kind, n)
		}
	}

	song, _ := s.MCPKind("music.generate")
	with := func(input, prop string) json.RawMessage {
		var m map[string]any
		_ = json.Unmarshal(song.InputSchema, &m)
		var p any
		if prop != "" {
			_ = json.Unmarshal([]byte(prop), &p)
			m["properties"].(map[string]any)[input] = p
		} else {
			delete(m["properties"].(map[string]any), input)
		}
		b, _ := json.Marshal(m)
		return b
	}
	for _, c := range []struct {
		prop string
		n    int    // what it takes
		bad  string // why it isn't listed
	}{
		{`{"type":"string","maxLength":5000}`, 5000, ""},
		{`{"type":"string","maxLength":1000}`, 1000, ""},
		{`{"type":"string","maxLength":1000.0}`, 1000, ""},
		{`{"type":"string","maxLength":100}`, 100, ""},
		{`{"type":"string"}`, 3000, ""},
		{`{"type":"string","maxLength":8500}`, 5000, ""}, // counts as the most, never delists
		{`{"type":"string","maxLength":1e300}`, 5000, ""},
		{`{"anyOf":[{"type":"string","maxLength":400},{"type":"null"}]}`, 3000, ""},
		{`{"type":"string","maxLength":99}`, 3000, "at least 100 characters"},
		{`{"type":"string","maxLength":-1}`, 3000, "at least 100 characters"},
		{`{"type":"string","maxLength":1000.5}`, 3000, "whole number"},
		{`{"type":"string","maxLength":"1000"}`, 3000, "whole number"},
	} {
		sch := with("lyrics", c.prop)
		if got := s.TextLimits("music.generate", sch)["lyrics"]; got != c.n {
			t.Errorf("%s: takes %d, want %d", c.prop, got, c.n)
		}
		err := s.CheckToolSchema("music.generate", sch)
		if (err == nil) != (c.bad == "") || err != nil && !strings.Contains(err.Error(), c.bad) {
			t.Errorf("%s: %v, want %q", c.prop, err, c.bad)
		}
		notes := s.ListingNotes("", []ListedTool{{Name: "gpu/song", Kind: "music.generate", Model: "m1", InputSchema: sch}})
		if listed := len(notes) == 0 || notes[0].Code != NoteToolNotListed; listed != (c.bad == "") {
			t.Errorf("%s: notes %+v", c.prop, notes)
		}
	}
	if l := s.TextLimits("music.generate", with("lyrics", "")); len(l) != 1 || l["prompt"] != 2000 {
		t.Errorf("a tool without lyrics: %v", l)
	}

	// A request may be as long as any tool may take; Fits says which tool.
	in := func(lyrics string) json.RawMessage {
		b, _ := json.Marshal(map[string]any{"prompt": "slow folk", "duration_s": 180, "lyrics": lyrics})
		return b
	}
	req := func(kind string, inputs json.RawMessage) error {
		return s.CheckRequest([]byte(fmt.Sprintf(`{"kind":%q,"spec":"1.18","inputs":%s}`, kind, inputs)))
	}
	hindi := strings.Repeat("बा", 2500) // 5,000 code points, 15,000 bytes
	if err := req("music.generate", in(hindi)); err != nil {
		t.Error(err)
	}
	if err := req("music.generate", in(hindi+"ब")); err == nil {
		t.Error("5,001 characters of lyrics accepted")
	}
	if n := s.TextLengths("music.generate", in(hindi)); n["lyrics"] != 5000 || n["prompt"] != 9 {
		t.Error(n)
	}
	five, usual := with("lyrics", `{"type":"string","maxLength":5000}`), song.InputSchema
	if err := s.Fits("music.generate", five, in(hindi)); err != nil {
		t.Error(err)
	}
	if err := s.Fits("music.generate", usual, in(strings.Repeat("a", 3000))); err != nil {
		t.Error(err)
	}
	if err := s.Fits("music.generate", usual, in(strings.Repeat("a", 3001))); err == nil || err.Error() != "this tool takes at most 3000 characters of lyrics; the request has 3001" {
		t.Error(err)
	}
	if err := s.Fits("music.generate", with("prompt", `{"type":"string","minLength":1,"maxLength":1000}`), json.RawMessage(`{"duration_s":30,"prompt":"`+strings.Repeat("a", 1001)+`"}`)); err == nil || !strings.Contains(err.Error(), "1000 characters of prompt") {
		t.Error(err)
	}
	// Text takes far more, and its instruction no more than a prompt.
	text := func(kind, name string, n int) error {
		in := map[string]any{"instruction": "Translate into English.", "text": "x", "prompt": "x"}
		delete(in, map[string]string{"text.generate": "instruction", "text.transform": "prompt"}[kind])
		if kind == "text.generate" {
			delete(in, "text")
		}
		in[name] = strings.Repeat("ब", n)
		b, _ := json.Marshal(in)
		return req(kind, b)
	}
	for _, c := range []struct {
		kind, name string
		most       int
	}{{"text.generate", "prompt", 400000}, {"text.transform", "instruction", 5000}, {"text.transform", "text", 100000}} {
		if err := text(c.kind, c.name, c.most); err != nil {
			t.Error(err)
		}
		if text(c.kind, c.name, c.most+1) == nil {
			t.Errorf("%s %s: %d characters accepted", c.kind, c.name, c.most+1)
		}
	}
	// A number written where it isn't read.
	for prop, hidden := range map[string]bool{
		`{"anyOf":[{"type":"string","maxLength":5000},{"type":"null"}]}`:                 true,
		`{"$ref":"#/$defs/Lyrics"}`:                                                      true,
		`{"anyOf":[{"$ref":"#/$defs/Lyrics"},{"type":"null"}]}`:                          true,
		`{"anyOf":[{"type":"string"},{"type":"null"}]}`:                                  false,
		`{"type":"string","maxLength":5000}`:                                             false,
		`{"maxLength":400,"anyOf":[{"type":"string","maxLength":5000},{"type":"null"}]}`: false,
	} {
		if got := s.HiddenTexts("music.generate", with("lyrics", prop)); (len(got) == 1 && got[0] == "lyrics") != hidden || len(got) > 1 {
			t.Errorf("%s: hidden %v, want %v", prop, got, hidden)
		}
	}
	// Other limits stay as they were.
	if req("video.recast", json.RawMessage(`{"image":{"url":"https://api.batiyao.com/a","mime_type":"image/png"},"video":{"url":"https://api.batiyao.com/b","mime_type":"video/mp4"},"prompt":"x","who":"`+strings.Repeat("a", 201)+`"}`)) == nil {
		t.Error("a who of 201 characters accepted")
	}

	// The apps' copy keeps the usual length, and says the most.
	app, _ := s.AppKind("music.generate")
	var doc struct {
		Properties map[string]map[string]any `json:"properties"`
	}
	_ = json.Unmarshal(app.InputSchema, &doc)
	if p := doc.Properties["prompt"]; p["maxLength"] != 2000.0 || p[Longest] != 5000.0 {
		t.Error(p)
	}
}

// A self-test sends a tool that says it takes more than usual one text of
// exactly that length, and nothing more to one that says less.
func TestLongTextCases(t *testing.T) {
	s, _ := Load()
	song, _ := s.MCPKind("music.generate")
	stated := func(prompt, lyrics int) json.RawMessage {
		var m map[string]any
		_ = json.Unmarshal(song.InputSchema, &m)
		p := m["properties"].(map[string]any)
		p["prompt"].(map[string]any)["maxLength"], p["lyrics"].(map[string]any)["maxLength"] = prompt, lyrics
		b, _ := json.Marshal(m)
		return b
	}
	usual, err := s.Cases("music.generate", "", song.InputSchema)
	if err != nil {
		t.Fatal(err)
	}
	if less, _ := s.Cases("music.generate", "", stated(1000, 400)); len(less) != len(usual) {
		t.Errorf("%d calls for a tool that takes less, %d for a usual one", len(less), len(usual))
	}
	more, err := s.Cases("music.generate", "hi", stated(1000, 4321))
	if err != nil || len(more) != len(usual)+1 {
		t.Fatalf("%d calls, want %d (%v)", len(more), len(usual)+1, err)
	}
	c := more[len(more)-1]
	var a struct {
		Prompt, Lyrics string
		Instrumental   bool
	}
	_ = json.Unmarshal(c.Arguments, &a)
	if c.Name != "4321 characters of lyrics" || utf8.RuneCountInString(a.Lyrics) != 4321 || a.Instrumental || a.Prompt == "" || strings.TrimSpace(a.Lyrics) != a.Lyrics {
		t.Errorf("%s: %d characters, %+v", c.Name, utf8.RuneCountInString(a.Lyrics), a.Prompt)
	}
	for n := 100; n < 400; n++ { // whatever the length, no blank at its end
		if l := longText(sampleLyrics, "\n", n); utf8.RuneCountInString(l) != n || strings.TrimSpace(l) != l {
			t.Fatalf("%d: %q", n, l)
		}
	}
	// Every kind with such an input can be tried at its most.
	for _, k := range s.Kinds() {
		for _, name := range s.TextInputs(k.Kind) {
			d, _ := s.MCPKind(k.Kind)
			var m map[string]any
			_ = json.Unmarshal(d.InputSchema, &m)
			x := s.texts[k.Kind][name]
			if x.longest == x.usual {
				continue
			}
			m["properties"].(map[string]any)[name].(map[string]any)["maxLength"] = x.longest
			b, _ := json.Marshal(m)
			cs, err := s.Cases(k.Kind, "", b)
			if err != nil || len(cs) == 0 || cs[len(cs)-1].Name != fmt.Sprintf("%d characters of %s", x.longest, name) || cs[len(cs)-1].Text != name {
				t.Errorf("%s %s: %v", k.Kind, name, err)
			}
		}
	}
}

func mustSample(t *testing.T, kind string) map[string]any {
	in, err := sampleInputs(kind)
	if err != nil {
		t.Fatal(err)
	}
	return in
}
