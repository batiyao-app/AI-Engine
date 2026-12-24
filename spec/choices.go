package spec

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Choices (Tool Spec 1.8): an input a kind marks x-batiyao-narrowable is a
// set of values (duration_s, aspect_ratio, and since 1.16 video.animate's
// frame) of which a tool may take only some, by giving the input a smaller
// enum in its inputSchema. Batiyao then sends it only requests whose value
// it lists, as with maxItems on lists. A narrowable input with a default
// (frame: first) means its default when a request leaves it out, so a tool
// that narrows it keeps the default.

// Narrowable marks an input whose values a tool may narrow.
const Narrowable = "x-batiyao-narrowable"

// choiceInputs reads a kind's narrowable inputs and every value each may
// take (the enum, inline or through a $ref into common.json), and the
// default of each that has one.
func choiceInputs(schema string) (map[string][]any, map[string]any, error) {
	raw, err := files.ReadFile("v1/" + schema)
	if err != nil {
		return nil, nil, err
	}
	var doc struct {
		Properties struct {
			Inputs struct {
				Properties map[string]map[string]any `json:"properties"`
			} `json:"inputs"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, nil, err
	}
	out, defaults := map[string][]any{}, map[string]any{}
	for name, p := range doc.Properties.Inputs.Properties {
		if p[Narrowable] != true {
			continue
		}
		enum, _ := p["enum"].([]any)
		if ref, ok := p["$ref"].(string); ok && enum == nil {
			if enum, err = commonEnum(ref); err != nil {
				return nil, nil, fmt.Errorf("input %s: %w", name, err)
			}
		}
		if len(enum) < 2 {
			return nil, nil, fmt.Errorf("input %s is %s but not an enum of two or more values", name, Narrowable)
		}
		out[name] = enum
		if d, ok := p["default"]; ok {
			if !hasValue(enum, d) {
				return nil, nil, fmt.Errorf("input %s's default %v is not one of its values", name, d)
			}
			defaults[name] = d
		}
	}
	return out, defaults, nil
}

// Default gives the value a request means when it leaves out a narrowable
// input that has a default: video.animate's frame is first. Narrowable
// inputs without one (duration_s, aspect_ratio) have none: they are
// required, or a left-out one means the tool's own choice.
func (s *Spec) Default(kind, input string) (any, bool) {
	d, ok := s.defaults[kind][input]
	return d, ok
}

// commonEnum reads the enum of a common.json definition a kind refers to.
func commonEnum(ref string) ([]any, error) {
	const prefix = "../common.json#/$defs/"
	if !strings.HasPrefix(ref, prefix) {
		return nil, fmt.Errorf("can't read the values of %s", ref)
	}
	raw, err := files.ReadFile("v1/common.json")
	if err != nil {
		return nil, err
	}
	var doc struct {
		Defs map[string]struct {
			Enum []any `json:"enum"`
		} `json:"$defs"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	return doc.Defs[strings.TrimPrefix(ref, prefix)].Enum, nil
}

// toolEnums reads the enum a tool's inputSchema gives each input that
// states one.
func toolEnums(toolSchema json.RawMessage) map[string][]any {
	var got struct {
		Properties map[string]struct {
			Enum []any `json:"enum"`
		} `json:"properties"`
	}
	out := map[string][]any{}
	if json.Unmarshal(toolSchema, &got) != nil {
		return out
	}
	for name, p := range got.Properties {
		if p.Enum != nil {
			out[name] = p.Enum
		}
	}
	return out
}

func hasValue(list []any, v any) bool {
	for _, x := range list {
		if fmt.Sprint(x) == fmt.Sprint(v) {
			return true
		}
	}
	return false
}

func valuesText(list []any) string {
	parts := make([]string, len(list))
	for i, v := range list {
		parts[i] = fmt.Sprint(v)
	}
	if len(parts) > 1 {
		return strings.Join(parts[:len(parts)-1], ", ") + " or " + parts[len(parts)-1]
	}
	return strings.Join(parts, "")
}

// toolDefaults reads the default a tool's inputSchema gives each input
// that states one.
func toolDefaults(toolSchema json.RawMessage) map[string]any {
	var got struct {
		Properties map[string]map[string]any `json:"properties"`
	}
	out := map[string]any{}
	if json.Unmarshal(toolSchema, &got) != nil {
		return out
	}
	for name, p := range got.Properties {
		if d, ok := p["default"]; ok {
			out[name] = d
		}
	}
	return out
}

// checkChoices refuses a tool that gives a narrowable input values the
// kind doesn't have, or none, or one that has a default (frame) a
// different default or an enum without it.
func (s *Spec) checkChoices(kind string, toolSchema json.RawMessage) error {
	stated, defaults := toolEnums(toolSchema), toolDefaults(toolSchema)
	for _, name := range sortedNames(s.choices[kind]) {
		all := s.choices[kind][name]
		if d, ok := s.Default(kind, name); ok {
			if td, has := defaults[name]; has && fmt.Sprint(td) != fmt.Sprint(d) {
				return fmt.Errorf("inputSchema gives %s the default %v, but a request that leaves %s out means %v: keep \"default\": %q or leave it out", name, td, name, d, fmt.Sprint(d))
			}
		}
		got, ok := stated[name]
		if !ok {
			continue
		}
		if len(got) == 0 {
			return fmt.Errorf("inputSchema gives %s an empty enum; list the values your tool takes", name)
		}
		for _, v := range got {
			if !hasValue(all, v) {
				return fmt.Errorf("inputSchema gives %s the value %v, which %s never sends (it sends %s)", name, v, kind, valuesText(all))
			}
		}
		if d, ok := s.Default(kind, name); ok && !hasValue(got, d) {
			return fmt.Errorf("inputSchema gives %s only %s, but a request that leaves %s out means %v, so a tool that narrows %s must keep %v: list %s", name, valuesText(got), name, d, name, d, keepText(all, got, d))
		}
	}
	return nil
}

// keepText is the enum a tool narrowing an input with a default may give
// instead: its values and the default, in the kind's order, as JSON.
func keepText(all, got []any, d any) string {
	var keep []any
	for _, v := range all {
		if hasValue(got, v) || fmt.Sprint(v) == fmt.Sprint(d) {
			keep = append(keep, v)
		}
	}
	b, _ := json.Marshal(map[string]any{"enum": keep})
	return string(b)
}

// Choices says, for each narrowable input a tool narrows, the values it
// takes, in the kind's order: its inputSchema's enum, where that leaves
// out some of the kind's values. Empty when the tool takes them all.
func (s *Spec) Choices(kind string, toolSchema json.RawMessage) map[string][]any {
	out := map[string][]any{}
	stated := toolEnums(toolSchema)
	for name, all := range s.choices[kind] {
		got, ok := stated[name]
		if !ok {
			continue
		}
		var keep []any
		for _, v := range all {
			if hasValue(got, v) {
				keep = append(keep, v)
			}
		}
		if len(keep) > 0 && len(keep) < len(all) {
			out[name] = keep
		}
	}
	return out
}

// claimed is every value of each narrowable input a tool takes: its
// choices, else all of the kind's.
func (s *Spec) claimed(kind string, toolSchema json.RawMessage) map[string][]any {
	out := map[string][]any{}
	ch := s.Choices(kind, toolSchema)
	for name, all := range s.choices[kind] {
		if c, ok := ch[name]; ok {
			out[name] = c
		} else {
			out[name] = all
		}
	}
	return out
}

// fitChoices puts in each narrowable input a value the tool takes, where
// the sample's isn't one.
func fitChoices(inputs map[string]any, choices map[string][]any) {
	for name, allowed := range choices {
		if v, ok := inputs[name]; ok && !hasValue(allowed, v) {
			inputs[name] = allowed[0]
		}
	}
}
