package spec

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// Partners (Tool Spec 1.22): optional inputs that always come together. A
// kind says it with JSON Schema's dependentRequired on its inputs
// (music.accompany's reference and reference_use), so a request with one of
// them alone is no request of the kind. A tool lists all of them or none:
// one that lists only some is never sent any (Fits), and a listing note
// says so.

// partnerInputs reads which of a kind's optional inputs are never sent
// without which others.
func partnerInputs(schema string, optional []string) (map[string][]string, error) {
	raw, err := files.ReadFile("v1/" + schema)
	if err != nil {
		return nil, err
	}
	var doc struct {
		Properties struct {
			Inputs struct {
				Dependent map[string][]string `json:"dependentRequired"`
			} `json:"inputs"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	out := doc.Properties.Inputs.Dependent
	for name, with := range out {
		for _, n := range append([]string{name}, with...) {
			// Any other input is there or isn't whatever the tool: a tool
			// can't leave it out.
			if !slices.Contains(optional, n) {
				return nil, fmt.Errorf("input %s is in dependentRequired but isn't %s", n, Optional)
			}
		}
	}
	return out, nil
}

// Partners lists the optional inputs a request must carry too when it
// carries this one; none for most.
func (s *Spec) Partners(kind, input string) []string {
	return slices.Clone(s.partners[kind][input])
}

// alone are those of the optional inputs in takes that no request brings,
// because takes lacks one they always come with. Sorted as takes is.
func (s *Spec) alone(kind string, takes []string) []string {
	var out []string
	for _, name := range takes {
		if len(s.lacks(kind, takes, name)) > 0 {
			out = append(out, name)
		}
	}
	return out
}

// lacks are the inputs that always come with name and aren't in takes.
func (s *Spec) lacks(kind string, takes []string, name string) []string {
	var out []string
	for _, p := range s.partners[kind][name] {
		if !slices.Contains(takes, p) {
			out = append(out, p)
		}
	}
	return out
}

// optionalSets are the optional inputs a self-test sends together, for a
// tool that takes these: none, each alone (with those it always comes
// with), and all.
func (s *Spec) optionalSets(kind string, takes []string) [][]string {
	alone := s.alone(kind, takes)
	var all []string
	for _, t := range takes {
		if !slices.Contains(alone, t) {
			all = append(all, t)
		}
	}
	out := [][]string{nil}
	seen := map[string]bool{"": true}
	add := func(set []string) {
		if k := strings.Join(set, " "); !seen[k] {
			seen[k] = true
			out = append(out, set)
		}
	}
	for _, t := range all {
		var set []string
		for _, o := range all {
			if o == t || slices.Contains(s.partners[kind][t], o) {
				set = append(set, o)
			}
		}
		add(set)
	}
	add(all)
	return out
}
