package spec

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
)

// MCP: suppliers expose each capability as an MCP tool. These helpers give
// the exact inputSchema a tool for a kind must accept, with the person's
// files inline (base64) instead of Batiyao links, and what it must return.

// Output is what a kind returns, from its schema's x-batiyao block.
type Output struct {
	Text      bool     `json:"text"`
	Files     any      `json:"files"` // a count, or "stems"
	MimeTypes []string `json:"mime_types,omitempty"`
}

// KindDoc is one kind as a supplier needs to know it.
type KindDoc struct {
	Kind        string          `json:"kind"`
	Family      string          `json:"family"`
	Description string          `json:"description"`
	PriceUnit   string          `json:"price_unit"`
	Since       string          `json:"since,omitempty"`
	Output      Output          `json:"output"`
	InputSchema json.RawMessage `json:"input_schema"`
	// OptionalInputs are the inputs a tool may leave out of its
	// inputSchema; Batiyao sends one only to tools that list it.
	OptionalInputs []string `json:"optional_inputs,omitempty"`
	// OtherNames are, for an optional input, names tools often give the
	// same thing (since 1.15). Batiyao never sends the input under one.
	OtherNames map[string][]string `json:"other_names,omitempty"`
}

// fileKinds are the $defs that are files, and the types each allows.
var fileKinds = map[string]bool{"FileRef": true, "ImageRef": true, "AudioRef": true, "VideoRef": true, "DocumentRef": true}

// MCPKind is a kind's supplier-facing description: its MCP inputSchema
// (every $ref resolved, files inline, no "model": the tool's own tag says
// which model it is) and its output.
func (s *Spec) MCPKind(kind string) (*KindDoc, error) { return s.kindDoc(kind, true) }

// AppKind is a kind as Batiyao's apps send it: the same inputSchema with
// every $ref resolved, but files are links to the person's uploads
// ({url, mime_type, name}), and "model" stays (an app may pick one).
func (s *Spec) AppKind(kind string) (*KindDoc, error) { return s.kindDoc(kind, false) }

func (s *Spec) kindDoc(kind string, mcp bool) (*KindDoc, error) {
	k, ok := s.kinds[kind]
	if !ok {
		return nil, fmt.Errorf("unknown kind %q", kind)
	}
	raw, err := files.ReadFile("v1/" + k.Schema)
	if err != nil {
		return nil, err
	}
	var doc struct {
		Description string `json:"description"`
		X           struct {
			Since  string `json:"since"`
			Output Output `json:"output"`
		} `json:"x-batiyao"`
		Properties struct {
			Inputs map[string]any `json:"inputs"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	common, err := commonDefs()
	if err != nil {
		return nil, err
	}
	in := resolve(doc.Properties.Inputs, common, mcp)
	if m, ok := in.(map[string]any); ok && mcp {
		if props, ok := m["properties"].(map[string]any); ok {
			delete(props, "model")
		}
	}
	b, _ := json.Marshal(in)
	return &KindDoc{Kind: kind, Family: k.Family, Description: doc.Description, PriceUnit: k.PriceUnit,
		Since: doc.X.Since, Output: doc.X.Output, InputSchema: b, OptionalInputs: s.OptionalInputs(kind), OtherNames: s.otherNamesOf(kind)}, nil
}

func commonDefs() (map[string]any, error) {
	raw, err := files.ReadFile("v1/common.json")
	if err != nil {
		return nil, err
	}
	var c struct {
		Defs map[string]any `json:"$defs"`
	}
	err = json.Unmarshal(raw, &c)
	return c.Defs, err
}

// resolve inlines $refs into common.json, turning file references into the
// inline form a supplier receives: {data (base64), mime_type, name}.
func resolve(x any, defs map[string]any, inline bool) any {
	switch t := x.(type) {
	case map[string]any:
		if ref, ok := t["$ref"].(string); ok {
			name := ref[strings.LastIndex(ref, "/")+1:]
			if fileKinds[name] && inline {
				f := inlineFile(name, defs)
				for k, v := range t {
					if k != "$ref" {
						f[k] = v
					}
				}
				return f
			}
			out := map[string]any{}
			if d, ok := defs[name].(map[string]any); ok {
				for k, v := range resolve(d, defs, inline).(map[string]any) {
					out[k] = v
				}
			}
			for k, v := range t {
				if k != "$ref" {
					out[k] = resolve(v, defs, inline)
				}
			}
			return out
		}
		out := map[string]any{}
		for k, v := range t {
			out[k] = resolve(v, defs, inline)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i := range t {
			out[i] = resolve(t[i], defs, inline)
		}
		return out
	}
	return x
}

func inlineFile(name string, defs map[string]any) map[string]any {
	mime := map[string]any{"type": "string"}
	if d, ok := defs[name].(map[string]any); ok {
		if all, ok := d["allOf"].([]any); ok {
			for _, part := range all {
				if p, ok := part.(map[string]any); ok {
					if props, ok := p["properties"].(map[string]any); ok {
						if mt, ok := props["mime_type"].(map[string]any); ok {
							mime = mt
						}
					}
				}
			}
		}
	}
	return map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"required":             []any{"data", "mime_type"},
		"description":          "A file the person gave, inline. Already prepared on their device (location removed, re-encoded). At most 100 MB.",
		"properties": map[string]any{
			"data":      map[string]any{"type": "string", "contentEncoding": "base64"},
			"mime_type": mime,
			"name":      map[string]any{"type": "string", "maxLength": 120},
		},
	}
}

func sha256hex(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}
