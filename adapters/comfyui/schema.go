package comfyui

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/batiyao-app/AI-Engine/spec"
)

// ToolName is the one tool a ComfyUI server offers: the kind's verb
// (animate, generate).
func (m *Mapping) ToolName() string { return m.Kind[strings.IndexByte(m.Kind, '.')+1:] }

// Schema is the tool's inputSchema: the kind's published one, with only
// the optional inputs the owner ticked, the lengths and shapes the
// workflow makes (Tool Spec 1.8), and as many reference pictures as it
// takes.
func (m *Mapping) Schema(s *spec.Spec) (json.RawMessage, string, error) {
	k, err := s.MCPKind(m.Kind)
	if err != nil {
		return nil, "", err
	}
	if m.Time != nil {
		says, _ := json.Marshal(m.Time)
		if _, err := s.ToolTime(m.Kind, says); err != nil {
			return nil, "", fmt.Errorf("time: %w", err)
		}
	}
	var doc map[string]any
	if err := json.Unmarshal(k.InputSchema, &doc); err != nil {
		return nil, "", err
	}
	props, _ := doc["properties"].(map[string]any)
	for _, opt := range []string{"end_image", "reference_images"} {
		if _, ok := props[opt]; ok && !m.takes(opt) {
			delete(props, opt)
		}
	}
	if _, ok := props["end_image"]; !ok && m.Kind == "video.animate" {
		delete(doc, "if") // "with end_image, frame is first": no end_image here
		delete(doc, "then")
	}
	set := func(input string, values []any) {
		if p, ok := props[input].(map[string]any); ok {
			p["enum"] = values
		}
	}
	var ds []any
	for _, d := range m.Durations() {
		ds = append(ds, d)
	}
	set("duration_s", ds)
	if m.Kind == "video.generate" {
		var as []any
		for _, a := range m.Shapes() {
			as = append(as, a)
		}
		set("aspect_ratio", as)
		if p, ok := props["reference_images"].(map[string]any); ok {
			p["maxItems"] = min(m.RefSlots(), 4)
		}
	}
	b, err := json.Marshal(doc)
	if err != nil {
		return nil, "", err
	}
	if err := s.CheckToolSchema(m.Kind, b); err != nil {
		return nil, "", err
	}
	return b, k.Description, nil
}
