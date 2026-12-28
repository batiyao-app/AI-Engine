package spec

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"sort"
	"strings"
)

// Case is one call a self-test makes to a tool: what it tries, and the
// MCP arguments.
type Case struct {
	Name      string
	Arguments json.RawMessage
	Text      string // the input sent at the length the tool states for it (1.18)
}

// Cases are the calls a self-test makes to a tool: the kind's sample with
// every combination the tool claims. Each optional input it takes alone,
// all of them together, and none; each list of files at one item and at
// the tool's limit (the spec's maximum when the tool states none); and
// each frame where the kind has one; with no optional inputs, each value
// the tool takes of a narrowable input (Tool Spec 1.8: duration_s 15,
// aspect_ratio 1:1); and each text it takes more of than usual, once at
// the length it states (1.18). A combination the kind's schema refuses (frame
// last with end_image) is left out.
func (s *Spec) Cases(kind, lang string, toolSchema json.RawMessage) ([]Case, error) {
	if kind == TemplateKind {
		return nil, errors.New("a template tool's calls come from its card: TemplateCases")
	}
	if kind == RenderKind {
		return nil, errors.New("a template.render tool's calls come from the sample layouts: RenderCases")
	}
	sample, err := sampleInputs(kind)
	if err != nil {
		return nil, err
	}
	fitChoices(sample, s.Choices(kind, toolSchema))
	english := maps.Clone(sample)
	inLanguage(kind, sample, lang)
	takes := s.Takes(kind, toolSchema)
	limits := s.Limits(kind, toolSchema)
	optSets := [][]string{nil}
	for _, t := range takes {
		optSets = append(optSets, []string{t})
	}
	if len(takes) > 1 {
		optSets = append(optSets, takes)
	}
	frames := s.enumOf(kind, "frame")
	if ch, ok := s.Choices(kind, toolSchema)["frame"]; ok {
		// A tool that narrows frame (1.16) is tried only with its frames.
		frames = frames[:0:0]
		for _, f := range ch {
			frames = append(frames, fmt.Sprint(f))
		}
	}
	var out []Case
	seen := map[string]bool{}
	for _, set := range optSets {
		keep := map[string]bool{}
		for _, t := range set {
			keep[t] = true
		}
		base := map[string]any{}
		for k, v := range sample {
			base[k] = v
		}
		for _, o := range s.optional[kind] {
			if !keep[o] {
				delete(base, o)
			}
		}
		for _, counts := range s.listCounts(kind, base, limits) {
			for _, frame := range append([]string{""}, frames...) {
				in := map[string]any{}
				for k, v := range base {
					in[k] = v
				}
				var name []string
				if len(set) == 0 && len(s.optional[kind]) > 0 {
					name = append(name, "no optional inputs")
				}
				for _, t := range set {
					name = append(name, "with "+t)
				}
				for _, l := range sortedKeys(counts) {
					items := in[l].([]any)
					grown := make([]any, counts[l])
					for i := range grown {
						grown[i] = items[i%len(items)]
					}
					in[l] = grown
					name = append(name, fmt.Sprintf("%d %s", counts[l], l))
				}
				if frame != "" {
					in["frame"] = frame
					name = append(name, "frame "+frame)
				} else if len(frames) > 0 {
					continue // every frame is tried by name
				}
				req, _ := json.Marshal(map[string]any{"kind": kind, "spec": Version, "inputs": in})
				if s.CheckRequest(req) != nil {
					continue
				}
				args, err := inlineArgs(in)
				if err != nil {
					return nil, err
				}
				if seen[string(args)] {
					continue
				}
				seen[string(args)] = true
				if len(name) == 0 {
					name = []string{"the sample"}
				}
				out = append(out, Case{Name: strings.Join(name, ", "), Arguments: args})
			}
		}
	}
	// Each value the tool claims of a narrowable input, once, on the sample
	// with no optional inputs (and the first frame).
	claimed := s.claimed(kind, toolSchema)
	for _, name := range sortedNames(claimed) {
		for _, v := range claimed[name] {
			if _, has := sample[name]; !has || hasValue([]any{sample[name]}, v) {
				continue
			}
			in := map[string]any{}
			for k, x := range sample {
				in[k] = x
			}
			for _, o := range s.optional[kind] {
				delete(in, o)
			}
			in[name] = v
			label := fmt.Sprintf("%s %v", name, v)
			if len(frames) > 0 && name != "frame" {
				in["frame"] = frames[0]
			}
			req, _ := json.Marshal(map[string]any{"kind": kind, "spec": Version, "inputs": in})
			if s.CheckRequest(req) != nil {
				continue
			}
			args, err := inlineArgs(in)
			if err != nil {
				return nil, err
			}
			if !seen[string(args)] {
				seen[string(args)] = true
				out = append(out, Case{Name: label, Arguments: args})
			}
		}
	}
	// Each text the tool says it takes more of than usual, at that length.
	texts := s.TextLimits(kind, toolSchema)
	for _, name := range sortedKeys(texts) {
		if texts[name] <= s.texts[kind][name].usual {
			continue
		}
		in := map[string]any{}
		for k, x := range sample {
			in[k] = x
		}
		for _, o := range s.optional[kind] {
			delete(in, o)
		}
		words, _ := english[name].(string)
		between := " "
		if name == "lyrics" {
			words, between = sampleLyrics, "\n"
			delete(in, "instrumental")
		}
		if words == "" {
			words = "Hello from Batiyao."
		}
		in[name] = longText(words, between, texts[name])
		if len(frames) > 0 {
			in["frame"] = frames[0]
		}
		req, _ := json.Marshal(map[string]any{"kind": kind, "spec": Version, "inputs": in})
		if s.CheckRequest(req) != nil {
			continue
		}
		args, err := inlineArgs(in)
		if err != nil {
			return nil, err
		}
		out = append(out, Case{Name: fmt.Sprintf("%d characters of %s", texts[name], name), Arguments: args, Text: name})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no valid sample call for %s", kind)
	}
	return out, nil
}

// sampleLyrics are words to sing, invented for the self-test.
const sampleLyrics = "[Verse]\nMorning light on the window\nTea is warm in my hand\n[Chorus]\nCall me when you get there\nTell me how it began\n"

func sortedNames(m map[string][]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// listCounts are the item counts to try for the lists of files in inputs:
// every list at one item, and every list at its cap (the tool's limit, or
// the spec's maximum). None when inputs hold no list of files.
func (s *Spec) listCounts(kind string, inputs map[string]any, limits map[string]int) []map[string]int {
	one, full := map[string]int{}, map[string]int{}
	for name, bounds := range s.lists[kind] {
		items, ok := inputs[name].([]any)
		if !ok || len(items) == 0 {
			continue
		}
		if f, isFile := items[0].(map[string]any); !isFile || f["url"] == nil {
			continue // a list of words (stems, instruments) stays as the sample has it
		}
		cap := bounds.max
		if l, ok := limits[name]; ok {
			cap = l
		}
		if cap == 0 {
			cap = len(items)
		}
		one[name], full[name] = max(1, bounds.min), cap
	}
	if len(one) == 0 {
		return []map[string]int{{}}
	}
	if fmt.Sprint(one) == fmt.Sprint(full) {
		return []map[string]int{one}
	}
	return []map[string]int{one, full}
}

// enumOf is the values a kind's input may take, when it is an enum.
func (s *Spec) enumOf(kind, input string) []string {
	k, ok := s.kinds[kind]
	if !ok {
		return nil
	}
	raw, err := files.ReadFile("v1/" + k.Schema)
	if err != nil {
		return nil
	}
	var doc struct {
		Properties struct {
			Inputs struct {
				Properties map[string]struct {
					Enum []string `json:"enum"`
				} `json:"properties"`
			} `json:"inputs"`
		} `json:"properties"`
	}
	_ = json.Unmarshal(raw, &doc)
	return doc.Properties.Inputs.Properties[input].Enum
}

func sortedKeys[T any](m map[string]T) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
