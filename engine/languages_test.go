package engine

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/batiyao-app/AI-Engine/spec"
)

// Tool Spec 1.20: a tool that lists languages is tried in its first one, a
// tool that knows any in the sample's own, and the list goes to Batiyao as
// the tool gave it. "*" never reaches the tool.
func TestAddToolsWithLanguages(t *testing.T) {
	s, err := spec.Load()
	if err != nil {
		t.Fatal(err)
	}
	kind, _ := s.MCPKind("text.generate")
	asked := map[string][]string{} // tool: the languages it was called in
	tool := func(name string, langs any) map[string]any {
		meta := map[string]any{"batiyao/kind": "text.generate", "batiyao/model": "words-" + name}
		if langs != nil {
			meta[spec.LanguagesMeta] = langs
		}
		return map[string]any{"name": name, "inputSchema": json.RawMessage(kind.InputSchema), "_meta": meta}
	}
	tools := []map[string]any{
		tool("some", []string{"bho", "hi"}), tool("any", []string{"*"}), tool("silent", nil),
		tool("both", []string{"*", "hi"}), tool("long", []string{"hin"}),
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m struct {
			ID     *int   `json:"id"`
			Method string `json:"method"`
			Params struct {
				Name      string
				Arguments struct{ Language string }
			} `json:"params"`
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
			result = map[string]any{"protocolVersion": mcpVersion, "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"name": "words"}}
		case "tools/list":
			result = map[string]any{"tools": tools}
		case "tools/call":
			asked[m.Params.Name] = append(asked[m.Params.Name], m.Params.Arguments.Language)
			result = map[string]any{"content": []any{map[string]any{"type": "text", "text": "Hello."}}}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": *m.ID, "result": result})
	}))
	defer srv.Close()
	e, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	reports, err := e.Add(context.Background(), MCPServer{Name: "words", URL: srv.URL}, true, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]ToolReport{}
	for _, r := range reports {
		got[r.Tool] = r
	}
	for name, lang := range map[string]string{"some": "bho", "any": "en", "silent": "en"} {
		if r := got[name]; !r.OK || r.Language != lang || !slices.Equal(asked[name], []string{lang}) {
			t.Errorf("%s: %+v, asked in %q; want %s", name, r, asked[name], lang)
		}
	}
	for name, want := range map[string]string{"both": `batiyao/languages has "*"`, "long": "has hin: write hi"} {
		if r := got[name]; r.OK || !strings.Contains(r.Problem, want) || len(asked[name]) > 0 {
			t.Errorf("%s: %+v, asked %q; want %q", name, r, asked[name], want)
		}
	}
	again, err := Open(e.home)
	if err != nil {
		t.Fatal(err)
	}
	offered := map[string][]string{}
	for _, o := range again.tools {
		offered[o.Name] = o.Languages
	}
	if len(offered) != 3 || !slices.Equal(offered["words/some"], []string{"bho", "hi"}) || !slices.Equal(offered["words/any"], []string{"*"}) || offered["words/silent"] != nil {
		t.Errorf("offered: %v", offered)
	}

	// The self-test asks in the same languages, never in "*".
	clear(asked)
	if _, _, _, err := e.SelfTestEach(context.Background(), &MCPServer{Name: "words", URL: srv.URL}, "", func(string) {}, nil); err != nil {
		t.Fatal(err)
	}
	for name, lang := range map[string]string{"some": "bho", "any": "en", "silent": "en"} {
		if len(asked[name]) == 0 || slices.ContainsFunc(asked[name], func(l string) bool { return l != lang && l != "" }) || !slices.Contains(asked[name], lang) {
			t.Errorf("self-test of %s asked in %q; want %s", name, asked[name], lang)
		}
	}
}
