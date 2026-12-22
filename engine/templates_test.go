package engine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/batiyao-app/AI-Engine/spec"
)

// Owner, 2026-12-22 (§151.31): an AI Engine offers a template as one tool;
// its card rides in _meta batiyao/template, and Batiyao gets it in the
// hello. selftest tries every slot combination the card allows.
func TestTemplateTools(t *testing.T) {
	s, err := spec.Load()
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile("../spec/v1/samples/templates/valid/kite-festival.card.json")
	var c map[string]any
	_ = json.Unmarshal(raw, &c)
	c["output"] = map[string]any{"mime_types": []string{"image/png"}, "width": 96, "height": 120}
	// The cover, the preview (a still) and the example are files the tool
	// serves (Tool Spec 1.10 and 1.11), read with resources/read.
	plates := map[string][]byte{}
	for name, size := range map[string]int{"cover.png": 24, "preview.png": 48, "example.png": 96} {
		var b bytes.Buffer
		_ = png.Encode(&b, image.NewRGBA(image.Rect(0, 0, size, size)))
		plates[name] = b.Bytes()
		sum := sha256.Sum256(b.Bytes())
		c[strings.TrimSuffix(name, ".png")] = map[string]any{"file": name, "mime_type": "image/png", "bytes": b.Len(), "sha256": hex.EncodeToString(sum[:])}
	}
	// A layout the phone can draw it from (Tool Spec 1.12), with its
	// package: the layout and its background, both served the same way.
	layout := []byte(`{"format": "batiyao-layout/1", "canvas": {"width": 96, "height": 120}, "background": {"file": "bg.png", "type": "picture"}, "layers": [{"type": "text", "text": "{name}", "font": "noto-sans-devanagari-bold", "box": {"x": 0.1, "y": 0.8, "w": 0.8, "h": 0.15}, "max_px": 20, "color": "#FFFFFF", "when_missing": "hide"}], "text_plain": {"hi": "{name}"}}`)
	var bg bytes.Buffer
	_ = png.Encode(&bg, image.NewRGBA(image.Rect(0, 0, 96, 120)))
	plates["layout.json"], plates["bg.png"] = layout, bg.Bytes()
	var pkg []any
	for _, f := range []struct{ name, mime string }{{"layout.json", "application/json"}, {"bg.png", "image/png"}} {
		sum := sha256.Sum256(plates[f.name])
		pkg = append(pkg, map[string]any{"file": f.name, "mime_type": f.mime, "bytes": len(plates[f.name]), "sha256": hex.EncodeToString(sum[:])})
	}
	c["layout"], c["package"] = map[string]any{"format": "batiyao-layout/1", "file": "layout.json"}, pkg
	card, _ := json.Marshal(c)
	schema, err := s.TemplateInputSchema(card)
	if err != nil {
		t.Fatal(err)
	}
	picture := func(w, h int) string {
		var b bytes.Buffer
		_ = png.Encode(&b, image.NewRGBA(image.Rect(0, 0, w, h)))
		return base64.StdEncoding.EncodeToString(b.Bytes())
	}
	tag := func(model string, withCard bool) map[string]any {
		m := map[string]any{"batiyao/kind": "template", "batiyao/model": model}
		if withCard {
			m["batiyao/template"] = json.RawMessage(card)
		}
		return m
	}
	tools := []map[string]any{
		{"name": "kites", "inputSchema": json.RawMessage(schema), "_meta": tag("tpl_kite_festival", true)},
		{"name": "kites_small", "inputSchema": json.RawMessage(schema), "_meta": tag("tpl_kite_festival", true)},
		{"name": "kites_no_card", "inputSchema": json.RawMessage(schema), "_meta": tag("tpl_kite_festival", false)},
		{"name": "kites_other_model", "inputSchema": json.RawMessage(schema), "_meta": tag("kites-v2", true)},
	}
	var names []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m struct {
			ID     *int            `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &m)
		if m.ID == nil {
			w.WriteHeader(202)
			return
		}
		var result any
		switch m.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": mcpVersion, "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"name": "kites"}}
		case "tools/list":
			result = map[string]any{"tools": tools}
		case "resources/read":
			var p struct {
				URI string `json:"uri"`
			}
			_ = json.Unmarshal(m.Params, &p)
			name := p.URI[strings.LastIndex(p.URI, "/")+1:]
			result = map[string]any{"contents": []any{map[string]any{"uri": p.URI, "mimeType": "image/png", "blob": base64.StdEncoding.EncodeToString(plates[name])}}}
		case "tools/call":
			var p struct {
				Name      string                     `json:"name"`
				Arguments map[string]json.RawMessage `json:"arguments"`
			}
			_ = json.Unmarshal(m.Params, &p)
			if p.Name == "kites" {
				var keys []string
				for k := range p.Arguments {
					keys = append(keys, k)
				}
				names = append(names, strings.Join(keys, ","))
			}
			data := picture(96, 120)
			if p.Name == "kites_small" {
				data = picture(64, 64)
			}
			result = map[string]any{"content": []any{map[string]any{"type": "image", "data": data, "mimeType": "image/png"}}}
		}
		out, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": *m.ID, "result": result})
		w.Header().Set("Content-Type", "application/json")
		w.Write(out)
	}))
	defer srv.Close()

	e, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	reports, cases, err := e.SelfTest(context.Background(), &MCPServer{Name: "kites", URL: srv.URL}, "", func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	problems := map[string]string{}
	for _, r := range reports {
		problems[r.Tool] = r.Problem
	}
	if !strings.Contains(problems["kites_no_card"], "_meta batiyao/template") || !strings.Contains(problems["kites_other_model"], "its card's id") {
		t.Errorf("tool problems: %v", problems)
	}
	results := map[string][]string{}
	for _, c := range cases {
		results[c.Tool] = append(results[c.Tool], c.Case+":"+map[bool]string{true: "ok", false: c.Problem}[c.OK])
	}
	if got := strings.Join(results["kites"], " | "); got != "serves its cover cover.png:ok | serves its preview preview.png:ok | serves its example example.png:ok | serves its layout layout.json:ok | serves its package bg.png:ok | no optional slots:ok | with friends, 1 friends:ok | with friends, 2 friends:ok | with photo:ok | with friends, photo, 1 friends:ok | with friends, photo, 2 friends:ok" {
		t.Errorf("kites: %s", got)
	}
	if got := strings.Join(results["kites_small"], " | "); !strings.Contains(got, "the picture is 64 by 64; the card's output is 96 by 120") {
		t.Errorf("a picture of the wrong size passed: %s", got)
	}
	if p := modelNameProblem([]byte(`{"_meta":{"batiyao/model":{"name":"kites-v1","version":"2"}}}`), "tpl_kite_festival"); !strings.Contains(p, "must be the tool's batiyao/model") {
		t.Errorf("a result naming another model: %q", p)
	}
	if p := modelNameProblem([]byte(`{"_meta":{"batiyao/model":{"name":"tpl_kite_festival","version":"any text"}}}`), "tpl_kite_festival"); p != "" {
		t.Errorf("a result naming its own model: %q", p)
	}
	if len(names) == 0 || names[0] != "name" {
		t.Errorf("the first case sends only the required slot: %v", names)
	}

	// add enrols the good one, and the hello carries its card.
	if _, err := e.Add(context.Background(), MCPServer{Name: "kites", URL: srv.URL}, true, func(string) {}); err != nil {
		t.Fatal(err)
	}
	e2, err := Open(e.home)
	if err != nil {
		t.Fatal(err)
	}
	var enrolled []string
	for _, tl := range e2.tools {
		enrolled = append(enrolled, tl.Name)
		if tl.Kind != "template" || !bytes.Contains(tl.Template, []byte(`"tpl_kite_festival"`)) {
			t.Errorf("%s offered without its card", tl.Name)
		}
	}
	if strings.Join(enrolled, ",") != "kites/kites" {
		t.Errorf("enrolled %v", enrolled)
	}
}
