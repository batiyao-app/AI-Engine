package spec

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"unicode/utf8"
)

// Text limits (Tool Spec 1.18): a text input a kind marks x-batiyao-longest
// (prompt, lyrics, the words to say, the text to change and what to do with
// it) has a usual length, its maxLength in the kind's file. A tool says how much it really takes with its own
// maxLength for that input, less or more than the usual one, and Batiyao
// sends it no more than that. A tool that states none takes the usual
// length. Lengths are in Unicode code points, as JSON Schema counts them.

// Longest marks a text input whose length a tool states, and gives the
// most a tool may take: a larger maxLength counts as this.
const Longest = "x-batiyao-longest"

// LeastText is the smallest maxLength a tool may state for such an input.
const LeastText = 100

// text is a text input's usual length and the most a tool may state.
type text struct{ usual, longest int }

// textInputs reads the inputs a kind marks x-batiyao-longest.
func textInputs(schema string) (map[string]text, error) {
	props, err := inputProps(schema)
	if err != nil {
		return nil, err
	}
	out := map[string]text{}
	for name, p := range props {
		if p[Longest] == nil {
			continue
		}
		most, _ := p[Longest].(float64)
		usual, _ := p["maxLength"].(float64)
		t := text{int(usual), int(most)}
		if p["type"] != "string" || t.usual < LeastText || t.longest < t.usual {
			return nil, fmt.Errorf("input %s has %s %v, but isn't a text of %d to that many characters", name, Longest, p[Longest], LeastText)
		}
		out[name] = t
	}
	return out, nil
}

// inputProps reads a kind's inputs with every $ref into common.json
// resolved.
func inputProps(schema string) (map[string]map[string]any, error) {
	raw, err := files.ReadFile("v1/" + schema)
	if err != nil {
		return nil, err
	}
	var doc struct {
		Properties struct {
			Inputs struct {
				Properties map[string]any `json:"properties"`
			} `json:"inputs"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	common, err := commonDefs()
	if err != nil {
		return nil, err
	}
	out := map[string]map[string]any{}
	for name, p := range doc.Properties.Inputs.Properties {
		if m, ok := resolve(p, common, false).(map[string]any); ok {
			out[name] = m
		}
	}
	return out, nil
}

// longestTexts is a kind's schema for checking a person's request: each
// text input takes the most any tool may state, not the usual length. What
// one tool takes is for Fits.
func longestTexts(raw []byte) ([]byte, error) {
	if !strings.Contains(string(raw), Longest) {
		return raw, nil
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	common, err := commonDefs()
	if err != nil {
		return nil, err
	}
	top, _ := doc["properties"].(map[string]any)
	inputs, _ := top["inputs"].(map[string]any)
	props, _ := inputs["properties"].(map[string]any)
	for name, p := range props {
		if m, ok := p.(map[string]any); ok && m[Longest] != nil {
			r := resolve(m, common, false).(map[string]any)
			r["maxLength"] = r[Longest]
			props[name] = r
		}
	}
	return json.Marshal(doc)
}

// toolTexts reads the maxLength a tool's inputSchema gives each input that
// states one, as written.
func toolTexts(toolSchema json.RawMessage) map[string]json.RawMessage {
	var got struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	out := map[string]json.RawMessage{}
	if json.Unmarshal(toolSchema, &got) != nil {
		return out
	}
	for name, raw := range got.Properties {
		var p struct {
			MaxLength json.RawMessage `json:"maxLength"`
		}
		if json.Unmarshal(raw, &p) == nil && p.MaxLength != nil {
			out[name] = p.MaxLength
		}
	}
	return out
}

// wholeNumber reads a JSON number without a fraction (300, 300.0).
func wholeNumber(raw json.RawMessage) (int, bool) {
	var v *float64
	if json.Unmarshal(raw, &v) != nil || v == nil || *v != math.Trunc(*v) {
		return 0, false
	}
	return int(max(-1, min(*v, math.MaxInt32))), true
}

// checkTexts refuses a tool that gives a text input a maxLength that isn't
// a whole number, or under LeastText. One above the most is not refused: it
// counts as the most.
func (s *Spec) checkTexts(kind string, toolSchema json.RawMessage) error {
	stated := toolTexts(toolSchema)
	for _, name := range s.TextInputs(kind) {
		raw, ok := stated[name]
		if !ok {
			continue
		}
		n, whole := wholeNumber(raw)
		switch {
		case !whole:
			return fmt.Errorf("inputSchema gives %s maxLength %s; it must be a whole number", name, raw)
		case n < LeastText:
			return fmt.Errorf("inputSchema gives %s maxLength %d; a tool takes at least %d characters", name, n, LeastText)
		}
	}
	return nil
}

// TextInputs lists the inputs of a kind whose length a tool may state
// (since 1.18), sorted; none for an unknown kind.
func (s *Spec) TextInputs(kind string) []string {
	out := make([]string, 0, len(s.texts[kind]))
	for name := range s.texts[kind] {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// TextLimits says how many characters a tool takes in each text input of
// its kind whose length a tool may state: its inputSchema's maxLength, at
// most the kind's x-batiyao-longest, or the usual length when it states
// none. An input the tool doesn't list is left out.
func (s *Spec) TextLimits(kind string, toolSchema json.RawMessage) map[string]int {
	out := map[string]int{}
	var got struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if json.Unmarshal(toolSchema, &got) != nil {
		return out
	}
	stated := toolTexts(toolSchema)
	for name, t := range s.texts[kind] {
		if _, ok := got.Properties[name]; !ok {
			continue
		}
		out[name] = t.usual
		if n, ok := wholeNumber(stated[name]); ok && n >= LeastText {
			out[name] = min(n, t.longest)
		}
	}
	return out
}

// UsualTexts is how many characters a tool that states nothing takes in
// each text input of a kind whose length a tool may state.
func (s *Spec) UsualTexts(kind string) map[string]int {
	out := map[string]int{}
	for name, t := range s.texts[kind] {
		out[name] = t.usual
	}
	return out
}

// TextLengths says how many characters a request's inputs (a JSON object)
// carry in each of those text inputs they have.
func (s *Spec) TextLengths(kind string, inputs json.RawMessage) map[string]int {
	out := map[string]int{}
	var got map[string]json.RawMessage
	if json.Unmarshal(inputs, &got) != nil {
		return out
	}
	for name := range s.texts[kind] {
		var words *string
		if json.Unmarshal(got[name], &words) == nil && words != nil {
			out[name] = utf8.RuneCountInString(*words)
		}
	}
	return out
}

// tooLong names the first text input that has more characters than its
// limit; nil when none has.
func tooLong(who string, limits, lengths map[string]int) error {
	for _, name := range sortedKeys(limits) {
		if lengths[name] > limits[name] {
			return fmt.Errorf("%s at most %d characters of %s; the request has %d", who, limits[name], name, lengths[name])
		}
	}
	return nil
}

// HiddenTexts names the text inputs whose maxLength a tool wrote inside an
// anyOf, oneOf, allOf or $ref, as schema generators do for an input that may
// be left out. It isn't read there, so the tool gets the usual length.
func (s *Spec) HiddenTexts(kind string, toolSchema json.RawMessage) []string {
	var got struct {
		Properties map[string]map[string]json.RawMessage `json:"properties"`
	}
	if json.Unmarshal(toolSchema, &got) != nil {
		return nil
	}
	var out []string
	for _, name := range s.TextInputs(kind) {
		p := got.Properties[name]
		if p == nil || p["maxLength"] != nil {
			continue
		}
		for _, k := range []string{"anyOf", "oneOf", "allOf", "$ref"} {
			if p[k] != nil && (k == "$ref" || strings.Contains(string(p[k]), `"maxLength"`) || strings.Contains(string(p[k]), `"$ref"`)) {
				out = append(out, name)
				break
			}
		}
	}
	return out
}

// checkUsualTexts keeps a template's step to the usual lengths, which every
// tool of its kind takes unless it states less.
func (s *Spec) checkUsualTexts(kind string, inputs map[string]any) error {
	raw, err := json.Marshal(inputs)
	if err != nil {
		return err
	}
	return tooLong("a template's step sends", s.UsualTexts(kind), s.TextLengths(kind, raw))
}

// longText is n characters made of words, ending in one: what a self-test
// sends a tool that states more than the usual length. between separates
// the repeats: a line break for words to sing.
func longText(words, between string, n int) string {
	words = strings.TrimSpace(words)
	r := []rune(strings.Repeat(words+between, n/utf8.RuneCountInString(words+between)+1))[:n]
	for i := n - 1; i >= 0 && strings.TrimSpace(string(r[i])) == ""; i-- {
		r[i] = '.'
	}
	return string(r)
}
