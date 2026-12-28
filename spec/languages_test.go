package spec

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// Tool Spec 1.20 (owner, 2026-12-28: "support languages supported by a
// engine and model provider").
func TestLanguages(t *testing.T) {
	for raw, want := range map[string][]string{
		`["hi", "my"]`:          {"hi", "my"},
		`["*"]`:                 {"*"},
		`["bho", "mai", "yue"]`: {"bho", "mai", "yue"},
		`[]`:                    {},
		`null`:                  nil,
	} {
		if got, err := Languages(json.RawMessage(raw)); err != nil || !slices.Equal(got, want) {
			t.Errorf("%s: %v, %v", raw, got, err)
		}
	}
	for raw, want := range map[string]string{
		`"hi"`:         "must be a list",
		`["hi", 1]`:    "must be a list",
		`{"hi": 1}`:    "must be a list",
		`["*", "hi"]`:  `write ["*"] alone`,
		`["*", "*"]`:   `write ["*"] alone`,
		`["pt-BR"]`:    "write pt,",
		`["HI"]`:       "write hi,",
		`["zh_Hant"]`:  "write zh,",
		`["HIN"]`:      "write hi,",
		`["hindi"]`:    "isn't a language code",
		`[""]`:         "isn't a language code",
		`["hin"]`:      "write hi",
		`["en","mya"]`: "write my",
		`["bur"]`:      "write my", // the other three-letter code of Burmese
		`["ger"]`:      "write de",
		`["cmn"]`:      "write zh",
		`["en","fil"]`: "write tl",
	} {
		if got, err := Languages(json.RawMessage(raw)); err == nil || got != nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, %v; want %q", raw, got, err, want)
		}
	}
}

// A phone may say "fil" or "cmn": the tool gets the code it lists, and
// everything else as it came.
func TestListedLanguage(t *testing.T) {
	for _, c := range []struct{ args, want string }{
		{`{"text":"x","language":"fil"}`, `{"language":"tl","text":"x"}`},
		{`{"language":"fil-PH"}`, `{"language":"tl-PH"}`},
		{`{"language":"cmn"}`, `{"language":"cmn"}`}, // not listed
		{`{ "language": "tl" }`, `{ "language": "tl" }`},
		{`{ "text": "x" }`, `{ "text": "x" }`},
		{`{ "language": "bho" }`, `{ "language": "bho" }`},
		{`{ "language": 7 }`, `{ "language": 7 }`},
	} {
		if got := string(ListedLanguage(json.RawMessage(c.args), []string{"tl", "bho"})); got != c.want {
			t.Errorf("%s: %s; want %s", c.args, got, c.want)
		}
	}
	for _, list := range [][]string{nil, {"*"}} {
		if got := string(ListedLanguage(json.RawMessage(`{ "language": "fil" }`), list)); got != `{ "language": "fil" }` {
			t.Errorf("%v: %s", list, got)
		}
	}
}

// Every second three-letter code points at a language that has one.
func TestOtherCodes(t *testing.T) {
	if len(otherCodes) != 22 {
		t.Errorf("%d: ISO 639-2 has 20 second codes, and cmn and fil make 22", len(otherCodes))
	}
	for three, two := range otherCodes {
		if len(three) != 3 || len(two) != 2 || twoLetters(three) != two {
			t.Errorf("%s: %s", three, two)
		}
	}
}

// A tool is tried in the first language it lists, and one that knows any
// in the sample's own: "*" never reaches a tool.
func TestTryLanguage(t *testing.T) {
	s, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		list []string
		want string
	}{{nil, "en"}, {[]string{"*"}, "en"}, {[]string{"my", "hi"}, "my"}, {[]string{"bho"}, "bho"}} {
		args, err := s.SampleArgumentsForTool("audio.speech", TryLanguage(c.list), nil)
		if err != nil || ArgumentsLanguage(args) != c.want {
			t.Errorf("%v: %s, %v; want %s", c.list, args, err, c.want)
		}
	}
	// The changing of a text has no language in its sample, and gets the
	// tool's: it isn't asked for another one in words either.
	for lang, want := range map[string]string{
		"":    `{"instruction":"Translate into Hindi.","text":"Good morning, everyone."}`,
		"hi":  `{"instruction":"Translate into Hindi.","language":"hi","text":"बतियाओ की ओर से नमस्ते।"}`,
		"bho": `{"instruction":"Make it shorter.","language":"bho","text":"Good morning, everyone."}`,
	} {
		if args, err := s.SampleArgumentsForTool("text.transform", lang, nil); err != nil || string(args) != want {
			t.Errorf("text.transform in %q: %s, %v", lang, args, err)
		}
	}
	// A long text stays in English, the language its limit is for, and names
	// one the tool knows.
	schema := json.RawMessage(`{"type":"object","properties":{"text":{"type":"string","maxLength":4000},"language":{"type":"string"}}}`)
	cases, err := s.Cases("audio.speech", "hi", schema)
	if err != nil {
		t.Fatal(err)
	}
	long := 0
	for _, c := range cases {
		if ArgumentsLanguage(c.Arguments) != "hi" {
			t.Errorf("%s is in %q", c.Name, ArgumentsLanguage(c.Arguments))
		}
		if c.Text != "" {
			if long++; !strings.Contains(string(c.Arguments), "Hello from Batiyao") {
				t.Errorf("%s isn't in English", c.Name)
			}
		}
	}
	if long != 1 {
		t.Errorf("%d long texts", long)
	}
	args, err := s.SampleArguments("image.generate")
	if err != nil || ArgumentsLanguage(args) != "" {
		t.Errorf("a picture names a language: %s, %v", args, err)
	}
}

// Every kind with a language input says what its list is about, and a
// picture says nothing with one.
func TestLanguagesMean(t *testing.T) {
	s, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range s.Kinds() {
		d, err := s.MCPKind(k.Kind)
		if err != nil {
			t.Fatal(err)
		}
		var in struct {
			Properties map[string]json.RawMessage `json:"properties"`
		}
		_ = json.Unmarshal(d.InputSchema, &in)
		if _, has := in.Properties["language"]; has && LanguagesMean(k.Kind) == "" {
			t.Errorf("%s takes a language, and its list isn't about one", k.Kind)
		}
	}
	for _, k := range []string{"video.speak", "music.layer", TemplateKind} {
		if LanguagesMean(k) == "" {
			t.Errorf("%s has no meaning for its list", k)
		}
	}
	if LanguagesMean("image.generate") != "" || LanguagesMean("video.animate") != "" {
		t.Error("a picture's list is about something")
	}
}
