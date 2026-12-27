package spec

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// CheckToolSchema says whether an MCP tool's inputSchema fits a kind: it
// must accept every input the kind defines (Batiyao may send any of them),
// except the optional ones (Batiyao sends those only to tools that list
// them), require nothing the kind doesn't require, cap an optional list
// (maxItems) no higher than the spec and no lower than its minimum, and
// state a text's length (maxLength) as a whole number, LeastText or more.
func (s *Spec) CheckToolSchema(kind string, toolSchema json.RawMessage) error {
	if kind == TemplateKind {
		return fmt.Errorf("a template tool's inputSchema is its card's slots: CheckTemplateTool")
	}
	d, err := s.MCPKind(kind)
	if err != nil {
		return err
	}
	type obj struct {
		Properties map[string]json.RawMessage `json:"properties"`
		Required   []string                   `json:"required"`
	}
	var want, got obj
	_ = json.Unmarshal(d.InputSchema, &want)
	if err := json.Unmarshal(toolSchema, &got); err != nil {
		return fmt.Errorf("inputSchema is not a JSON object: %v", err)
	}
	optional := map[string]bool{}
	for _, p := range s.optional[kind] {
		optional[p] = true
	}
	var missing, extra []string
	for p := range want.Properties {
		if _, ok := got.Properties[p]; !ok && !optional[p] {
			missing = append(missing, p)
		}
	}
	allowed := map[string]bool{}
	for _, r := range want.Required {
		allowed[r] = true
	}
	for _, r := range got.Required {
		if !allowed[r] {
			extra = append(extra, r)
		}
	}
	sort.Strings(missing)
	sort.Strings(extra)
	switch {
	case len(missing) > 0:
		return fmt.Errorf("inputSchema lacks %s (take the published schema for %s)", strings.Join(missing, ", "), kind)
	case len(extra) > 0:
		return fmt.Errorf("inputSchema requires %s, which %s doesn't always send", strings.Join(extra, ", "), kind)
	}
	if err := s.checkLimits(kind, toolSchema); err != nil {
		return err
	}
	if err := s.checkTexts(kind, toolSchema); err != nil {
		return err
	}
	return s.checkChoices(kind, toolSchema)
}

// ResultFile is one file in a result, decoded.
type ResultFile struct {
	Name     string
	MimeType string
	Data     []byte
	Stem     string
}

// ToolError is a supplier's error answer (isError), with its code.
type ToolError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *ToolError) Error() string { return e.Code + ": " + e.Message }

// FromMCP turns an MCP CallToolResult into a Tool Spec result (JSON) and
// its files, or the supplier's error. The result's model is the tool's
// (kind, model) unless the answer names its own in _meta.
func FromMCP(kind, model string, raw []byte) (json.RawMessage, []ResultFile, error) {
	var r struct {
		Content []struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			Data     string `json:"data"`
			MimeType string `json:"mimeType"`
			Resource *struct {
				URI      string `json:"uri"`
				MimeType string `json:"mimeType"`
				Blob     string `json:"blob"`
				Text     string `json:"text"`
			} `json:"resource"`
			Meta map[string]json.RawMessage `json:"_meta"`
		} `json:"content"`
		IsError           bool            `json:"isError"`
		StructuredContent json.RawMessage `json:"structuredContent"`
		Meta              struct {
			Model *struct {
				Name    string `json:"name"`
				Version string `json:"version"`
			} `json:"batiyao/model"`
		} `json:"_meta"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, nil, fmt.Errorf("not an MCP tool result: %v", err)
	}
	if r.IsError {
		te := &ToolError{Code: "INTERNAL"}
		_ = json.Unmarshal(r.StructuredContent, te)
		if te.Message == "" {
			for _, c := range r.Content {
				if c.Type == "text" {
					te.Message = c.Text
					break
				}
			}
		}
		switch te.Code {
		case "INVALID_INPUT", "UNSUPPORTED", "REFUSED_CONTENT", "TOO_LARGE", "TIMEOUT", "INTERNAL":
		default:
			te.Code = "INTERNAL"
		}
		return nil, nil, te
	}
	var texts []string
	var files []ResultFile
	for i, c := range r.Content {
		var data, mt string
		switch c.Type {
		case "text":
			texts = append(texts, c.Text)
			continue
		case "image", "audio":
			data, mt = c.Data, c.MimeType
		case "resource":
			if c.Resource == nil || c.Resource.Blob == "" {
				if c.Resource != nil && c.Resource.Text != "" {
					texts = append(texts, c.Resource.Text)
				}
				continue
			}
			data, mt = c.Resource.Blob, c.Resource.MimeType
		default:
			continue
		}
		b, err := base64.StdEncoding.DecodeString(data)
		if err != nil || len(b) == 0 {
			return nil, nil, fmt.Errorf("content item %d is not base64 data", i)
		}
		f := ResultFile{Name: fmt.Sprintf("%s-%d%s", strings.SplitN(kind, ".", 2)[0], len(files)+1, extFor(mt)), MimeType: mt, Data: b}
		if s, ok := c.Meta["batiyao/stem"]; ok {
			_ = json.Unmarshal(s, &f.Stem)
		}
		files = append(files, f)
	}
	name, version := model, "1"
	if r.Meta.Model != nil && r.Meta.Model.Name != "" {
		name, version = r.Meta.Model.Name, r.Meta.Model.Version
		if version == "" {
			version = "1"
		}
	}
	res := map[string]any{"kind": kind, "spec": Version, "model": map[string]string{
		"name": name, "version": version, "hash": "sha256:" + sha256hex(name+"@"+version)}}
	if t := strings.TrimSpace(strings.Join(texts, "\n")); t != "" {
		res["text"] = t
	}
	b, _ := json.Marshal(res)
	return b, files, nil
}

func extFor(mt string) string {
	switch mt {
	case "image/png":
		return ".png"
	case "image/jpeg":
		return ".jpg"
	case "image/webp":
		return ".webp"
	case "audio/mpeg":
		return ".mp3"
	case "audio/wav":
		return ".wav"
	case "audio/mp4":
		return ".m4a"
	case "video/mp4":
		return ".mp4"
	}
	return ""
}
