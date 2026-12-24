package engine

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/batiyao-app/AI-Engine/spec"
)

// fakeMCP is a tiny Streamable HTTP MCP server with four tools: a good
// image.generate, one with a wrong schema, one that returns a lie about its
// file type, and an untagged one. sse answers as an event stream.
func fakeMCP(t *testing.T, sse bool) *httptest.Server {
	s, err := spec.Load()
	if err != nil {
		t.Fatal(err)
	}
	good, _ := s.MCPKind("image.generate")
	png, _ := os.ReadFile("../spec/v1/samples/media/picture.png")
	b64 := base64.StdEncoding.EncodeToString(png)
	tools := []map[string]any{
		{"name": "draw", "inputSchema": json.RawMessage(good.InputSchema), "_meta": map[string]any{"batiyao/kind": "image.generate", "batiyao/model": "test-flux"}},
		{"name": "draw_bad_schema", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"prompt": map[string]any{"type": "string"}}}, "_meta": map[string]any{"batiyao/kind": "image.generate", "batiyao/model": "xx"}},
		{"name": "draw_liar", "inputSchema": json.RawMessage(good.InputSchema), "_meta": map[string]any{"batiyao/kind": "image.generate", "batiyao/model": "liar-1"}},
		{"name": "unrelated", "inputSchema": map[string]any{"type": "object"}},
	}
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
			w.Header().Set("Mcp-Session-Id", "s1")
			result = map[string]any{"protocolVersion": mcpVersion, "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"name": "fake"}}
		case "tools/list":
			if r.Header.Get("Mcp-Session-Id") != "s1" {
				w.WriteHeader(400)
				return
			}
			result = map[string]any{"tools": tools}
		case "tools/call":
			var p struct {
				Name      string
				Arguments struct{ Count int }
			}
			_ = json.Unmarshal(m.Params, &p)
			mt := "image/png"
			if p.Name == "draw_liar" {
				mt = "image/jpeg"
			}
			var content []any
			for i := 0; i < max(1, p.Arguments.Count); i++ {
				content = append(content, map[string]any{"type": "image", "data": b64, "mimeType": mt})
			}
			result = map[string]any{"content": content}
		}
		out, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": *m.ID, "result": result})
		if sse {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, "event: message\ndata: %s\n\n", out)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write(out)
	}))
}

func TestAddChecksAndEnrols(t *testing.T) {
	for _, sse := range []bool{false, true} {
		srv := fakeMCP(t, sse)
		e, err := Open(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		reports, err := e.Add(context.Background(), MCPServer{Name: "fake", URL: srv.URL}, true, func(string) {})
		srv.Close()
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]ToolReport{}
		for _, r := range reports {
			got[r.Tool] = r
		}
		if len(reports) != 3 {
			t.Fatalf("untagged tool reported, or one missing: %+v", reports)
		}
		if !got["draw"].OK {
			t.Errorf("good tool refused: %s", got["draw"].Problem)
		}
		if got["draw_bad_schema"].OK || !strings.Contains(got["draw_bad_schema"].Problem, "lacks") {
			t.Errorf("bad schema accepted: %+v", got["draw_bad_schema"])
		}
		if got["draw_liar"].OK || !strings.Contains(got["draw_liar"].Problem, "bytes are image/png") {
			t.Errorf("a file that lies about its type passed: %+v", got["draw_liar"])
		}
		cfg := e.Config()
		if len(cfg.Tools) != 1 || cfg.Tools[0].ID() != "fake/draw" || cfg.Tools[0].Model != "test-flux" || len(cfg.Servers) != 1 {
			t.Fatalf("enrolled: %+v", cfg)
		}
		// Reopened from disk, it offers exactly that tool.
		e2, err := Open(e.home)
		if err != nil || len(e2.tools) != 1 || e2.tools[0].Name != "fake/draw" || len(e2.tools[0].InputSchema) == 0 {
			t.Fatalf("reopened: %v %+v", err, e2.tools)
		}
	}
}

// A program's server is named after it, not its flags, and adding it again
// with other flags under a new name is refused rather than offering its
// tools twice.
func TestAddSameProgramTwice(t *testing.T) {
	for cmd, want := range map[string]string{
		"/home/a/batiyao-templates -layout": "batiyao-templates",
		"python3 -u server.py":              "server-py",
		"npx -y @acme/mcp":                  "mcp",
		"/opt/bin/render":                   "render",
	} {
		if got := serverName(MCPServer{Command: strings.Fields(cmd)}); got != want {
			t.Errorf("%s: named %q, want %q", cmd, got, want)
		}
	}
	e, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e.cfg.Servers = []MCPServer{{Name: "templates", Command: []string{"/home/a/batiyao-templates"}}, {Name: "web", URL: "https://x.example/mcp/"}}
	for _, srv := range []MCPServer{
		{Command: []string{"/home/a/batiyao-templates", "-layout"}},
		{URL: "https://x.example/mcp"},
	} {
		if _, err := e.Add(context.Background(), srv, false, func(string) {}); err == nil || !strings.Contains(err.Error(), "already added as") {
			t.Errorf("%v added twice: %v", srv, err)
		}
	}
	// Another script under the same interpreter is another server.
	e.cfg.Servers = []MCPServer{{Name: "a-py", Command: []string{"python3", "a.py"}}}
	if old := e.sameServer(MCPServer{Command: []string{"python3", "b.py"}}); old != "" {
		t.Errorf("b.py taken for %s", old)
	}
}

// home-ai, 2026-12-24: an add stopped while its sample calls ran enrolled
// none of the server's tools, so the machine offered nothing until the next
// add. A stopped add changes nothing.
func TestStoppedAddKeepsTools(t *testing.T) {
	srv := fakeMCP(t, false)
	defer srv.Close()
	e, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Add(context.Background(), MCPServer{Name: "fake", URL: srv.URL}, true, func(string) {}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	stopping := func(msg string) {
		if strings.Contains(msg, "draw") {
			cancel() // stopped as the first sample call starts
		}
	}
	if _, err := e.Add(ctx, MCPServer{Name: "fake", URL: srv.URL}, true, stopping); err == nil || !strings.Contains(err.Error(), "stays as it was") {
		t.Errorf("a stopped add: %v", err)
	}
	cancel()
	cfg := e.Config()
	if len(cfg.Tools) != 1 || cfg.Tools[0].ID() != "fake/draw" || len(cfg.Servers) != 1 {
		t.Fatalf("after a stopped add: %+v", cfg)
	}
}
