package spec

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"unicode/utf8"
)

// Tool Spec 1.23 (owner, 2027-01-01: "allow the engine to tell the models
// context window size").

func contextSample(t *testing.T, name string, to any) {
	t.Helper()
	b, err := os.ReadFile("v1/samples/context/" + name)
	if err == nil {
		err = json.Unmarshal(b, to)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func TestContextStatements(t *testing.T) {
	s := loaded(t)
	type statement struct {
		Name, Kind string
		Value      json.RawMessage
	}
	var f struct {
		Read    []statement
		NotRead []statement `json:"not_read"`
	}
	contextSample(t, "statements.json", &f)
	if len(f.Read) < 5 || len(f.NotRead) < 10 {
		t.Fatalf("%d and %d cases", len(f.Read), len(f.NotRead))
	}
	notes := func(c statement) []ListingNote {
		d, err := s.MCPKind(c.Kind)
		if err != nil {
			t.Fatal(err)
		}
		return s.ListingNotes("", []ListedTool{{Name: "o/t", Kind: c.Kind, Model: "m1", InputSchema: d.InputSchema, Context: c.Value}})
	}
	for _, c := range f.Read {
		var want struct{ Window, Answer float64 }
		_ = json.Unmarshal(c.Value, &want)
		got, err := s.ToolContext(c.Kind, c.Value)
		if err != nil || got == nil || float64(got.Window) != want.Window || float64(got.Answer) != want.Answer {
			t.Errorf("%s: %+v, %v", c.Name, got, err)
		}
		if n := notes(c); len(n) != 0 {
			t.Errorf("%s: notes %+v", c.Name, n)
		}
	}
	for _, c := range f.NotRead {
		if got, err := s.ToolContext(c.Kind, c.Value); err == nil || got != nil {
			t.Errorf("%s: read as %+v", c.Name, got)
		}
		if n := notes(c); len(n) != 1 || n[0].Code != NoteMetaNotRead || n[0].About["meta"] != ContextMeta {
			t.Errorf("%s: notes %+v", c.Name, n)
		}
	}
	for _, nothing := range []string{"", "null", " null "} {
		if got, err := s.ToolContext("text.generate", json.RawMessage(nothing)); got != nil || err != nil {
			t.Errorf("%q: %+v, %v", nothing, got, err)
		}
	}
}

func TestEstimateTokens(t *testing.T) {
	var f struct {
		Cases []struct {
			Name, Text string
			Tokens     int
		}
	}
	contextSample(t, "tokens.json", &f)
	for _, c := range f.Cases {
		if got := EstimateTokens(c.Text); got != c.Tokens {
			t.Errorf("%s: %d, want %d", c.Name, got, c.Tokens)
		}
	}
}

// withMax is a text kind's schema with a maxLength of the tool's own.
func withMax(t *testing.T, s *Spec, kind, input string, n int) json.RawMessage {
	t.Helper()
	d, err := s.MCPKind(kind)
	if err != nil {
		t.Fatal(err)
	}
	if n == 0 {
		return d.InputSchema
	}
	var m map[string]any
	_ = json.Unmarshal(d.InputSchema, &m)
	m["properties"].(map[string]any)[input].(map[string]any)["maxLength"] = n
	b, _ := json.Marshal(m)
	return b
}

func TestContextCase(t *testing.T) {
	s := loaded(t)
	for _, c := range []struct {
		kind           string
		window, answer int
		most           int  // the tool's own maxLength; 0: as published
		tokens         bool // the window is what ends the text, not its length
	}{
		{"text.generate", 2048, 1024, 0, true},
		{"text.generate", 4096, 1, 0, true},
		{"text.generate", 32768, 4096, 0, false},
		{"text.generate", 32768, 4096, 200000, true},
		{"text.generate", 32768, 8192, 98304, false}, // as the example states it
		{"text.generate", 272000, 8192, 400000, false},
		{"text.generate", 2000000, 8192, 9999999, false},
		{"text.generate", 32768, 4096, 400, false},
		{"text.transform", 8192, 2048, 0, true},
		{"text.transform", 128000, 8192, 0, false},
	} {
		name := fmt.Sprintf("%s %d/%d, %d characters", c.kind, c.window, c.answer, c.most)
		input := contextInput(c.kind)
		schema := withMax(t, s, c.kind, input, c.most)
		cs, err := s.ContextCase(c.kind, Context{c.window, c.answer}, schema)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		var in map[string]any
		_ = json.Unmarshal(cs.Arguments, &in)
		text := in[input].(string)
		n, limit := utf8.RuneCountInString(text), s.TextLimits(c.kind, schema)[input]
		// Every word and every stop is about one token.
		tokens := len(strings.Fields(text)) + strings.Count(text, ".") + strings.Count(text, ",")
		if n > limit || tokens > c.window*85/100 || tokens+int(in["max_tokens"].(float64)) > c.window {
			t.Errorf("%s: %d characters of %d, %d tokens", name, n, limit, tokens)
		}
		if c.tokens && tokens < c.window*77/100 {
			t.Errorf("%s: only %d tokens", name, tokens)
		}
		if !c.tokens && (n != limit || cs.Text != input) || c.tokens && cs.Text != "" {
			t.Errorf("%s: %d of %d characters, as long as %q takes", name, n, limit, cs.Text)
		}
		// A window the text doesn't fill is said, for it may not be so.
		if want := n == limit && tokens < (c.window-c.answer)*3/4; strings.Contains(cs.Name, "isn't tried") != want {
			t.Errorf("%s: %d tokens: %s", name, tokens, cs.Name)
		}
		if int(in["max_tokens"].(float64)) > c.answer {
			t.Errorf("%s: asks for %v tokens", name, in["max_tokens"])
		}
		first, second := strings.Index(text, cs.Words[0]), strings.Index(text, cs.Words[1])
		if cs.Words[0] == cs.Words[1] || first < 0 || first > 40 || second < n*4/10-120 || second > n*6/10+120 ||
			strings.Count(text, cs.Words[0]) != 1 || strings.Count(text, cs.Words[1]) != 1 {
			t.Errorf("%s: %v at %d and %d of %d", name, cs.Words, first, second, n)
		}
		if p := cs.LostWords("They are " + strings.ToUpper(cs.Words[0]) + " and " + cs.Words[1] + "."); p != "" {
			t.Errorf("%s: both words, and: %s", name, p)
		}
		if p := cs.LostWords(cs.Words[1]); !strings.Contains(p, "at its very beginning") || strings.Contains(p, "in its middle") {
			t.Errorf("%s: without the first: %s", name, p)
		}
		if p := cs.LostWords(cs.Words[0]); !strings.Contains(p, "in its middle") || strings.Contains(p, "at its very beginning") {
			t.Errorf("%s: without the second: %s", name, p)
		}
		if p := cs.LostWords("I can't see any."); !strings.Contains(p, "at its very beginning and the one in its middle") {
			t.Errorf("%s: without both: %s", name, p)
		}
	}
	if _, err := s.ContextCase("text.generate", Context{8192, 1024}, withMax(t, s, "text.generate", "prompt", 100)); err == nil || !strings.Contains(err.Error(), "too few") {
		t.Errorf("100 characters: %v", err)
	}
	if (Case{}).LostWords("anything") != "" {
		t.Error("a case without words wants some")
	}
}

// A window that brings nothing, because the tool takes no more text than
// usual, is said.
func TestWindowUnused(t *testing.T) {
	s := loaded(t)
	for _, c := range []struct {
		kind   string
		window int
		most   int
		says   string
	}{
		{"text.generate", 32768, 0, "about 114688 fits"},
		{"text.generate", 32768, 20000, "about 114688 fits"},
		{"text.generate", 1000000, 0, "about 400000 fits"},
		{"text.generate", 32768, 50000, ""}, // a choice of its own
		{"text.generate", 8192, 0, ""},      // holds less than that
		{"text.generate", 11000, 0, ""},     // hardly more
		{"text.transform", 128000, 0, ""},   // can't take more
	} {
		got := s.WindowUnused(c.kind, Context{c.window, 4096}, withMax(t, s, c.kind, contextInput(c.kind), c.most))
		if (got == "") != (c.says == "") || !strings.Contains(got, c.says) {
			t.Errorf("%s %d, %d characters: %q", c.kind, c.window, c.most, got)
		}
	}
}
