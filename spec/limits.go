package spec

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// Lists: an optional input that is a list (an array) may be capped per
// tool. A tool lowers the spec's maximum by giving the input a smaller
// maxItems in its inputSchema; Batiyao then sends it no more than that.

// list is a list input's bounds in the spec; 0 means none.
type list struct{ min, max int }

// listInputs reads a kind's list inputs and their bounds.
func listInputs(schema string) (map[string]list, error) {
	raw, err := files.ReadFile("v1/" + schema)
	if err != nil {
		return nil, err
	}
	var doc struct {
		Properties struct {
			Inputs struct {
				Properties map[string]struct {
					Type     string `json:"type"`
					MinItems int    `json:"minItems"`
					MaxItems int    `json:"maxItems"`
				} `json:"properties"`
			} `json:"inputs"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	out := map[string]list{}
	for name, p := range doc.Properties.Inputs.Properties {
		if p.Type == "array" {
			out[name] = list{p.MinItems, p.MaxItems}
		}
	}
	return out, nil
}

// optionalLists are a kind's optional inputs that are lists: the ones a
// tool may cap. Sorted.
func (s *Spec) optionalLists(kind string) []string {
	var out []string
	for _, name := range s.optional[kind] {
		if _, ok := s.lists[kind][name]; ok {
			out = append(out, name)
		}
	}
	return out
}

// toolMaxItems reads the maxItems a tool's inputSchema gives each input
// that states one.
func toolMaxItems(toolSchema json.RawMessage) map[string]json.Number {
	var got struct {
		Properties map[string]struct {
			MaxItems *json.Number `json:"maxItems"`
		} `json:"properties"`
	}
	out := map[string]json.Number{}
	if json.Unmarshal(toolSchema, &got) != nil {
		return out
	}
	for name, p := range got.Properties {
		if p.MaxItems != nil {
			out[name] = *p.MaxItems
		}
	}
	return out
}

// checkLimits refuses a tool that caps an optional list above the spec's
// maximum, or below its minimum (it should leave the input out instead).
func (s *Spec) checkLimits(kind string, toolSchema json.RawMessage) error {
	stated := toolMaxItems(toolSchema)
	for _, name := range s.optionalLists(kind) {
		n, ok := stated[name]
		if !ok {
			continue
		}
		v, err := n.Int64()
		bounds := s.lists[kind][name]
		switch {
		case err != nil:
			return fmt.Errorf("inputSchema gives %s maxItems %s; it must be a whole number", name, n)
		case bounds.max > 0 && int(v) > bounds.max:
			return fmt.Errorf("inputSchema gives %s maxItems %d; %s sends at most %d", name, v, kind, bounds.max)
		case int(v) < max(1, bounds.min):
			return fmt.Errorf("inputSchema gives %s maxItems %d, below the %d %s needs; leave %s out instead", name, v, max(1, bounds.min), kind, name)
		}
	}
	return nil
}

// Limits says, for each optional list input a tool takes and caps, the
// most items it takes: its inputSchema's maxItems, where that is below the
// spec's maximum (or the spec states none). Empty when the tool takes the
// spec's full lists.
func (s *Spec) Limits(kind string, toolSchema json.RawMessage) map[string]int {
	out := map[string]int{}
	stated := toolMaxItems(toolSchema)
	for _, name := range s.Takes(kind, toolSchema) {
		bounds, isList := s.lists[kind][name]
		n, ok := stated[name]
		if !isList || !ok {
			continue
		}
		if v, err := n.Int64(); err == nil && (bounds.max == 0 || int(v) < bounds.max) {
			out[name] = int(v)
		}
	}
	return out
}

// Counts says how many items a request's inputs (a JSON object) carry in
// each list input of the kind that they have.
func (s *Spec) Counts(kind string, inputs json.RawMessage) map[string]int {
	out := map[string]int{}
	var got map[string]json.RawMessage
	if json.Unmarshal(inputs, &got) != nil {
		return out
	}
	for name := range s.lists[kind] {
		var items []json.RawMessage
		if v, ok := got[name]; ok && json.Unmarshal(v, &items) == nil && items != nil {
			out[name] = len(items)
		}
	}
	return out
}

// Fits says whether a tool can be sent a request's inputs: it takes every
// optional input they carry (Needs ⊆ Takes), no list holds more items than
// the tool's limit, and no text more characters (TextLimits). The error
// names the input, for an INVALID_INPUT.
func (s *Spec) Fits(kind string, toolSchema, inputs json.RawMessage) error {
	takes := map[string]bool{}
	for _, t := range s.Takes(kind, toolSchema) {
		takes[t] = true
	}
	var lacks []string
	for _, n := range s.Needs(kind, inputs) {
		if !takes[n] {
			lacks = append(lacks, n)
		}
	}
	if len(lacks) > 0 {
		return fmt.Errorf("this tool doesn't take %s", strings.Join(lacks, ", "))
	}
	limits, counts := s.Limits(kind, toolSchema), s.Counts(kind, inputs)
	names := make([]string, 0, len(limits))
	for n := range limits {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		if counts[n] > limits[n] {
			return fmt.Errorf("this tool takes at most %d %s; the request has %d", limits[n], n, counts[n])
		}
	}
	if err := tooLong("this tool takes", s.TextLimits(kind, toolSchema), s.TextLengths(kind, inputs)); err != nil {
		return err
	}
	var got map[string]any
	_ = json.Unmarshal(inputs, &got)
	choices := s.Choices(kind, toolSchema)
	names = names[:0]
	for n := range choices {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		v, ok := got[n]
		if !ok || v == nil {
			// Left out, the input means its default (frame: first), which a
			// narrowed tool always keeps; without one, any tool takes it.
			if v, ok = s.Default(kind, n); !ok {
				continue
			}
		}
		if !hasValue(choices[n], v) {
			return fmt.Errorf("this tool takes %s %s only; the request has %v", n, valuesText(choices[n]), v)
		}
	}
	return nil
}
