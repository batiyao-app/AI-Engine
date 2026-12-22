package comfyui

import (
	"encoding/json"
	"fmt"
	"sort"
)

// link is a node input that takes another node's output: ["id", n].
func link(v json.RawMessage) (string, bool) {
	var l []json.RawMessage
	if json.Unmarshal(v, &l) != nil || len(l) != 2 {
		return "", false
	}
	var id string
	var n float64
	if json.Unmarshal(l[0], &id) != nil || json.Unmarshal(l[1], &n) != nil {
		return "", false
	}
	return id, true
}

// prepare is the workflow for one call: the request's values in the bound
// inputs; a picture node with no picture in this request removed (never
// run with the owner's own picture in it); the unlinks for absent values;
// only the output node and what it needs; and every file the workflow
// saves under sub, so the call can delete it.
func (m *Mapping) prepare(values map[string]any, sub string) (nodes, error) {
	g, err := m.graph()
	if err != nil {
		return nil, err
	}
	drop := map[string]string{}
	for _, b := range m.Bind {
		if _, ok := values[b.From]; !ok && isImage(b.From) {
			drop[b.Node] = b.From
		}
	}
	for _, b := range m.Bind {
		if _, ok := values[b.From]; ok && isImage(b.From) {
			delete(drop, b.Node)
		}
	}
	for _, b := range m.Bind {
		v, ok := values[b.From]
		if _, dropped := drop[b.Node]; !ok || dropped {
			continue
		}
		raw, _ := json.Marshal(v)
		g[b.Node].Inputs[b.Input] = raw
	}
	for _, u := range m.Unlink {
		if _, ok := values[u.Unless]; !ok {
			delete(g[u.Node].Inputs, u.Input)
		}
	}
	for id := range drop {
		delete(g, id)
	}
	keep := map[string]bool{m.Output: true}
	todo := []string{m.Output}
	for len(todo) > 0 {
		id := todo[0]
		todo = todo[1:]
		n := g[id]
		names := make([]string, 0, len(n.Inputs))
		for k := range n.Inputs {
			names = append(names, k)
		}
		sort.Strings(names)
		for _, input := range names {
			from, ok := link(n.Inputs[input])
			if !ok {
				continue
			}
			if _, exists := g[from]; !exists {
				if what, ok := drop[from]; ok {
					return nil, fmt.Errorf("node %s's %s needs node %s, which takes %s, and this request has none: add --unlink %s.%s:%s", id, input, from, what, id, input, what)
				}
				return nil, fmt.Errorf("node %s's %s needs node %s, which the workflow doesn't have", id, input, from)
			}
			if !keep[from] {
				keep[from] = true
				todo = append(todo, from)
			}
		}
	}
	for id := range g {
		if !keep[id] {
			delete(g, id)
		}
	}
	prefix, _ := json.Marshal(sub + "/batiyao")
	for _, n := range g {
		var s string
		if v, ok := n.Inputs["filename_prefix"]; ok && json.Unmarshal(v, &s) == nil {
			n.Inputs["filename_prefix"] = prefix
		}
	}
	return g, nil
}
